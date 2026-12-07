// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testOptions(t *testing.T) Options {
	t.Helper()
	opts := DefaultOptions()
	opts.Headless = true
	opts.ProfileDir = filepath.Join(t.TempDir(), "profile")
	opts.DownloadDir = filepath.Join(t.TempDir(), "downloads")
	opts.DefaultTimeout = 30 * time.Second
	return opts
}

// TestTabsSurviveARestart is the answer to "does everything disappear": the
// profile keeps the logins, this keeps the pages.
func TestTabsSurviveARestart(t *testing.T) {
	if os.Getenv("BROWSER_MCP_TEST") == "" {
		t.Skip("set BROWSER_MCP_TEST=1 to run browser tests")
	}
	srv := newTestServer(t)
	opts := testOptions(t)

	b := New(opts)
	s := NewSession(b)
	if res := s.Exec(`
		t.goto("`+srv.URL+`/one");
		tab("`+srv.URL+`/two");
		tab("`+srv.URL+`/three");
		t = tab("t2");
		true
	`, 60*time.Second); !res.OK {
		t.Fatalf("setup: %s", res.Error)
	}
	b.Stop()

	// A second browser on the same profile: a restart of the module.
	b2 := New(opts)
	defer b2.Stop()
	s2 := NewSession(b2)
	res := s2.Exec(`tabs()`, 60*time.Second)
	if !res.OK {
		t.Fatalf("after restart: %s", res.Error)
	}
	list, _ := res.Value.([]any)
	if len(list) != 3 {
		t.Fatalf("restored %d tabs, want 3: %v", len(list), list)
	}
	var urls []string
	var current string
	for _, item := range list {
		m, _ := item.(map[string]any)
		urls = append(urls, m["url"].(string))
		if cur, _ := m["current"].(bool); cur {
			current, _ = m["url"].(string)
		}
	}
	for i, want := range []string{"/one", "/two", "/three"} {
		if !strings.HasSuffix(urls[i], want) {
			t.Fatalf("tab %d is %q, want ...%s", i, urls[i], want)
		}
	}
	if !strings.HasSuffix(current, "/two") {
		t.Fatalf("the current tab is %q, want .../two", current)
	}
}

// TestIdleStopsTheBrowser checks that a silent browser goes to sleep instead of
// holding 300 MB until the installation restarts.
func TestIdleStopsTheBrowser(t *testing.T) {
	if os.Getenv("BROWSER_MCP_TEST") == "" {
		t.Skip("set BROWSER_MCP_TEST=1 to run browser tests")
	}
	srv := newTestServer(t)
	opts := testOptions(t)
	opts.IdleTimeout = 300 * time.Millisecond

	b := New(opts)
	s := NewSession(b)
	if res := s.Exec(`t.goto("`+srv.URL+`"); true`, 40*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}
	if !b.Running() {
		t.Fatal("the browser must be running after a call")
	}
	if b.IdleFor() < 250*time.Millisecond {
		time.Sleep(250 * time.Millisecond)
	}

	ctx, cancel := contextWithCancel()
	defer cancel()
	go b.watchIdle(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !b.Running() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("an idle browser must stop")
}
