// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// TestPersonTakesTheScreen checks the button that needs no agent: a person presses it in the window
// and the screen becomes theirs (07.12.2026).
func TestPersonTakesTheScreen(t *testing.T) {
	if os.Getenv("BROWSER_MCP_TEST") == "" {
		t.Skip("set BROWSER_MCP_TEST=1 to run browser tests")
	}
	pages := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, "<!doctype html><title>Taken</title><body style='font:20px sans-serif;height:2000px'>taken by a person")
	}))
	defer pages.Close()

	a := newTestSession(t)
	if res := a.Exec(`t.goto("`+pages.URL+`/"); t.sleep(300); true`, 60*time.Second); !res.OK {
		t.Fatalf("page: %s", res.Error)
	}
	ms, err := a.b.UseScreen("127.0.0.1:7824")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ms.Close() })
	t.Cleanup(func() { _, _ = a.b.HandoverRelease() })

	opts := DefaultOptions()
	opts.Headless, opts.ProfileDir, opts.DownloadDir = true, filepath.Join(t.TempDir(), "p"), filepath.Join(t.TempDir(), "d")
	opts.WindowSize, opts.DefaultTimeout = "1300,900", 30*time.Second
	b := New(opts)
	t.Cleanup(b.Stop)
	s := NewSession(b)

	probe := `JSON.stringify({ mode: window.__mode || "", drawn: window.__drawn || 0,
		take: !!document.getElementById("take"),
		overlay: document.getElementById("empty-text").textContent.slice(0, 40) })`

	res := s.Exec(`t.goto(`+strconv.Quote("http://"+ms.addr+"/ui")+`); t.sleep(1500); t.eval(`+strconv.Quote(probe)+`)`, 90*time.Second)
	if !res.OK {
		t.Fatalf("window: %s", res.Error)
	}
	fmt.Printf("до нажатия: %v\n", res.Value)
	if ms.b.HandoverInfo() != nil {
		t.Fatalf("перехват уже был включён до нажатия")
	}

	if res := s.Exec(`t.eval("document.getElementById('take').click(); 1"); t.sleep(4000); t.eval(`+strconv.Quote(probe)+`)`, 60*time.Second); !res.OK {
		t.Fatalf("после нажатия: %s", res.Error)
	}
	got := fmt.Sprint(res.Value)
	fmt.Printf("после нажатия: %s\n", got)

	// What the page says about itself, and what the module actually sent: the window's own words are
	// the ones that matter, and they arrive with /api/hello (07.12.2026).
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if fmt.Sprint(ms.clientMode.Load()) == "stream" && ms.frames.Load() > 0 {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if ms.b.HandoverInfo() == nil {
		t.Fatalf("перехват не включился: %s", got)
	}
	if mode := fmt.Sprint(ms.clientMode.Load()); mode != "stream" {
		t.Fatalf("окно не в потоке: mode=%q", mode)
	}
	if frames := ms.frames.Load(); frames == 0 {
		t.Fatalf("модуль не отправил ни одного кадра")
	}
}
