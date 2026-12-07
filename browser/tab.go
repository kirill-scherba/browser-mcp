// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// Tab is one page: a CDP target with its own context, its own accessibility
// refs and its own console buffer.
type Tab struct {
	b      *Browser
	id     string
	ctx    context.Context
	cancel context.CancelFunc
	target target.ID

	mu       sync.Mutex
	refs     map[string]cdp.BackendNodeID
	refSeq   int
	lastSnap string

	// The frame the calls work in: 0 means the page itself.
	frameCtxID runtime.ExecutionContextID
	frameID    string
	url        string
	title      string

	consoleMu sync.Mutex
	console   []ConsoleEntry

	respMu    sync.Mutex
	responses []ResponseInfo

	// Chrome's screencast of this tab, when somebody is watching it.
	castMu   sync.Mutex
	castOn   bool
	castSeen atomic.Int64

	dialogMu     sync.Mutex
	dialogs      []DialogInfo
	dialogPolicy string // "", "accept" or "dismiss"
	dialogText   string // answer for prompt() when accepting
}

// DialogInfo is one alert, confirm or prompt the page opened.
type DialogInfo struct {
	Type    string `json:"type"` // alert, confirm, prompt, beforeunload
	Message string `json:"message"`
	Action  string `json:"action"`           // accepted or dismissed
	Answer  string `json:"answer,omitempty"` // what prompt() got, when accepted
}

// ConsoleEntry is one console record of the page.
type ConsoleEntry struct {
	Level string `json:"level"`
	Text  string `json:"text"`
	At    string `json:"at,omitempty"`
}

// ID is the short name used by the client, e.g. "t1".
func (t *Tab) ID() string { return t.id }

// TargetID is the CDP identifier of the page.
func (t *Tab) TargetID() target.ID { return t.target }

func (t *Tab) close() {
	if t.cancel != nil {
		t.cancel()
		t.cancel = nil
	}
}

// run executes one CDP action with the operation timeout.
func (t *Tab) run(fn func(context.Context) error, timeout time.Duration) error {
	if t.cancel == nil {
		return errors.New("tab is closed")
	}
	if timeout <= 0 {
		timeout = t.b.opts.DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(t.ctx, timeout)
	defer cancel()
	return chromedp.Run(ctx, chromedp.ActionFunc(fn))
}

// Navigate opens a URL and waits until the document is parsed and its scripts
// have run.
//
// It deliberately does not wait for the load event: a page that keeps a request
// open — long polling, an analytics beacon, a service worker — never fires it,
// and the call would hang until the operation timeout. Waiting for
// document.readyState is what a script needs anyway; whatever else the page
// loads is the script's business, expressed with waitFor.
//
// The returned note is empty when the page became ready, and says so when it did
// not within the ready timeout: the page is usually usable either way.
func (t *Tab) Navigate(url string) (string, error) {
	if strings.TrimSpace(url) == "" {
		return "", errors.New("empty url")
	}
	err := t.run(func(ctx context.Context) error {
		_, _, _, _, err := page.Navigate(url).Do(ctx)
		return err
	}, 30*time.Second)
	if err != nil {
		return "", fmt.Errorf("navigate %s: %w", url, err)
	}
	t.mu.Lock()
	t.url = url
	t.invalidateRefsLocked()
	t.mu.Unlock()

	note := t.waitReady()
	_ = t.RefreshTitle()
	t.b.scheduleSave()
	return note, nil
}

// Back goes one entry back in history.
func (t *Tab) Back() (string, error) {
	if err := t.history(-1); err != nil {
		return "", fmt.Errorf("back: %w", err)
	}
	t.mu.Lock()
	t.invalidateRefsLocked()
	t.mu.Unlock()
	return t.waitReady(), nil
}

// Forward goes one entry forward in history.
func (t *Tab) Forward() (string, error) {
	if err := t.history(+1); err != nil {
		return "", fmt.Errorf("forward: %w", err)
	}
	return t.waitReady(), nil
}

// Reload reloads the page.
func (t *Tab) Reload() (string, error) {
	if err := t.run(func(ctx context.Context) error {
		return page.Reload().Do(ctx)
	}, 30*time.Second); err != nil {
		return "", fmt.Errorf("reload: %w", err)
	}
	t.mu.Lock()
	t.invalidateRefsLocked()
	t.mu.Unlock()
	return t.waitReady(), nil
}

// history moves along the session history without waiting for any event.
func (t *Tab) history(step int) error {
	var entryID int64
	haveEntry := false
	if err := t.run(func(ctx context.Context) error {
		cur, entries, err := page.GetNavigationHistory().Do(ctx)
		if err != nil {
			return err
		}
		next := int(cur) + step
		if next < 0 || next >= len(entries) {
			return fmt.Errorf("no history entry in that direction")
		}
		entryID = entries[next].ID
		haveEntry = true
		return nil
	}, 20*time.Second); err != nil {
		return err
	}
	if !haveEntry {
		return fmt.Errorf("no history entry in that direction")
	}
	return t.run(func(ctx context.Context) error {
		return page.NavigateToHistoryEntry(entryID).Do(ctx)
	}, 20*time.Second)
}

// waitReady polls document.readyState after a navigation and returns a note when
// the page did not reach a usable state in time. Two consecutive good reads and
// a short initial pause keep it from accepting the previous document's state,
// which is still readable for a moment right after the navigation starts.
func (t *Tab) waitReady() string {
	timeout := t.b.opts.ReadyTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	deadline := time.Now().Add(timeout)
	time.Sleep(120 * time.Millisecond)

	good := 0
	var last string
	for {
		state, err := t.readyState()
		if err == nil {
			last = state
			if state == "interactive" || state == "complete" {
				good++
				if good >= 2 {
					return ""
				}
			} else {
				good = 0
			}
		} else {
			good = 0
		}
		if time.Now().After(deadline) {
			if last == "" {
				last = "unknown"
			}
			return fmt.Sprintf("page did not become ready within %s (readyState=%s); "+
				"it is probably usable — wait for what you need with waitFor", timeout, last)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// readyState reads document.readyState without failing on a document that is
// being replaced.
func (t *Tab) readyState() (string, error) {
	var state string
	err := t.Evaluate("document.readyState", &state)
	return state, err
}

// URL is the address of the page.
func (t *Tab) URL() string {
	var out string
	if err := t.Evaluate("location.href", &out); err != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		return t.url
	}
	t.mu.Lock()
	t.url = out
	t.mu.Unlock()
	return out
}

// Title is the document title.
func (t *Tab) Title() string {
	var out string
	if err := t.Evaluate("document.title", &out); err != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		return t.title
	}
	t.mu.Lock()
	t.title = out
	t.mu.Unlock()
	return out
}

// CachedURL is the address last seen, without a round trip to the page.
func (t *Tab) CachedURL() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.url
}

// CachedTitle is the title last seen, without a round trip to the page.
func (t *Tab) CachedTitle() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.title
}

// RefreshTitle reads the title of the page into the cache. The value has to be
// kept: a tab strip that shows the title of the last page for every tab is what
// a discarded result looks like (07.12.2026).
func (t *Tab) RefreshTitle() error {
	var out string
	if err := t.Evaluate("document.title", &out); err != nil {
		return err
	}
	t.mu.Lock()
	t.title = out
	t.mu.Unlock()
	return nil
}

// Evaluate runs JavaScript in the page and decodes the result into out. The
// result travels as JSON, so out receives plain maps, slices and scalars.
func (t *Tab) Evaluate(expr string, out any) error {
	if out == nil {
		out = new(any)
	}
	return t.run(func(ctx context.Context) error {
		return chromedp.Evaluate(expr, out).Do(ctx)
	}, t.b.opts.DefaultTimeout)
}

// EvalValue runs JavaScript and returns the decoded value, in the frame the
// calls currently work in.
func (t *Tab) EvalValue(expr string) (any, error) {
	var out any
	err := t.run(func(ctx context.Context) error {
		t.mu.Lock()
		ctxID := t.frameCtxID
		t.mu.Unlock()
		if ctxID == 0 {
			return chromedp.Evaluate(expr, &out).Do(ctx)
		}
		res, exc, err := runtime.Evaluate(expr).WithContextID(ctxID).Do(ctx)
		if err != nil {
			return err
		}
		if exc != nil {
			return fmt.Errorf("%s", exc.Text)
		}
		if res.Value != nil {
			return json.Unmarshal(res.Value, &out)
		}
		return nil
	}, t.b.opts.DefaultTimeout)
	return out, err
}

// attachConsole subscribes to console messages and keeps the last few hundred.
func (t *Tab) attachConsole() {
	chromedp.ListenTarget(t.ctx, func(ev any) {
		e, ok := ev.(*runtime.EventConsoleAPICalled)
		if !ok {
			return
		}
		level := string(e.Type)
		var parts []string
		for _, a := range e.Args {
			if a.Value != nil && len(a.Value) > 0 {
				var s string
				if err := json.Unmarshal(a.Value, &s); err == nil {
					parts = append(parts, s)
					continue
				}
				parts = append(parts, strings.TrimSpace(string(a.Value)))
				continue
			}
			if a.Description != "" {
				parts = append(parts, a.Description)
			}
		}
		t.consoleMu.Lock()
		t.console = append(t.console, ConsoleEntry{Level: level, Text: strings.Join(parts, " ")})
		if len(t.console) > 200 {
			t.console = t.console[len(t.console)-200:]
		}
		t.consoleMu.Unlock()
	})
	chromedp.ListenTarget(t.ctx, func(ev any) {
		opening, ok := ev.(*page.EventJavascriptDialogOpening)
		if !ok {
			return
		}
		// The dialog blocks the renderer: every call on the tab waits until it is
		// answered, so it is answered at once and recorded for the script.
		go t.answerDialog(string(opening.Type), opening.Message)
	})
	_ = t.run(func(ctx context.Context) error {
		if err := page.Enable().Do(ctx); err != nil {
			return err
		}
		return runtime.Enable().Do(ctx)
	}, 10*time.Second)
	t.collectResponses()
}

// SetDialogPolicy decides how dialogs are answered: "accept", "dismiss", or ""
// for the default (accept alerts, dismiss confirm and prompt).
func (t *Tab) SetDialogPolicy(policy string) {
	t.dialogMu.Lock()
	t.dialogPolicy = policy
	t.dialogMu.Unlock()
}

// SetDialogText is the answer given to prompt() when the dialog is accepted.
func (t *Tab) SetDialogText(text string) {
	t.dialogMu.Lock()
	t.dialogText = text
	t.dialogMu.Unlock()
}

// Dialogs returns what the page asked and how it was answered.
func (t *Tab) Dialogs() []DialogInfo {
	t.dialogMu.Lock()
	defer t.dialogMu.Unlock()
	out := make([]DialogInfo, len(t.dialogs))
	copy(out, t.dialogs)
	return out
}

// ClearDialogs forgets the recorded dialogs.
func (t *Tab) ClearDialogs() {
	t.dialogMu.Lock()
	t.dialogs = nil
	t.dialogMu.Unlock()
}

// answerDialog settles a dialog the page opened.
func (t *Tab) answerDialog(kind string, message string) {
	t.dialogMu.Lock()
	policy := t.dialogPolicy
	text := t.dialogText
	t.dialogMu.Unlock()

	accept := false
	switch policy {
	case "accept":
		accept = true
	case "dismiss":
		accept = false
	default:
		// An alert only informs, so accepting it changes nothing; a confirm or a
		// prompt asks for consent, and consent is not granted on someone's behalf.
		accept = kind == "alert"
	}

	err := t.run(func(ctx context.Context) error {
		p := page.HandleJavaScriptDialog(accept)
		if accept && kind == "prompt" && text != "" {
			p = p.WithPromptText(text)
		}
		return p.Do(ctx)
	}, 10*time.Second)

	info := DialogInfo{Type: kind, Message: message, Action: "dismissed"}
	if accept {
		info.Action = "accepted"
		if kind == "prompt" && text != "" {
			info.Answer = text
		}
	}
	if err != nil {
		info.Action = "failed: " + err.Error()
	}
	t.dialogMu.Lock()
	t.dialogs = append(t.dialogs, info)
	if len(t.dialogs) > 50 {
		t.dialogs = t.dialogs[len(t.dialogs)-50:]
	}
	t.dialogMu.Unlock()
}

// ActiveFrame is the frame the calls work in, as a CDP id ("" for the page).
func (t *Tab) ActiveFrame() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.frameID
}

// Console returns the console records seen since the last drain.
func (t *Tab) Console(drain bool) []ConsoleEntry {
	t.consoleMu.Lock()
	defer t.consoleMu.Unlock()
	out := make([]ConsoleEntry, len(t.console))
	copy(out, t.console)
	if drain {
		t.console = nil
	}
	return out
}

// invalidateRefsLocked drops accessibility refs: after navigation the old node
// ids point at a document that no longer exists.
func (t *Tab) invalidateRefsLocked() {
	t.refs = map[string]cdp.BackendNodeID{}
	t.refSeq = 0
}

// setRef records a backend node id under a short name.
func (t *Tab) setRef(node cdp.BackendNodeID) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.refSeq++
	ref := fmt.Sprintf("e%d", t.refSeq)
	t.refs[ref] = node
	return ref
}

// refNode resolves a short ref to a backend node id.
func (t *Tab) refNode(ref string) (cdp.BackendNodeID, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n, ok := t.refs[ref]
	return n, ok
}

// Screenshot captures the viewport or the whole page as PNG.
func (t *Tab) Screenshot(full bool) ([]byte, error) {
	var buf []byte
	err := t.run(func(ctx context.Context) error {
		if !full {
			return chromedp.CaptureScreenshot(&buf).Do(ctx)
		}
		_, _, _, _, _, size, err := page.GetLayoutMetrics().Do(ctx)
		if err != nil {
			return err
		}
		shot, err := page.CaptureScreenshot().
			WithCaptureBeyondViewport(true).
			WithFromSurface(true).
			WithClip(&page.Viewport{X: 0, Y: 0, Width: size.Width, Height: size.Height, Scale: 1}).
			Do(ctx)
		if err != nil {
			return err
		}
		buf = shot
		return nil
	}, t.b.opts.DefaultTimeout)
	if err != nil {
		return nil, fmt.Errorf("screenshot: %w", err)
	}
	return buf, nil
}
