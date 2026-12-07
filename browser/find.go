// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/runtime"
)

// ErrNotFound marks a selector that matched nothing, so the caller can answer
// with a fresh snapshot instead of a bare error.
type ErrNotFound struct{ Selector string }

func (e *ErrNotFound) Error() string { return "no element matching " + e.Selector }

var refPattern = regexp.MustCompile(`^e\d+$`)

// Selector is how a script names an element. A plain string is a ref ("e12")
// or a CSS selector, in that order.
type Selector struct {
	Ref         string `json:"ref,omitempty"`
	CSS         string `json:"css,omitempty"`
	Role        string `json:"role,omitempty"`
	Name        string `json:"name,omitempty"`
	Text        string `json:"text,omitempty"`
	Label       string `json:"label,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	TestID      string `json:"testid,omitempty"`
	XPath       string `json:"xpath,omitempty"`
	Index       int    `json:"index,omitempty"`
	Exact       bool   `json:"exact,omitempty"`
}

// ParseSelector accepts either a JSON string or a JSON object.
func ParseSelector(raw json.RawMessage) (Selector, error) {
	if len(raw) == 0 {
		return Selector{}, fmt.Errorf("selector is missing")
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return parseSelectorString(s), nil
	}
	var sel Selector
	if err := json.Unmarshal(raw, &sel); err != nil {
		return Selector{}, fmt.Errorf("selector: %w", err)
	}
	if err := sel.validate(); err != nil {
		return Selector{}, err
	}
	return sel, nil
}

func parseSelectorString(s string) Selector {
	s = strings.TrimSpace(s)
	if refPattern.MatchString(s) {
		return Selector{Ref: s}
	}
	// Playwright-style prefixes are what models reach for first: accept them.
	if kind, rest, ok := strings.Cut(s, "="); ok {
		switch strings.ToLower(kind) {
		case "ref":
			return Selector{Ref: rest}
		case "css":
			return Selector{CSS: rest}
		case "text":
			return Selector{Text: rest}
		case "xpath":
			return Selector{XPath: rest}
		case "role":
			return Selector{Role: rest}
		case "label":
			return Selector{Label: rest}
		case "placeholder":
			return Selector{Placeholder: rest}
		case "testid", "test-id":
			return Selector{TestID: rest}
		}
	}
	if strings.HasPrefix(s, "//") || strings.HasPrefix(s, "(") {
		return Selector{XPath: s}
	}
	return Selector{CSS: s}
}

func (s Selector) validate() error {
	if s.Ref == "" && s.CSS == "" && s.Role == "" && s.Name == "" && s.Text == "" &&
		s.Label == "" && s.Placeholder == "" && s.TestID == "" && s.XPath == "" {
		return fmt.Errorf("selector needs one of: ref, css, role, text, label, placeholder, testid, xpath")
	}
	return nil
}

func (s Selector) String() string {
	switch {
	case s.Ref != "":
		return "ref=" + s.Ref
	case s.CSS != "":
		return "css=" + s.CSS
	case s.XPath != "":
		return "xpath=" + s.XPath
	case s.Role != "" && s.Name != "":
		return fmt.Sprintf("role=%s name=%q", s.Role, s.Name)
	case s.Role != "":
		return "role=" + s.Role
	case s.Text != "":
		return fmt.Sprintf("text=%q", s.Text)
	case s.Label != "":
		return fmt.Sprintf("label=%q", s.Label)
	case s.Placeholder != "":
		return fmt.Sprintf("placeholder=%q", s.Placeholder)
	case s.TestID != "":
		return "testid=" + s.TestID
	}
	return "?"
}

// Find resolves a selector to a backend node id.
func (t *Tab) Find(sel Selector) (cdp.BackendNodeID, error) {
	if err := sel.validate(); err != nil {
		return 0, err
	}
	if sel.Ref != "" {
		n, ok := t.refNode(sel.Ref)
		if !ok {
			return 0, fmt.Errorf("ref %q is unknown: take a fresh snapshot() first", sel.Ref)
		}
		return n, nil
	}
	if sel.Role != "" {
		return t.findByRole(sel)
	}
	obj, err := t.findObject(sel)
	if err != nil {
		return 0, err
	}
	if obj == nil || obj.ObjectID == "" {
		return 0, &ErrNotFound{Selector: sel.String()}
	}

	var backend cdp.BackendNodeID
	err = t.run(func(ctx context.Context) error {
		nodeID, err := dom.RequestNode(obj.ObjectID).Do(ctx)
		if err != nil {
			return err
		}
		node, err := dom.DescribeNode().WithNodeID(nodeID).Do(ctx)
		if err != nil {
			return err
		}
		backend = node.BackendNodeID
		return nil
	}, t.b.opts.DefaultTimeout)
	if err != nil {
		return 0, fmt.Errorf("resolve %s: %w", sel.String(), err)
	}
	return backend, nil
}

// findByRole matches the accessibility tree: role plus an accessible name.
func (t *Tab) findByRole(sel Selector) (cdp.BackendNodeID, error) {
	var nodes []*accessibility.Node
	err := t.run(func(ctx context.Context) error {
		if err := accessibility.Enable().Do(ctx); err != nil {
			return err
		}
		req := accessibility.GetFullAXTree()
		if frame := t.ActiveFrame(); frame != "" {
			req = req.WithFrameID(cdp.FrameID(frame))
		}
		var err error
		nodes, err = req.Do(ctx)
		return err
	}, t.b.opts.DefaultTimeout)
	if err != nil {
		return 0, fmt.Errorf("accessibility tree: %w", err)
	}

	want := strings.ToLower(sel.Role)
	wantName := normalizeSpace(sel.Name)
	seen := 0
	for _, n := range nodes {
		if n.Ignored || strings.ToLower(axString(n.Role)) != want {
			continue
		}
		if wantName != "" {
			got := normalizeSpace(axString(n.Name))
			if sel.Exact {
				if got != wantName {
					continue
				}
			} else if !strings.Contains(strings.ToLower(got), strings.ToLower(wantName)) {
				continue
			}
		}
		if seen < sel.Index {
			seen++
			continue
		}
		return n.BackendDOMNodeID, nil
	}
	msg := sel.String()
	if seen > 0 {
		msg += fmt.Sprintf(" (only %d matched; index=%d)", seen+1, sel.Index)
	}
	return 0, &ErrNotFound{Selector: msg}
}

// findObject evaluates a page-side search and returns the element object.
func (t *Tab) findObject(sel Selector) (*runtime.RemoteObject, error) {
	expr := selectorExpr(sel)
	var obj *runtime.RemoteObject
	err := t.run(func(ctx context.Context) error {
		t.mu.Lock()
		ctxID := t.frameCtxID
		t.mu.Unlock()
		eval := runtime.Evaluate(expr).WithAwaitPromise(true)
		if ctxID != 0 {
			eval = eval.WithContextID(ctxID)
		}
		res, exc, err := eval.Do(ctx)
		if err != nil {
			return err
		}
		if exc != nil {
			msg := exc.Text
			if msg == "" {
				msg = "script error"
			}
			if exc.Exception != nil {
				if exc.Exception.Description != "" {
					msg = exc.Exception.Description
				} else if exc.Exception.Value != nil {
					msg = strings.Trim(string(exc.Exception.Value), `"`)
				}
			}
			return fmt.Errorf("%s", msg)
		}
		if res.ObjectID != "" {
			obj = res
		}
		return nil
	}, t.b.opts.DefaultTimeout)
	return obj, err
}

// count counts matches without resolving one.
func (t *Tab) count(sel Selector) (int, error) {
	var n int
	err := t.Evaluate(countExpr(sel), &n)
	return n, err
}

// selectorExpr is page JavaScript returning the chosen element or null.
func selectorExpr(sel Selector) string {
	q := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b)
	}
	switch {
	case sel.CSS != "":
		return fmt.Sprintf("(function(){var all=document.querySelectorAll(%s);return all.length>%d?all[%d]:null})()",
			q(sel.CSS), sel.Index, sel.Index)
	case sel.XPath != "":
		return fmt.Sprintf(`(function(){var r=document.evaluate(%s,document,null,XPathResult.ORDERED_NODE_SNAPSHOT_TYPE,null);
			return r.snapshotLength>%d?r.snapshotItem(%d):null})()`, q(sel.XPath), sel.Index, sel.Index)
	case sel.TestID != "":
		return fmt.Sprintf(`(function(){var all=document.querySelectorAll('[data-testid="'+%s+'"], [data-test-id="'+%s+'"]');
			return all.length>%d?all[%d]:null})()`, q(sel.TestID), q(sel.TestID), sel.Index, sel.Index)
	case sel.Placeholder != "":
		return fmt.Sprintf(`(function(){
			var want=%s, ex=%t;
			var all=Array.from(document.querySelectorAll('input,textarea,select,[contenteditable="true"],[placeholder]'));
			var hit=all.filter(function(el){var p=(el.getAttribute('placeholder')||'');
				return ex?p===want:p.toLowerCase().indexOf(String(want).toLowerCase())>=0});
			return hit.length>%d?hit[%d]:null})()`, q(sel.Placeholder), sel.Exact, sel.Index, sel.Index)
	case sel.Label != "":
		return fmt.Sprintf(`(function(){
			var want=%s, ex=%t, idx=%d;
			var norm=function(s){return (s||'').replace(/\s+/g,' ').trim()};
			var labels=Array.from(document.querySelectorAll('label'));
			var hit=labels.filter(function(l){var t=norm(l.textContent);
				return ex?t===want:t.toLowerCase().indexOf(String(want).toLowerCase())>=0});
			if(!hit.length) return null;
			var l=hit[idx]||null; if(!l) return null;
			if(l.control) return l.control;
			return l.querySelector('input,textarea,select,[contenteditable="true"]')||l})()`,
			q(sel.Label), sel.Exact, sel.Index)
	case sel.Text != "":
		return fmt.Sprintf(`(function(){
			var want=%s, ex=%t, idx=%d;
			var norm=function(s){return (s||'').replace(/\s+/g,' ').trim()};
			var vis=function(el){var r=el.getBoundingClientRect();
				if(r.width<=0||r.height<=0) return false;
				var st=getComputedStyle(el); return st.visibility!=='hidden'&&st.display!=='none'};
			var all=Array.from(document.querySelectorAll('body *'));
			var hit=all.filter(function(el){
				if(!vis(el)) return false;
				var t=norm(el.textContent);
				if(ex?t!==want:t.toLowerCase().indexOf(String(want).toLowerCase())<0) return false;
				return !Array.from(el.children).some(function(c){
					if(!vis(c)) return false;
					var ct=norm(c.textContent);
					return ex?ct===want:ct.toLowerCase().indexOf(String(want).toLowerCase())>=0});
			});
			return hit.length>idx?hit[idx]:null})()`, q(sel.Text), sel.Exact, sel.Index)
	}
	return "null"
}

// countExpr counts matches of the same selector.
func countExpr(sel Selector) string {
	q := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b)
	}
	switch {
	case sel.CSS != "":
		return fmt.Sprintf("document.querySelectorAll(%s).length", q(sel.CSS))
	case sel.XPath != "":
		return fmt.Sprintf(`document.evaluate(%s,document,null,XPathResult.ORDERED_NODE_SNAPSHOT_TYPE,null).snapshotLength`, q(sel.XPath))
	case sel.TestID != "":
		return fmt.Sprintf(`document.querySelectorAll('[data-testid="'+%s+'"], [data-test-id="'+%s+'"]').length`, q(sel.TestID), q(sel.TestID))
	default:
		return "1"
	}
}

func normalizeSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
