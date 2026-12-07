// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/runtime"
)

// SnapshotOptions tunes what the accessibility snapshot shows.
type SnapshotOptions struct {
	// Within limits the output to the subtree of a ref.
	Within string `json:"within,omitempty"`
	// MaxLines truncates the output. Zero means 400.
	MaxLines int `json:"max_lines,omitempty"`
	// Interactive keeps only nodes that can be acted on.
	Interactive bool `json:"interactive,omitempty"`
	// Diff answers with what changed since the previous snapshot of this tab,
	// which is what "did my click work" really asks.
	Diff bool `json:"diff,omitempty"`
}

// interestingRoles are the roles worth a line even when they hold no ref: they
// describe the shape of the page and give the model a map to aim at.
var structuralRoles = map[string]bool{
	"region": true, "navigation": true, "main": true, "banner": true, "contentinfo": true,
	"complementary": true, "form": true, "search": true, "heading": true, "article": true,
	"section": true, "dialog": true, "alertdialog": true, "alert": true, "status": true,
	"list": true, "listitem": true, "table": true, "row": true, "cell": true,
	"columnheader": true, "rowheader": true, "grid": true, "tablist": true, "tabpanel": true,
	"menu": true, "menubar": true, "toolbar": true, "tree": true, "treegrid": true,
	"group": true, "figure": true, "tab": true, "radiogroup": true,
}

// actionableRoles get a ref: they are what a script clicks, types into or reads.
var actionableRoles = map[string]bool{
	"button": true, "link": true, "textbox": true, "searchbox": true, "checkbox": true,
	"radio": true, "combobox": true, "listbox": true, "option": true, "menuitem": true,
	"menuitemcheckbox": true, "menuitemradio": true, "tab": true, "switch": true,
	"slider": true, "spinbutton": true, "treeitem": true, "gridcell": true, "textfield": true,
	"image": true, "img": true, "menulist": true, "menulistoption": true, "comboboxselect": true,
}

// noiseRoles carry no information a script can act on: text is read with
// t.text(), not from the tree.
var noiseRoles = map[string]bool{
	"generic": true, "none": true, "InlineTextBox": true, "LineBreak": true,
	"ListMarker": true, "Paragraph": true, "RootWebArea": true,
	"ignored": true, "LabelText": true, "legend": true,
}

// Snapshot renders the accessibility tree as indented text with refs. It is the
// view the model works from: DOM dumps are an order of magnitude larger and
// contain nothing the model can aim a click at.
func (t *Tab) Snapshot(opts SnapshotOptions) (string, error) {
	if opts.MaxLines <= 0 {
		opts.MaxLines = 400
	}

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
		return "", fmt.Errorf("accessibility tree: %w", err)
	}

	byID := make(map[accessibility.NodeID]*accessibility.Node, len(nodes))
	for _, n := range nodes {
		byID[n.NodeID] = n
	}

	root := findRoot(nodes)
	if opts.Within != "" {
		backend, ok := t.refNode(opts.Within)
		if !ok {
			return "", fmt.Errorf("ref %q is unknown: take a fresh snapshot() first", opts.Within)
		}
		for _, n := range nodes {
			if n.BackendDOMNodeID == backend {
				root = n
				break
			}
		}
		if root == nil {
			return "", fmt.Errorf("ref %q is unknown: take a fresh snapshot() first", opts.Within)
		}
	}
	if root == nil {
		return "", fmt.Errorf("the page has no accessibility root yet")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "# %s — %s\n", strings.TrimSpace(t.CachedTitle()), t.CachedURL())

	state := &snapState{
		tab: t, max: opts.MaxLines, interactive: opts.Interactive,
		visited: map[accessibility.NodeID]bool{}, sb: &sb,
	}
	state.walk(byID, root, 0)

	if state.lines == 0 {
		sb.WriteString("(the tree is empty: the page may still be loading, or it renders into a canvas)\n")
	}
	if state.truncated {
		fmt.Fprintf(&sb, "… truncated at %d lines: narrow it with snapshot({within:\"e12\"}) or max_lines\n", opts.MaxLines)
	}

	full := sb.String()
	text := full
	if opts.Diff {
		text = t.diffSnapshot(full)
	}
	t.mu.Lock()
	t.lastSnap = full
	if len(t.refs) == 0 && opts.Within == "" {
		// nothing actionable was found; leave refs empty rather than stale
		t.refs = map[string]cdp.BackendNodeID{}
	}
	t.mu.Unlock()
	return text, nil
}

type snapState struct {
	tab         *Tab
	sb          *strings.Builder
	lines       int
	max         int
	interactive bool
	truncated   bool
	lastName    string
	lastValue   string
	visited     map[accessibility.NodeID]bool
}

func (s *snapState) walk(byID map[accessibility.NodeID]*accessibility.Node, n *accessibility.Node, depth int) {
	if n == nil || s.truncated || s.lines >= s.max {
		s.truncated = s.lines >= s.max
		return
	}
	if s.visited[n.NodeID] {
		return
	}
	s.visited[n.NodeID] = true

	role := axString(n.Role)
	name := strings.TrimSpace(axString(n.Name))
	depth = s.emit(n, role, name, depth)

	for _, id := range n.ChildIDs {
		s.walk(byID, byID[id], depth)
	}
}

// emit writes one line when the node deserves one and returns the depth its
// children should use.
func (s *snapState) emit(n *accessibility.Node, role, name string, depth int) int {
	if n.Ignored || noiseRoles[role] {
		return depth
	}
	// Text nodes make a document page readable. They are dropped only when the
	// line above already says the same thing, which is what an accessible name
	// of a button or a link is.
	if role == "StaticText" {
		if strings.TrimSpace(name) == "" {
			return depth
		}
		if s.repeatsLast(name) {
			return depth
		}
		fmt.Fprintf(s.sb, "%s%s\n", strings.Repeat("  ", depth), strconvQuote(truncate(name, 160)))
		s.lines++
		s.lastName = normalizeSpace(name)
		return depth
	}
	actionable := actionableRoles[strings.ToLower(role)]
	structural := structuralRoles[strings.ToLower(role)]
	if !actionable && !structural {
		return depth
	}
	if s.interactive && !actionable {
		return depth
	}
	if name == "" && !actionable && len(n.ChildIDs) == 0 {
		return depth
	}
	if name == "" && structural && !actionable {
		// an unnamed landmark still groups things; print it only if it holds lines
		return depth
	}

	ref := ""
	if actionable {
		ref = s.tab.setRef(n.BackendDOMNodeID)
	}

	var sb strings.Builder
	sb.WriteString(strings.Repeat("  ", depth))
	sb.WriteString(role)
	if name != "" {
		fmt.Fprintf(&sb, " %q", name)
	}
	if ref != "" {
		fmt.Fprintf(&sb, " [%s]", ref)
	}
	if st := axStates(n); st != "" {
		sb.WriteString(" ")
		sb.WriteString(st)
	}
	if v := normalizeSpace(axString(n.Value)); v != "" {
		s.lastValue = v
	} else {
		s.lastValue = ""
	}
	sb.WriteString("\n")
	s.sb.WriteString(sb.String())
	s.lines++
	if name != "" {
		s.lastName = normalizeSpace(name)
	}
	return depth + 1
}

// axStates renders the states a script cares about.
func axStates(n *accessibility.Node) string {
	var parts []string
	for _, p := range n.Properties {
		name := string(p.Name)
		val := axString(p.Value)
		switch name {
		case "checked":
			switch val {
			case "true":
				parts = append(parts, "checked")
			case "mixed":
				parts = append(parts, "checked=mixed")
			}
		case "pressed":
			if val == "true" {
				parts = append(parts, "pressed")
			}
		case "selected":
			if val == "true" {
				parts = append(parts, "selected")
			}
		case "expanded":
			if val == "true" {
				parts = append(parts, "expanded")
			}
		case "disabled":
			if val == "true" {
				parts = append(parts, "disabled")
			}
		case "required":
			if val == "true" {
				parts = append(parts, "required")
			}
		case "readonly":
			if val == "true" {
				parts = append(parts, "readonly")
			}
		case "invalid":
			if val != "" && val != "false" {
				parts = append(parts, "invalid")
			}
		}
	}
	if v := strings.TrimSpace(axString(n.Value)); v != "" {
		parts = append(parts, fmt.Sprintf("value=%q", truncate(v, 60)))
	}
	return strings.Join(parts, " ")
}

func findRoot(nodes []*accessibility.Node) *accessibility.Node {
	for _, n := range nodes {
		if n.ParentID == "" && !n.Ignored {
			return n
		}
	}
	for _, n := range nodes {
		if n.ParentID == "" {
			return n
		}
	}
	return nil
}

// axString decodes an accessibility value: the protocol carries it as raw JSON,
// usually a quoted string.
func axString(v *accessibility.Value) string {
	if v == nil {
		return ""
	}
	var s string
	if err := json.Unmarshal(v.Value, &s); err == nil {
		return s
	}
	var anyVal any
	if err := json.Unmarshal(v.Value, &anyVal); err == nil {
		switch x := anyVal.(type) {
		case float64:
			return fmt.Sprintf("%g", x)
		case bool:
			return fmt.Sprintf("%t", x)
		case nil:
			return ""
		}
	}
	return strings.Trim(string(v.Value), `"`)
}

// repeatsLast reports whether the text only repeats what the line above already
// said. An accessible name of a control is followed in the tree by the label it
// was computed from — "button "Найти"" and then "Найти" — and on a page with a
// hundred of them that doubles the snapshot for nothing.
func (s *snapState) repeatsLast(text string) bool {
	want := normalizeSpace(text)
	if want == "" {
		return false
	}
	if s.lastName != "" && (want == s.lastName || strings.Contains(s.lastName, want)) {
		return true
	}
	// The value of a field is printed on its own line: the text node inside the
	// field repeats it.
	if s.lastValue != "" && want == s.lastValue {
		return true
	}
	return false
}

// strconvQuote renders a text line the way a reader expects: in quotes.
func strconvQuote(s string) string {
	return fmt.Sprintf("%q", s)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// axNode is one node of the accessibility tree, as much of it as the sign-in
// detection and the snapshot need.
type axNode struct {
	role    string
	name    string
	backend cdp.BackendNodeID
	ignored bool
}

// axNodes reads the accessibility tree of the frame the calls work in.
func (t *Tab) axNodes() ([]axNode, error) {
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
		return nil, err
	}
	out := make([]axNode, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, axNode{
			role:    axString(n.Role),
			name:    strings.TrimSpace(axString(n.Name)),
			backend: n.BackendDOMNodeID,
			ignored: n.Ignored,
		})
	}
	return out, nil
}

// isPasswordNode asks the DOM whether a field hides what is typed into it.
func (t *Tab) isPasswordNode(backend cdp.BackendNodeID) bool {
	var yes bool
	err := t.run(func(ctx context.Context) error {
		obj, err := dom.ResolveNode().WithBackendNodeID(backend).Do(ctx)
		if err != nil {
			return err
		}
		res, _, err := runtime.CallFunctionOn(`function(){ return !!(this.type && String(this.type).toLowerCase() === 'password') }`).
			WithObjectID(obj.ObjectID).Do(ctx)
		if err != nil {
			return err
		}
		if res.Value != nil {
			_ = json.Unmarshal(res.Value, &yes)
		}
		return nil
	}, t.b.opts.DefaultTimeout)
	return err == nil && yes
}
