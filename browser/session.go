// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/dop251/goja"
)

// Image is a picture captured during one exec call.
type Image struct {
	MIME string
	Data []byte
}

// maxValueChars keeps one answer inside a sane context budget. A larger value
// is written to a file and replaced with a pointer to it.
const maxValueChars = 20000

// ExecResult is one run of client JavaScript.
type ExecResult struct {
	OK       bool     `json:"ok"`
	Value    any      `json:"value,omitempty"`
	Logs     []string `json:"logs,omitempty"`
	Error    string   `json:"error,omitempty"`
	Note     string   `json:"note,omitempty"`
	Snapshot string   `json:"snapshot,omitempty"`
	File     string   `json:"file,omitempty"`
	Chars    int      `json:"chars,omitempty"`
	Duration int64    `json:"duration_ms"`
	Tab      string   `json:"tab,omitempty"`
	URL      string   `json:"url,omitempty"`
	Title    string   `json:"title,omitempty"`
	Images   []Image  `json:"-"`
}

// Session is a persistent JavaScript scope over one browser. The runtime is
// kept between calls, so variables — tab handles included — survive, and a
// script can continue where the previous one stopped.
type Session struct {
	b  *Browser
	mu sync.Mutex

	rt     *goja.Runtime
	logs   []string
	images []Image
	// notFound marks a failed selector, so the answer can carry a fresh
	// snapshot: an agent recovers in one step instead of guessing.
	notFound bool
}

// NewSession binds a JavaScript scope to a browser.
func NewSession(b *Browser) *Session {
	s := &Session{b: b}
	s.reset()
	return s
}

// Browser returns the browser the session drives.
func (s *Session) Browser() *Browser { return s.b }

// reset throws the JavaScript scope away and builds a new one. The browser,
// its tabs and their refs are untouched: only variables are lost.
func (s *Session) reset() {
	rt := goja.New()
	s.rt = rt
	s.logs = nil
	s.images = nil
	s.notFound = false

	_ = rt.Set("__bm", map[string]any{
		"call":  s.jsCall,
		"log":   s.jsLog,
		"sleep": func(ms int64) { time.Sleep(time.Duration(ms) * time.Millisecond) },
	})

	if _, err := rt.RunString(prelude); err != nil {
		panic("browser-mcp: prelude does not compile: " + err.Error())
	}
}

// Reset discards the JavaScript scope.
func (s *Session) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reset()
}

// Exec runs a script in the session. The value of the last expression is the
// answer; console output and screenshots are collected beside it.
func (s *Session) Exec(code string, timeout time.Duration) ExecResult {
	s.mu.Lock()
	defer s.mu.Unlock()

	if strings.TrimSpace(code) == "" {
		return ExecResult{OK: false, Error: "code is empty"}
	}
	s.b.Touch()
	if h := s.b.HandoverInfo(); h != nil {
		return ExecResult{OK: false, Error: handoverRefusal(h)}
	}
	if timeout <= 0 {
		timeout = s.b.opts.DefaultTimeout
	}

	start := time.Now()
	s.logs = nil
	s.images = nil
	s.notFound = false

	// Put the convenient names in place for this call: t is the current tab.
	if _, err := s.rt.RunString(`t = tab();`); err != nil {
		return ExecResult{OK: false, Error: err.Error()}
	}

	interrupted := make(chan struct{})
	timer := time.AfterFunc(timeout, func() {
		s.rt.Interrupt("browser_exec timed out after " + timeout.String())
		close(interrupted)
	})

	value, err := s.rt.RunString(code)
	note := ""
	if err != nil && isIllegalReturn(err) {
		// A model writes "return {...}" often enough that refusing it costs more
		// than accepting it: run the body as a function in that case.
		s.rt.ClearInterrupt()
		value, err = s.rt.RunString("(function(){\n" + code + "\n})()")
		if err == nil {
			note = "return at the top level: the code ran as a function, so vars declared inside it do not survive to the next call"
		}
	}
	if !timer.Stop() {
		<-interrupted
	}
	s.rt.ClearInterrupt()

	res := ExecResult{Duration: time.Since(start).Milliseconds()}
	if tab := s.b.Current(); tab != nil {
		res.Tab = tab.ID()
		res.URL = tab.CachedURL()
		res.Title = tab.CachedTitle()
	}
	res.Logs = s.logs
	res.Images = s.images

	if err != nil {
		res.OK = false
		res.Error = cleanJSError(err)
		res.Note = note
		if s.notFound {
			if tab := s.b.Current(); tab != nil {
				if snap, serr := tab.Snapshot(SnapshotOptions{MaxLines: 250}); serr == nil {
					res.Snapshot = snap
				}
			}
		}
		return res
	}

	res.OK = true
	res.Note = note
	if value != nil && !goja.IsUndefined(value) && !goja.IsNull(value) {
		var exported any
		if ex, ok := value.Export().(any); ok {
			exported = ex
		}
		raw, merr := json.Marshal(exported)
		if merr != nil {
			res.Value = fmt.Sprintf("%v", exported)
		} else if len(raw) > maxValueChars {
			if path, werr := s.spill(raw); werr == nil {
				res.File = path
				res.Chars = len(raw)
			} else {
				res.Value = string(raw[:maxValueChars]) + "…"
				res.Note = strings.TrimSpace(res.Note + " value truncated")
			}
		} else {
			if err := json.Unmarshal(raw, &exported); err == nil {
				res.Value = exported
			}
		}
	}
	if res.Logs == nil {
		res.Logs = nil
	}
	return res
}

// spill writes a big answer to a file so the agent can read it in slices.
func (s *Session) spill(raw []byte) (string, error) {
	dir := filepath.Join(os.TempDir(), "browser-mcp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := fmt.Sprintf("value-%d.json", time.Now().UnixNano())
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// jsCall is the bridge: JavaScript sends an operation name, a tab and JSON
// arguments; Go answers with JSON.
func (s *Session) jsCall(op, tabID, argsJSON string) (string, error) {
	if argsJSON == "" {
		argsJSON = "{}"
	}
	v, err := s.call(op, tabID, json.RawMessage(argsJSON))
	if err != nil {
		var nf *ErrNotFound
		if errors.As(err, &nf) {
			s.notFound = true
		}
		return "", err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode %s result: %w", op, err)
	}
	return string(raw), nil
}

// handoverRefusal is what the agent reads while a person drives the tab. It
// names the tab and the call that gives control back, because a model that gets
// a bare "denied" tries again.
func handoverRefusal(h *Handover) string {
	return fmt.Sprintf("a person is driving tab %s since %s (page: %s). "+
		"The agent has no access to the tab until they hand it back — "+
		"call browser_handover with take=false when they are done.",
		h.TabID, h.Since.Format("15:04:05"), h.URL)
}

func (s *Session) jsLog(level, text string) {
	s.logs = append(s.logs, level+": "+text)
	if len(s.logs) > 300 {
		s.logs = s.logs[len(s.logs)-300:]
	}
}

// addImage records a picture and returns the metadata the script sees.
func (s *Session) addImage(png []byte) map[string]any {
	s.images = append(s.images, Image{MIME: "image/png", Data: png})
	return map[string]any{
		"index":      len(s.images),
		"mime":       "image/png",
		"bytes":      len(png),
		"base64_len": base64.StdEncoding.EncodedLen(len(png)),
	}
}

func isIllegalReturn(err error) bool {
	return err != nil && strings.Contains(err.Error(), "Illegal return statement")
}

// cleanJSError keeps the message and the first frames of the stack: the whole
// stack of an injected runtime is mostly noise.
func cleanJSError(err error) string {
	msg := err.Error()
	lines := strings.Split(msg, "\n")
	if len(lines) > 6 {
		lines = append(lines[:6], "…")
	}
	out := strings.Join(lines, "\n")
	if len(out) > 3000 {
		out = out[:3000] + "…"
	}
	return out
}

// ScreenshotElement captures one element.
func (t *Tab) ScreenshotElement(backend cdp.BackendNodeID) ([]byte, error) {
	var buf []byte
	err := t.run(func(ctx context.Context) error {
		box, err := dom.GetBoxModel().WithBackendNodeID(backend).Do(ctx)
		if err != nil {
			return fmt.Errorf("element has no box: %w", err)
		}
		q := box.Border
		minX, minY := q[0], q[1]
		maxX, maxY := q[0], q[1]
		for i := 2; i < len(q)-1; i += 2 {
			if q[i] < minX {
				minX = q[i]
			}
			if q[i] > maxX {
				maxX = q[i]
			}
			if q[i+1] < minY {
				minY = q[i+1]
			}
			if q[i+1] > maxY {
				maxY = q[i+1]
			}
		}
		clip := &page.Viewport{X: minX, Y: minY, Width: maxX - minX, Height: maxY - minY, Scale: 1}
		shot, err := page.CaptureScreenshot().
			WithCaptureBeyondViewport(true).
			WithFromSurface(true).
			WithClip(clip).
			Do(ctx)
		if err != nil {
			return err
		}
		buf = shot
		return nil
	}, t.b.opts.DefaultTimeout)
	if err != nil {
		return nil, err
	}
	return buf, nil
}

// waitSettle gives the renderer a moment after navigation-like actions; it is
// not a wait for a condition, just a chance for a framework to paint.
func waitSettle(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

var _ = chromedp.Run
