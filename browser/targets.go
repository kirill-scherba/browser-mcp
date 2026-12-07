// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"fmt"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// SyncTargets attaches windows and tabs the page opened itself — a Google sign-in
// opens one — and forgets the ones that closed. Without it a person driving the
// tab sees the form freeze behind a window nobody can reach (07.12.2026).
func (b *Browser) SyncTargets() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.base == nil {
		return nil
	}

	var infos []*target.Info
	err := chromedp.Run(b.base, chromedp.ActionFunc(func(ctx context.Context) error {
		var err error
		infos, err = target.GetTargets().Do(ctx)
		return err
	}))
	if err != nil {
		return err
	}

	live := map[target.ID]bool{}
	for _, info := range infos {
		if info.Type != "page" && info.Type != "tab" {
			continue
		}
		live[info.TargetID] = true
		if b.hasTargetLocked(info.TargetID) {
			// Chrome knows the address and the title of every page it has, and it
			// knows them without being asked to run a script: one list call keeps
			// the tab strip right for tabs nobody is talking to (07.12.2026).
			if tab := b.tabByTargetLocked(info.TargetID); tab != nil {
				tab.mu.Lock()
				if info.URL != "" {
					tab.url = info.URL
				}
				if info.Title != "" {
					tab.title = info.Title
				}
				tab.mu.Unlock()
			}
			continue
		}
		if err := b.attachTargetLocked(info); err != nil {
			continue
		}
	}

	// A window that closed (the sign-in came back) takes its tab with it.
	for id, tab := range b.tabs {
		if tab.target != "" && !live[tab.target] {
			tab.close()
			delete(b.tabs, id)
			for i, s := range b.order {
				if s == id {
					b.order = append(b.order[:i], b.order[i+1:]...)
					break
				}
			}
			if b.current == id {
				b.current = ""
				if len(b.order) > 0 {
					b.current = b.order[len(b.order)-1]
				}
			}
		}
	}
	return nil
}

// tabByTargetLocked finds a tab by its CDP target with the browser lock held.
func (b *Browser) tabByTargetLocked(id target.ID) *Tab {
	for _, t := range b.tabs {
		if t.target == id {
			return t
		}
	}
	return nil
}

func (b *Browser) hasTargetLocked(id target.ID) bool {
	for _, t := range b.tabs {
		if t.target == id {
			return true
		}
	}
	return false
}

// attachTargetLocked makes a Tab out of a target that already exists.
func (b *Browser) attachTargetLocked(info *target.Info) error {
	ctx, cancel := chromedp.NewContext(b.base, chromedp.WithTargetID(info.TargetID))
	t := &Tab{
		b:      b,
		ctx:    ctx,
		cancel: cancel,
		refs:   map[string]cdp.BackendNodeID{},
		target: info.TargetID,
	}
	if err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		if c := chromedp.FromContext(ctx); c == nil || c.Target == nil {
			return fmt.Errorf("no target")
		}
		return nil
	})); err != nil {
		cancel()
		return err
	}
	t.mu.Lock()
	t.url = info.URL
	t.title = info.Title
	t.mu.Unlock()

	b.seq++
	t.id = fmt.Sprintf("t%d", b.seq)
	t.attachConsole()
	_ = t.RefreshTitle()

	b.tabs[t.id] = t
	b.order = append(b.order, t.id)
	// A window that appeared while a person drives the tab is the one they need.
	b.current = t.id
	b.Touch()
	return nil
}

// SyncTargetsSoon runs SyncTargets without holding the caller for long.
func (b *Browser) SyncTargetsSoon() {
	go func() { _ = b.SyncTargets() }()
	time.Sleep(0)
}
