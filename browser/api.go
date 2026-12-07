// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// call is the single entry point a script reaches the browser through. It takes
// JSON arguments and returns a JSON-encodable value, which keeps the JS layer
// free of Go types and makes every operation testable on its own.
func (s *Session) call(op, tabID string, raw json.RawMessage) (any, error) {
	s.b.Touch()
	if strings.TrimSpace(tabID) == "" {
		tabID = "current"
	}
	if op != "tabs" && op != "newTab" && op != "selectTab" && op != "closeTab" && op != "downloads" {
		if h := s.b.HandoverInfo(); h != nil {
			return nil, fmt.Errorf("%s", handoverRefusal(h))
		}
		t, err := s.tabOf(tabID)
		if err != nil {
			return nil, err
		}
		return s.tabCall(t, op, raw)
	}

	switch op {
	case "tabs":
		if !s.b.Running() {
			if err := s.b.Start(); err != nil {
				return nil, err
			}
		}
		out := []map[string]any{}
		cur := s.b.Current()
		for _, t := range s.b.Tabs() {
			item := map[string]any{"id": t.ID(), "url": t.CachedURL(), "title": t.CachedTitle()}
			if cur != nil && cur.ID() == t.ID() {
				item["current"] = true
			}
			out = append(out, item)
		}
		return out, nil

	case "newTab":
		var a struct {
			URL string `json:"url"`
		}
		_ = decode(raw, &a)
		t, err := s.b.NewTab(a.URL)
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": t.ID(), "url": t.CachedURL(), "title": t.CachedTitle()}, nil

	case "selectTab":
		var a struct {
			ID string `json:"id"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := s.b.SelectTab(a.ID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "id": a.ID}, nil

	case "closeTab":
		var a struct {
			ID string `json:"id"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if a.ID == "current" || a.ID == "" {
			if t := s.b.Current(); t != nil {
				a.ID = t.ID()
			}
		}
		if err := s.b.CloseTab(a.ID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "downloads":
		return s.b.Downloads()
	}
	return nil, fmt.Errorf("unknown operation %q", op)
}

// tabCall runs an operation that needs a page.
func (s *Session) tabCall(t *Tab, op string, raw json.RawMessage) (any, error) {
	switch op {
	case "goto":
		var a struct {
			URL string `json:"url"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		note, err := t.Navigate(a.URL)
		if err != nil {
			return nil, err
		}
		return navResult(t, note), nil

	case "back":
		note, err := t.Back()
		if err != nil {
			return nil, err
		}
		return navResult(t, note), nil

	case "forward":
		note, err := t.Forward()
		if err != nil {
			return nil, err
		}
		return navResult(t, note), nil

	case "reload":
		note, err := t.Reload()
		if err != nil {
			return nil, err
		}
		return navResult(t, note), nil

	case "url":
		return t.URL(), nil

	case "title":
		return t.Title(), nil

	case "snapshot":
		var a SnapshotOptions
		_ = decode(raw, &a)
		text, err := t.Snapshot(a)
		if err != nil {
			return nil, err
		}
		return text, nil

	case "find":
		var a struct {
			Target json.RawMessage `json:"target"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		sel, err := ParseSelector(a.Target)
		if err != nil {
			return nil, err
		}
		backend, err := t.Find(sel)
		if err != nil {
			return nil, err
		}
		return t.setRef(backend), nil

	case "click", "dblclick":
		var a struct {
			Target json.RawMessage `json:"target"`
			XY     []float64       `json:"xy"`
			Button string          `json:"button"`
			Count  int             `json:"count"`
			Force  bool            `json:"force"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		opts := ClickOptions{XY: a.XY, Button: a.Button, Count: a.Count, Force: a.Force}
		if op == "dblclick" && opts.Count == 0 {
			opts.Count = 2
		}
		if len(opts.XY) == 2 && a.Target == nil {
			if err := t.mouseClick(opts.XY[0], opts.XY[1], opts); err != nil {
				return nil, err
			}
			return map[string]any{"ok": true}, nil
		}
		sel, err := ParseSelector(a.Target)
		if err != nil {
			return nil, err
		}
		if err := t.Click(sel, opts); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "target": sel.String()}, nil

	case "hover":
		sel, err := targetOf(raw)
		if err != nil {
			return nil, err
		}
		if err := t.Hover(sel); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "drag":
		var a struct {
			From json.RawMessage `json:"from"`
			To   json.RawMessage `json:"to"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		from, err := ParseSelector(a.From)
		if err != nil {
			return nil, err
		}
		to, err := ParseSelector(a.To)
		if err != nil {
			return nil, err
		}
		if err := t.Drag(from, to); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "fill":
		var a struct {
			Target json.RawMessage `json:"target"`
			Text   string          `json:"text"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		sel, err := ParseSelector(a.Target)
		if err != nil {
			return nil, err
		}
		val, err := t.Fill(sel, a.Text)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "value": val}, nil

	case "type":
		var a struct {
			Target json.RawMessage `json:"target"`
			Text   string          `json:"text"`
			Delay  int             `json:"delay_ms"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		sel, err := ParseSelector(a.Target)
		if err != nil {
			return nil, err
		}
		val, err := t.Type(sel, a.Text, time.Duration(a.Delay)*time.Millisecond)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "value": val}, nil

	case "press":
		var a struct {
			Key string `json:"key"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := t.Press(a.Key); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "scroll":
		var a struct {
			Target json.RawMessage `json:"target"`
			DY     float64         `json:"dy"`
			DX     float64         `json:"dx"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		var sel *Selector
		if len(a.Target) > 0 && string(a.Target) != "null" {
			sc, err := ParseSelector(a.Target)
			if err != nil {
				return nil, err
			}
			sel = &sc
		}
		if err := t.ScrollBy(sel, a.DY, a.DX); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "select":
		var a struct {
			Target json.RawMessage `json:"target"`
			Values []string        `json:"values"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		sel, err := ParseSelector(a.Target)
		if err != nil {
			return nil, err
		}
		out, err := t.SelectOption(sel, a.Values)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "selected": out}, nil

	case "check":
		var a struct {
			Target  json.RawMessage `json:"target"`
			Checked bool            `json:"checked"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		sel, err := ParseSelector(a.Target)
		if err != nil {
			return nil, err
		}
		now, err := t.SetChecked(sel, a.Checked)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "checked": now}, nil

	case "text":
		var a struct {
			Target json.RawMessage `json:"target"`
		}
		_ = decode(raw, &a)
		if len(a.Target) == 0 || string(a.Target) == "null" {
			out, err := t.Text(nil)
			return out, err
		}
		sel, err := ParseSelector(a.Target)
		if err != nil {
			return nil, err
		}
		out, err := t.Text(&sel)
		if err != nil {
			return nil, err
		}
		return strings.TrimSpace(out), nil

	case "attr":
		var a struct {
			Target json.RawMessage `json:"target"`
			Name   string          `json:"name"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		sel, err := ParseSelector(a.Target)
		if err != nil {
			return nil, err
		}
		out, err := t.Attr(sel, a.Name)
		if err != nil {
			return nil, err
		}
		return out, nil

	case "html":
		var a struct {
			Target json.RawMessage `json:"target"`
		}
		_ = decode(raw, &a)
		if len(a.Target) == 0 || string(a.Target) == "null" {
			out, err := t.HTML(nil)
			return out, err
		}
		sel, err := ParseSelector(a.Target)
		if err != nil {
			return nil, err
		}
		out, err := t.HTML(&sel)
		if err != nil {
			return nil, err
		}
		return out, nil

	case "value":
		var a struct {
			Target json.RawMessage `json:"target"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		sel, err := ParseSelector(a.Target)
		if err != nil {
			return nil, err
		}
		backend, err := t.Find(sel)
		if err != nil {
			return nil, err
		}
		return t.value(backend)

	case "eval":
		var a struct {
			JS string `json:"js"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return t.EvalValue(a.JS)

	case "count":
		sel, err := targetOf(raw)
		if err != nil {
			return nil, err
		}
		return t.count(sel)

	case "exists":
		sel, err := targetOf(raw)
		if err != nil {
			return nil, err
		}
		if _, err := t.Find(sel); err != nil {
			var nf *ErrNotFound
			if asErr(err, &nf) {
				return false, nil
			}
			return nil, err
		}
		return true, nil

	case "visible":
		sel, err := targetOf(raw)
		if err != nil {
			return nil, err
		}
		return t.Visible(sel)

	case "waitFor":
		var a struct {
			WaitCondition
			TimeoutMs int `json:"timeout_ms"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		timeout := time.Duration(a.TimeoutMs) * time.Millisecond
		if err := t.WaitFor(a.WaitCondition, timeout); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "shot":
		var a struct {
			Target json.RawMessage `json:"target"`
			Full   bool            `json:"full"`
		}
		_ = decode(raw, &a)
		var (
			png []byte
			err error
		)
		if len(a.Target) > 0 && string(a.Target) != "null" {
			sel, serr := ParseSelector(a.Target)
			if serr != nil {
				return nil, serr
			}
			backend, ferr := t.Find(sel)
			if ferr != nil {
				return nil, ferr
			}
			png, err = t.ScreenshotElement(backend)
		} else {
			png, err = t.Screenshot(a.Full)
		}
		if err != nil {
			return nil, err
		}
		img := s.addImage(png)
		return map[string]any{"ok": true, "image": img, "bytes": len(png)}, nil

	case "console":
		var a struct {
			Drain bool `json:"drain"`
		}
		_ = decode(raw, &a)
		entries := t.Console(a.Drain)
		var out []string
		for _, e := range entries {
			out = append(out, e.Level+": "+e.Text)
		}
		if out == nil {
			out = []string{}
		}
		return out, nil

	case "clipboard":
		var a struct {
			Write *string `json:"write"`
		}
		_ = decode(raw, &a)
		if a.Write != nil {
			if err := t.WriteClipboard(*a.Write); err != nil {
				return nil, err
			}
			return map[string]any{"ok": true}, nil
		}
		return t.ReadClipboard()

	case "dialogs":
		var a struct {
			Policy string  `json:"policy"`
			Text   *string `json:"text"`
			Clear  bool    `json:"clear"`
		}
		_ = decode(raw, &a)
		if a.Policy != "" {
			t.SetDialogPolicy(a.Policy)
		}
		if a.Text != nil {
			t.SetDialogText(*a.Text)
		}
		if a.Clear {
			t.ClearDialogs()
		}
		return map[string]any{"ok": true, "dialogs": t.Dialogs()}, nil

	case "frames":
		return t.Frames()

	case "frame":
		var a struct {
			Index int    `json:"index"`
			URL   string `json:"url"`
			Name  string `json:"name"`
			Main  bool   `json:"main"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if a.Main {
			t.UseMainFrame()
			return map[string]any{"ok": true, "frame": ""}, nil
		}
		info, err := t.UseFrame(FrameSelector{Index: a.Index, URL: a.URL, Name: a.Name})
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "frame": info}, nil

	case "upload":
		var a struct {
			Target json.RawMessage `json:"target"`
			Paths  []string        `json:"paths"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		sel, err := ParseSelector(a.Target)
		if err != nil {
			return nil, err
		}
		n, err := t.Upload(sel, a.Paths)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "files": n}, nil

	case "waitForDownload":
		var a struct {
			Name      string `json:"name"`
			TimeoutMs int    `json:"timeout_ms"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		d, err := t.WaitForDownload(a.Name, time.Duration(a.TimeoutMs)*time.Millisecond)
		if err != nil {
			return nil, err
		}
		return d, nil

	case "responses":
		return t.Responses(), nil

	case "waitForResponse":
		var a struct {
			URL       string `json:"url"`
			Status    int64  `json:"status"`
			TimeoutMs int    `json:"timeout_ms"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return t.WaitForResponse(a.URL, a.Status, time.Duration(a.TimeoutMs)*time.Millisecond)

	case "responseBody":
		var a struct {
			ID string `json:"id"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return t.ResponseBody(a.ID)

	case "clearStorage":
		if err := t.ClearStorage(); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	}
	return nil, fmt.Errorf("unknown tab operation %q", op)
}

// tabOf resolves the tab a call refers to and makes sure the browser is up.
func (s *Session) tabOf(id string) (*Tab, error) {
	if !s.b.Running() {
		if err := s.b.Start(); err != nil {
			return nil, err
		}
	}
	if id == "" || id == "current" {
		if t := s.b.Current(); t != nil {
			return t, nil
		}
		return nil, fmt.Errorf("no tab is open")
	}
	if id == "new" {
		return s.b.NewTab("")
	}
	t := s.b.Tab(id)
	if t == nil {
		return nil, fmt.Errorf("no such tab: %s (tabs: %s)", id, tabIDs(s.b))
	}
	return t, nil
}

// navResult is what a navigation answers: where the tab is now, and why it may
// still be incomplete.
func navResult(t *Tab, note string) map[string]any {
	out := map[string]any{"url": t.URL(), "title": t.Title()}
	if note != "" {
		out["note"] = note
	}
	return out
}

func tabIDs(b *Browser) string {
	var ids []string
	for _, t := range b.Tabs() {
		ids = append(ids, t.ID())
	}
	return strings.Join(ids, ", ")
}

func targetOf(raw json.RawMessage) (Selector, error) {
	var a struct {
		Target json.RawMessage `json:"target"`
	}
	if err := decode(raw, &a); err != nil {
		return Selector{}, err
	}
	return ParseSelector(a.Target)
}

func decode(raw json.RawMessage, out any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("arguments: %w", err)
	}
	return nil
}

// downloads lists what the browser has downloaded into its folder.
func (b *Browser) downloads() ([]map[string]any, error) {
	dir := b.downloadDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []map[string]any{}, nil
		}
		return nil, err
	}
	out := []map[string]any{}
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".crdownload") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, map[string]any{
			"name":     e.Name(),
			"path":     filepath.Join(dir, e.Name()),
			"bytes":    info.Size(),
			"modified": info.ModTime().Format(time.RFC3339),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["name"].(string) < out[j]["name"].(string) })
	return out, nil
}
