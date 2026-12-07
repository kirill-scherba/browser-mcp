// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
)

// FrameInfo describes one frame of the page.
type FrameInfo struct {
	ID     string `json:"id"`
	URL    string `json:"url,omitempty"`
	Name   string `json:"name,omitempty"`
	Parent string `json:"parent,omitempty"`
	Depth  int    `json:"depth"`
}

// Frames lists the frames of the page, the main one first.
func (t *Tab) Frames() ([]FrameInfo, error) {
	var out []FrameInfo
	err := t.run(func(ctx context.Context) error {
		tree, err := page.GetFrameTree().Do(ctx)
		if err != nil {
			return err
		}
		var walk func(f *page.FrameTree, depth int)
		walk = func(f *page.FrameTree, depth int) {
			if f == nil || f.Frame == nil {
				return
			}
			out = append(out, FrameInfo{
				ID:    string(f.Frame.ID),
				URL:   f.Frame.URL + fragmentOf(f.Frame.URLFragment),
				Name:  f.Frame.Name,
				Depth: depth,
			})
			for _, child := range f.ChildFrames {
				walk(child, depth+1)
			}
		}
		walk(tree, 0)
		return nil
	}, 20*time.Second)
	return out, err
}

func fragmentOf(fragment string) string {
	if fragment == "" {
		return ""
	}
	return "#" + fragment
}

// FrameSelector names a frame: by position in the list, by URL substring or by
// its name attribute.
type FrameSelector struct {
	Index int    `json:"index,omitempty"`
	URL   string `json:"url,omitempty"`
	Name  string `json:"name,omitempty"`
}

// UseFrame makes the following calls work inside that frame: element search,
// eval, text and counting run in the frame's own JavaScript context. The main
// frame is index 0.
func (t *Tab) UseFrame(sel FrameSelector) (FrameInfo, error) {
	frames, err := t.Frames()
	if err != nil {
		return FrameInfo{}, err
	}
	var found *FrameInfo
	for i := range frames {
		f := frames[i]
		switch {
		case sel.Name != "":
			if f.Name == sel.Name {
				found = &f
			}
		case sel.URL != "":
			if strings.Contains(f.URL, sel.URL) {
				found = &f
			}
		default:
			if i == sel.Index {
				found = &f
			}
		}
		if found != nil {
			break
		}
	}
	if found == nil {
		return FrameInfo{}, fmt.Errorf("no frame matches %+v (frames: %d)", sel, len(frames))
	}

	var ctxID runtime.ExecutionContextID
	err = t.run(func(ctx context.Context) error {
		id, err := page.CreateIsolatedWorld(cdp.FrameID(found.ID)).WithWorldName("browser-mcp").Do(ctx)
		if err != nil {
			return err
		}
		ctxID = id
		return nil
	}, 20*time.Second)
	if err != nil {
		return FrameInfo{}, err
	}

	t.mu.Lock()
	t.frameCtxID = ctxID
	t.frameID = found.ID
	t.mu.Unlock()
	return *found, nil
}

// UseMainFrame returns to the page itself.
func (t *Tab) UseMainFrame() {
	t.mu.Lock()
	t.frameCtxID = 0
	t.frameID = ""
	t.mu.Unlock()
}

// Frame returns the frame the calls work in, or "" for the main one.
func (t *Tab) Frame() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.frameID
}
