// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// maxRestoredTabs bounds what a start puts on screen: a session with forty tabs
// is a browser left running for a week, not a working set.
const maxRestoredTabs = 8

// tabEntry is one remembered page. The title is kept as well as the address: a
// tab strip that shows URLs until every page loads looks broken.
type tabEntry struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
}

// tabsState is what the browser remembers between runs: which pages were open
// and which one was current. Cookies and logins live in the profile; this file
// only answers "where was I".
type tabsState struct {
	Tabs    []tabEntry `json:"tabs"`
	Current int        `json:"current"`
	SavedAt time.Time  `json:"saved_at"`
	// URLs is the format of 0.3.5 and earlier; read, never written.
	URLs []string `json:"urls,omitempty"`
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
			state.Current = len(state.Tabs)
		}
		state.Tabs = append(state.Tabs, tabEntry{URL: url, Title: t.CachedTitle()})
		if len(state.Tabs) >= maxRestoredTabs {
			break
		}
	}

	if len(state.Tabs) == 0 {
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
func (b *Browser) loadTabs() ([]tabEntry, int) {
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
	tabs := state.Tabs
	for _, u := range state.URLs { // 0.3.5 and earlier
		tabs = append(tabs, tabEntry{URL: u})
	}
	var out []tabEntry
	for _, t := range tabs {
		if isWebURL(t.URL) && len(out) < maxRestoredTabs {
			out = append(out, t)
		}
	}
	return out, state.Current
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

// diffSnapshot answers with the lines that disappeared and the lines that
// appeared since the previous snapshot. It is a set difference, not a minimal
// edit script: for "what changed on this page" that is enough and it never lies
// about a line being new when it is not.
func (t *Tab) diffSnapshot(now string) string {
	t.mu.Lock()
	before := t.lastSnap
	t.mu.Unlock()
	if before == "" {
		return "no previous snapshot to compare with; this is the first one:\n" + now
	}
	oldLines := strings.Split(before, "\n")
	newLines := strings.Split(now, "\n")
	oldSet := map[string]int{}
	for _, l := range oldLines {
		oldSet[l]++
	}
	newSet := map[string]int{}
	for _, l := range newLines {
		newSet[l]++
	}

	var gone, came []string
	for _, l := range oldLines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if oldSet[l] > 0 && newSet[l] == 0 {
			gone = append(gone, l)
			oldSet[l] = 0
		}
	}
	for _, l := range newLines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if newSet[l] > 0 && oldSet[l] == 0 {
			came = append(came, l)
			newSet[l] = 0
		}
	}
	if len(gone) == 0 && len(came) == 0 {
		return "no change since the previous snapshot"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "changed since the previous snapshot: %d removed, %d added\n", len(gone), len(came))
	for _, l := range gone {
		fmt.Fprintf(&sb, "- %s\n", strings.TrimSpace(l))
	}
	for _, l := range came {
		fmt.Fprintf(&sb, "+ %s\n", strings.TrimSpace(l))
	}
	return sb.String()
}
