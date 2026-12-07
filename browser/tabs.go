// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// maxRestoredTabs bounds what a start puts on screen: a session with forty tabs
// is a browser left running for a week, not a working set.
const maxRestoredTabs = 8

// tabsState is what the browser remembers between runs: which pages were open
// and which one was current. Cookies and logins live in the profile; this file
// only answers "where was I".
type tabsState struct {
	URLs    []string  `json:"urls"`
	Current int       `json:"current"`
	SavedAt time.Time `json:"saved_at"`
}

func (b *Browser) tabsPath() string {
	return filepath.Join(filepath.Dir(b.opts.ProfileDir), "tabs.json")
}

// scheduleSave writes the open pages in the background. It exists because a
// navigation happens under the browser lock: saving there would take the same
// lock twice and deadlock.
func (b *Browser) scheduleSave() {
	go func() {
		b.saveMu.Lock()
		defer b.saveMu.Unlock()
		b.saveTabs()
	}()
}

// saveTabs writes the open pages. It is called after navigation and after a tab
// is opened, closed or selected, so a crash loses at most the current address.
func (b *Browser) saveTabs() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.saveTabsLocked()
}

// saveTabsLocked writes the state with the browser lock already held: Stop uses
// it to keep the last session even when it happens right after a navigation.
func (b *Browser) saveTabsLocked() {
	state := tabsState{SavedAt: time.Now()}
	current := b.current
	for _, id := range b.order {
		t, ok := b.tabs[id]
		if !ok {
			continue
		}
		url := t.CachedURL()
		if !isWebURL(url) {
			continue
		}
		if id == current {
			state.Current = len(state.URLs)
		}
		state.URLs = append(state.URLs, url)
		if len(state.URLs) >= maxRestoredTabs {
			break
		}
	}

	if len(state.URLs) == 0 {
		return
	}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(b.tabsPath()), 0o700); err != nil {
		return
	}
	_ = os.WriteFile(b.tabsPath(), raw, 0o600)
}

// loadTabs reads the pages of the previous run. An old file is ignored: a list
// from a month ago is not a session, it is a memory.
func (b *Browser) loadTabs() ([]string, int) {
	raw, err := os.ReadFile(b.tabsPath())
	if err != nil {
		return nil, 0
	}
	var state tabsState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, 0
	}
	if time.Since(state.SavedAt) > 30*24*time.Hour {
		return nil, 0
	}
	var urls []string
	for _, u := range state.URLs {
		if isWebURL(u) && len(urls) < maxRestoredTabs {
			urls = append(urls, u)
		}
	}
	return urls, state.Current
}

// isWebURL keeps the restore to pages. A file:// or devtools:// address from a
// previous run has no place in a fresh one.
func isWebURL(u string) bool {
	return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")
}

// RestoredTabs is how many pages the last start put back, for browser_status.
func (b *Browser) RestoredTabs() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.restored
}
