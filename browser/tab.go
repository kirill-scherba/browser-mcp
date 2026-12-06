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

	mu     sync.Mutex
	refs   map[string]cdp.BackendNodeID
	refSeq int
	url    string
	title  string

	consoleMu sync.Mutex
	console   []ConsoleEntry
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

// Navigate opens a URL and waits for the load event.
func (t *Tab) Navigate(url string) error {
	if strings.TrimSpace(url) == "" {
		return errors.New("empty url")
	}
	timeout := t.b.opts.DefaultTimeout
	if timeout < 45*time.Second {
		timeout = 45 * time.Second
	}
	err := t.run(func(ctx context.Context) error {
		return chromedp.Navigate(url).Do(ctx)
	}, timeout)
	if err != nil {
		return fmt.Errorf("navigate %s: %w", url, err)
	}
	t.mu.Lock()
	t.url = url
	t.invalidateRefsLocked()
	t.mu.Unlock()
	_ = t.RefreshTitle()
	return nil
}

// Back goes one entry back in history.
func (t *Tab) Back() error {
	if err := t.run(func(ctx context.Context) error {
		return chromedp.NavigateBack().Do(ctx)
	}, 30*time.Second); err != nil {
		return fmt.Errorf("back: %w", err)
	}
	t.mu.Lock()
	t.invalidateRefsLocked()
	t.mu.Unlock()
	return nil
}

// Forward goes one entry forward in history.
func (t *Tab) Forward() error {
	if err := t.run(func(ctx context.Context) error {
		return chromedp.NavigateForward().Do(ctx)
	}, 30*time.Second); err != nil {
		return fmt.Errorf("forward: %w", err)
	}
	return nil
}

// Reload reloads the page.
func (t *Tab) Reload() error {
	if err := t.run(func(ctx context.Context) error {
		return chromedp.Reload().Do(ctx)
	}, 45*time.Second); err != nil {
		return fmt.Errorf("reload: %w", err)
	}
	t.mu.Lock()
	t.invalidateRefsLocked()
	t.mu.Unlock()
	return nil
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

// RefreshTitle updates the cached title without failing.
func (t *Tab) RefreshTitle() error {
	return t.Evaluate("document.title", nil)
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

// EvalValue runs JavaScript and returns the decoded value.
func (t *Tab) EvalValue(expr string) (any, error) {
	var out any
	err := t.run(func(ctx context.Context) error {
		return chromedp.Evaluate(expr, &out).Do(ctx)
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
	_ = t.run(func(ctx context.Context) error {
		return runtime.Enable().Do(ctx)
	}, 10*time.Second)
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
