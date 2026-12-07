// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/storage"
	"github.com/go-json-experiment/json/jsontext"
)

// ClickOptions tunes a click.
type ClickOptions struct {
	// XY clicks at page coordinates instead of the element centre.
	XY []float64 `json:"xy,omitempty"`
	// Button is left, right or middle.
	Button string `json:"button,omitempty"`
	// Count is 1 for a click, 2 for a double click.
	Count int `json:"count,omitempty"`
	// Force skips the visibility check.
	Force bool `json:"force,omitempty"`
}

func (o ClickOptions) button() input.MouseButton {
	switch o.Button {
	case "right":
		return input.Right
	case "middle":
		return input.Middle
	default:
		return input.Left
	}
}

// Click presses the mouse at a real coordinate. The event goes through the
// browser input pipeline, so controls that ignore element.click() — and sites
// that look for trusted events — behave the same as for a person.
func (t *Tab) Click(sel Selector, opts ClickOptions) error {
	if len(opts.XY) == 2 {
		return t.mouseClick(opts.XY[0], opts.XY[1], opts)
	}
	backend, err := t.Find(sel)
	if err != nil {
		return err
	}
	x, y, err := t.centerOf(backend, !opts.Force)
	if err != nil {
		return err
	}
	return t.mouseClick(x, y, opts)
}

func (t *Tab) mouseClick(x, y float64, opts ClickOptions) error {
	count := opts.Count
	if count <= 0 {
		count = 1
	}
	return t.run(func(ctx context.Context) error {
		if err := input.DispatchMouseEvent(input.MouseMoved, x, y).
			WithButton(input.None).WithButtons(0).Do(ctx); err != nil {
			return err
		}
		for i := 1; i <= count; i++ {
			if err := input.DispatchMouseEvent(input.MousePressed, x, y).
				WithButton(opts.button()).WithButtons(buttonsFor(opts.button())).WithClickCount(int64(i)).Do(ctx); err != nil {
				return err
			}
			if err := input.DispatchMouseEvent(input.MouseReleased, x, y).
				WithButton(opts.button()).WithButtons(0).WithClickCount(int64(i)).Do(ctx); err != nil {
				return err
			}
		}
		return nil
	}, t.b.opts.DefaultTimeout)
}

func buttonsFor(b input.MouseButton) int64 {
	switch b {
	case input.Right:
		return 2
	case input.Middle:
		return 4
	default:
		return 1
	}
}

// Hover moves the mouse over an element.
func (t *Tab) Hover(sel Selector) error {
	backend, err := t.Find(sel)
	if err != nil {
		return err
	}
	x, y, err := t.centerOf(backend, true)
	if err != nil {
		return err
	}
	return t.run(func(ctx context.Context) error {
		return input.DispatchMouseEvent(input.MouseMoved, x, y).WithButton(input.None).Do(ctx)
	}, t.b.opts.DefaultTimeout)
}

// Drag moves the mouse from one element to another with the button held.
func (t *Tab) Drag(from, to Selector) error {
	fromBackend, err := t.Find(from)
	if err != nil {
		return err
	}
	toBackend, err := t.Find(to)
	if err != nil {
		return err
	}
	x1, y1, err := t.centerOf(fromBackend, true)
	if err != nil {
		return err
	}
	x2, y2, err := t.centerOf(toBackend, true)
	if err != nil {
		return err
	}
	return t.run(func(ctx context.Context) error {
		if err := input.DispatchMouseEvent(input.MouseMoved, x1, y1).WithButton(input.None).Do(ctx); err != nil {
			return err
		}
		if err := input.DispatchMouseEvent(input.MousePressed, x1, y1).
			WithButton(input.Left).WithButtons(1).WithClickCount(1).Do(ctx); err != nil {
			return err
		}
		steps := 10
		for i := 1; i <= steps; i++ {
			x := x1 + (x2-x1)*float64(i)/float64(steps)
			y := y1 + (y2-y1)*float64(i)/float64(steps)
			if err := input.DispatchMouseEvent(input.MouseMoved, x, y).
				WithButton(input.Left).WithButtons(1).Do(ctx); err != nil {
				return err
			}
		}
		return input.DispatchMouseEvent(input.MouseReleased, x2, y2).
			WithButton(input.Left).WithButtons(0).WithClickCount(1).Do(ctx)
	}, t.b.opts.DefaultTimeout)
}

// centerOf computes the visible centre of an element in page coordinates.
func (t *Tab) centerOf(backend cdp.BackendNodeID, scroll bool) (float64, float64, error) {
	var x, y float64
	err := t.run(func(ctx context.Context) error {
		if scroll {
			if err := dom.ScrollIntoViewIfNeeded().WithBackendNodeID(backend).Do(ctx); err != nil {
				return err
			}
		}
		box, err := dom.GetBoxModel().WithBackendNodeID(backend).Do(ctx)
		if err != nil {
			return fmt.Errorf("element has no box (hidden or detached): %w", err)
		}
		q := box.Content
		// The box model is already in the coordinates of the page that receives
		// the click, frames included: no offset has to be added, and adding one
		// was the first guess and a wrong one (07.12.2026).
		x = (q[0] + q[2] + q[4] + q[6]) / 4
		y = (q[1] + q[3] + q[5] + q[7]) / 4
		return nil
	}, t.b.opts.DefaultTimeout)
	return x, y, err
}

// focusNode moves focus into an element and selects its current content.
func (t *Tab) focusNode(backend cdp.BackendNodeID) error {
	return t.run(func(ctx context.Context) error {
		obj, err := dom.ResolveNode().WithBackendNodeID(backend).Do(ctx)
		if err != nil {
			return err
		}
		_, _, err = runtime.CallFunctionOn(`function(){
			if (this.scrollIntoViewIfNeeded) this.scrollIntoViewIfNeeded();
			this.focus();
			if (this.select) { try { this.select(); } catch (e) {} }
			else if (this.isContentEditable) {
				const r = document.createRange(); r.selectNodeContents(this);
				const s = window.getSelection(); s.removeAllRanges(); s.addRange(r);
			}
			return true;
		}`).WithObjectID(obj.ObjectID).Do(ctx)
		return err
	}, t.b.opts.DefaultTimeout)
}

// Fill puts text into a field: focus, select what is there, insert. It returns
// what the field holds afterwards, so a script can verify the site accepted it.
func (t *Tab) Fill(sel Selector, text string) (string, error) {
	backend, err := t.Find(sel)
	if err != nil {
		return "", err
	}
	if err := t.focusNode(backend); err != nil {
		return "", err
	}
	if err := t.run(func(ctx context.Context) error {
		return input.InsertText(text).Do(ctx)
	}, t.b.opts.DefaultTimeout); err != nil {
		return "", err
	}
	return t.value(backend)
}

// value reads the value of an element as the page sees it.
func (t *Tab) value(backend cdp.BackendNodeID) (string, error) {
	var out string
	err := t.run(func(ctx context.Context) error {
		obj, err := dom.ResolveNode().WithBackendNodeID(backend).Do(ctx)
		if err != nil {
			return err
		}
		res, _, err := runtime.CallFunctionOn(`function(){
			if (this.value !== undefined) return String(this.value);
			if (this.isContentEditable) return this.innerText;
			return this.innerText !== undefined ? this.innerText : '';
		}`).WithObjectID(obj.ObjectID).Do(ctx)
		if err != nil {
			return err
		}
		if res.Value != nil {
			_ = json.Unmarshal(res.Value, &out)
		}
		return nil
	}, t.b.opts.DefaultTimeout)
	return out, err
}

// Type sends real keystrokes, one key at a time. Slower than Fill, but it is
// what a page that listens for keydown expects.
func (t *Tab) Type(sel Selector, text string, delay time.Duration) (string, error) {
	backend, err := t.Find(sel)
	if err != nil {
		return "", err
	}
	if err := t.focusNode(backend); err != nil {
		return "", err
	}
	for _, r := range text {
		if err := t.pressKey(string(r), 0); err != nil {
			return "", err
		}
		if delay > 0 {
			time.Sleep(delay)
		}
	}
	return t.value(backend)
}

// Press sends a key or a combination such as "Enter", "Control+a", "Shift+Tab".
func (t *Tab) Press(combo string) error {
	return t.pressKey(combo, 0)
}

// ScrollBy scrolls the page by dy pixels, or an element into view when sel is
// given.
func (t *Tab) ScrollBy(sel *Selector, dy, dx float64) error {
	if sel != nil {
		backend, err := t.Find(*sel)
		if err != nil {
			return err
		}
		return t.run(func(ctx context.Context) error {
			return dom.ScrollIntoViewIfNeeded().WithBackendNodeID(backend).Do(ctx)
		}, t.b.opts.DefaultTimeout)
	}
	var size []float64
	if err := t.Evaluate("[window.innerWidth/2, window.innerHeight/2]", &size); err != nil || len(size) != 2 {
		size = []float64{400, 300}
	}
	return t.run(func(ctx context.Context) error {
		p := input.DispatchMouseEvent(input.MouseWheel, size[0], size[1])
		p.DeltaX, p.DeltaY = dx, dy
		return p.Do(ctx)
	}, t.b.opts.DefaultTimeout)
}

// SelectOption picks an option in a native select.
func (t *Tab) SelectOption(sel Selector, values []string) ([]string, error) {
	backend, err := t.Find(sel)
	if err != nil {
		return nil, err
	}
	vals, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	var out []string
	err = t.run(func(ctx context.Context) error {
		obj, err := dom.ResolveNode().WithBackendNodeID(backend).Do(ctx)
		if err != nil {
			return err
		}
		expr := fmt.Sprintf(`function(vals){
			const el = this;
			if (el.tagName !== 'SELECT') throw new Error('not a <select>');
			const wanted = vals.map(String);
			for (const o of el.options) o.selected = wanted.includes(o.value) || wanted.includes(o.text.trim());
			el.dispatchEvent(new Event('input', {bubbles:true}));
			el.dispatchEvent(new Event('change', {bubbles:true}));
			return Array.from(el.selectedOptions).map(o => o.value);
		}`)
		res, _, err := runtime.CallFunctionOn(expr).WithObjectID(obj.ObjectID).
			WithArguments([]*runtime.CallArgument{runtimeArg(vals)}).Do(ctx)
		if err != nil {
			return err
		}
		if res.Value != nil {
			_ = json.Unmarshal(res.Value, &out)
		}
		return nil
	}, t.b.opts.DefaultTimeout)
	return out, err
}

// runtimeArg wraps raw JSON for CallFunctionOn.
func runtimeArg(raw []byte) *runtime.CallArgument {
	return &runtime.CallArgument{Value: jsontext.Value(raw)}
}

// SetChecked turns a checkbox or switch on or off, and does nothing when it is
// already in the wanted state.
func (t *Tab) SetChecked(sel Selector, want bool) (bool, error) {
	backend, err := t.Find(sel)
	if err != nil {
		return false, err
	}
	now, err := t.checkedOf(backend)
	if err != nil {
		return false, err
	}
	if now == want {
		return now, nil
	}
	x, y, err := t.centerOf(backend, true)
	if err != nil {
		return false, err
	}
	if err := t.mouseClick(x, y, ClickOptions{}); err != nil {
		return false, err
	}
	return t.checkedOf(backend)
}

func (t *Tab) checkedOf(backend cdp.BackendNodeID) (bool, error) {
	var out bool
	err := t.run(func(ctx context.Context) error {
		obj, err := dom.ResolveNode().WithBackendNodeID(backend).Do(ctx)
		if err != nil {
			return err
		}
		res, _, err := runtime.CallFunctionOn(`function(){
			if (this.tagName === 'INPUT') return !!this.checked;
			if (this.getAttribute) return this.getAttribute('aria-checked') === 'true';
			return false;
		}`).WithObjectID(obj.ObjectID).Do(ctx)
		if err != nil {
			return err
		}
		if res.Value != nil {
			_ = json.Unmarshal(res.Value, &out)
		}
		return nil
	}, t.b.opts.DefaultTimeout)
	return out, err
}

// Text reads the visible text of an element; with no selector it reads the body.
func (t *Tab) Text(sel *Selector) (string, error) {
	if sel == nil {
		var out string
		err := t.Evaluate("document.body ? document.body.innerText : ''", &out)
		return out, err
	}
	backend, err := t.Find(*sel)
	if err != nil {
		return "", err
	}
	return t.value(backend)
}

// Attr reads an attribute.
func (t *Tab) Attr(sel Selector, name string) (string, error) {
	backend, err := t.Find(sel)
	if err != nil {
		return "", err
	}
	var out string
	err = t.run(func(ctx context.Context) error {
		obj, err := dom.ResolveNode().WithBackendNodeID(backend).Do(ctx)
		if err != nil {
			return err
		}
		res, _, err := runtime.CallFunctionOn(`function(n){var v=this.getAttribute(n);return v===null?'':String(v)}`).
			WithObjectID(obj.ObjectID).
			WithArguments([]*runtime.CallArgument{runtimeArg([]byte(fmt.Sprintf("%q", name)))}).Do(ctx)
		if err != nil {
			return err
		}
		if res.Value != nil {
			_ = json.Unmarshal(res.Value, &out)
		}
		return nil
	}, t.b.opts.DefaultTimeout)
	return out, err
}

// HTML reads the outer HTML of an element, or of the document.
func (t *Tab) HTML(sel *Selector) (string, error) {
	if sel == nil {
		var out string
		err := t.Evaluate("document.documentElement.outerHTML", &out)
		return out, err
	}
	backend, err := t.Find(*sel)
	if err != nil {
		return "", err
	}
	var out string
	err = t.run(func(ctx context.Context) error {
		html, err := dom.GetOuterHTML().WithBackendNodeID(backend).Do(ctx)
		if err != nil {
			return err
		}
		out = html
		return nil
	}, t.b.opts.DefaultTimeout)
	return out, err
}

// Visible reports whether an element is rendered and on screen.
func (t *Tab) Visible(sel Selector) (bool, error) {
	backend, err := t.Find(sel)
	if err != nil {
		var nf *ErrNotFound
		if asErr(err, &nf) {
			return false, nil
		}
		return false, err
	}
	var out bool
	err = t.run(func(ctx context.Context) error {
		obj, err := dom.ResolveNode().WithBackendNodeID(backend).Do(ctx)
		if err != nil {
			return err
		}
		res, _, err := runtime.CallFunctionOn(`function(){
			const r = this.getBoundingClientRect();
			if (r.width <= 0 || r.height <= 0) return false;
			const st = getComputedStyle(this);
			if (st.visibility === 'hidden' || st.display === 'none' || st.opacity === '0') return false;
			return !!(r.bottom > 0 && r.top < innerHeight && r.right > 0 && r.left < innerWidth);
		}`).WithObjectID(obj.ObjectID).Do(ctx)
		if err != nil {
			return err
		}
		if res.Value != nil {
			_ = json.Unmarshal(res.Value, &out)
		}
		return nil
	}, t.b.opts.DefaultTimeout)
	return out, err
}

// WaitCondition describes what a script waits for.
type WaitCondition struct {
	CSS   string `json:"css,omitempty"`
	Text  string `json:"text,omitempty"`
	Role  string `json:"role,omitempty"`
	Name  string `json:"name,omitempty"`
	URL   string `json:"url,omitempty"`
	Gone  bool   `json:"gone,omitempty"`
	Ref   string `json:"ref,omitempty"`
	Exact bool   `json:"exact,omitempty"`
	// State is "visible" (default) or "attached".
	State string `json:"state,omitempty"`
}

func (c WaitCondition) selector() (Selector, bool) {
	switch {
	case c.CSS != "":
		return Selector{CSS: c.CSS}, true
	case c.Ref != "":
		return Selector{Ref: c.Ref}, true
	case c.Role != "":
		return Selector{Role: c.Role, Name: c.Name, Exact: c.Exact}, true
	case c.Text != "":
		return Selector{Text: c.Text, Exact: c.Exact}, true
	}
	return Selector{}, false
}

// WaitFor polls until the condition holds or the timeout runs out. It is the
// one place where a script is allowed to block, which is why browser_exec has a
// timeout of its own.
func (t *Tab) WaitFor(cond WaitCondition, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		ok, err := t.check(cond)
		if err == nil && ok {
			return nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("waitFor timed out after %s: %w", timeout, err)
			}
			return fmt.Errorf("waitFor timed out after %s: %s", timeout, describeWait(cond))
		}
		time.Sleep(120 * time.Millisecond)
	}
}

func (t *Tab) check(cond WaitCondition) (bool, error) {
	if cond.URL != "" {
		cur := t.URL()
		matched := cur == cond.URL || containsFold(cur, cond.URL)
		if cond.Gone {
			return !matched, nil
		}
		return matched, nil
	}
	sel, ok := cond.selector()
	if !ok {
		return false, fmt.Errorf("waitFor needs one of: css, text, role, url, ref")
	}
	if cond.Gone {
		if _, err := t.Find(sel); err != nil {
			var nf *ErrNotFound
			if asErr(err, &nf) {
				return true, nil
			}
			return false, err
		}
		return false, nil
	}
	if cond.State == "attached" {
		if _, err := t.Find(sel); err != nil {
			var nf *ErrNotFound
			if asErr(err, &nf) {
				return false, nil
			}
			return false, err
		}
		return true, nil
	}
	return t.Visible(sel)
}

func describeWait(c WaitCondition) string {
	switch {
	case c.URL != "":
		if c.Gone {
			return "url to leave " + c.URL
		}
		return "url to contain " + c.URL
	case c.CSS != "":
		return "css=" + c.CSS
	case c.Ref != "":
		return "ref=" + c.Ref
	case c.Role != "":
		return fmt.Sprintf("role=%s name=%q", c.Role, c.Name)
	case c.Text != "":
		return fmt.Sprintf("text=%q", c.Text)
	}
	return "condition"
}

// ReadClipboard returns the text clipboard content.
func (t *Tab) ReadClipboard() (string, error) {
	var out string
	err := t.Evaluate(`navigator.clipboard.readText().catch(e => '')`, &out)
	return out, err
}

// WriteClipboard puts text into the clipboard.
func (t *Tab) WriteClipboard(text string) error {
	raw, _ := json.Marshal(text)
	return t.Evaluate(fmt.Sprintf(`navigator.clipboard.writeText(%s).then(()=>true).catch(()=>false)`, raw), nil)
}

// ClearStorage wipes cookies for the current site, which is how a script gets
// out of a poisoned session.
func (t *Tab) ClearStorage() error {
	return t.run(func(ctx context.Context) error {
		return storage.ClearCookies().Do(ctx)
	}, t.b.opts.DefaultTimeout)
}
