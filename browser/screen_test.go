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
	"strings"
	"testing"
	"time"
)

// TestScreenPageDraws is the window a person actually looks at: it has to take the stream, draw the
// pictures, show one title per tab and add no blob request per frame (07.12.2026).
func TestScreenPageDraws(t *testing.T) {
	if os.Getenv("BROWSER_MCP_TEST") == "" {
		t.Skip("set BROWSER_MCP_TEST=1 to run browser tests")
	}
	pages := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.Trim(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if name == "" {
			name = "one"
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, "<!doctype html><title>Page %s</title><body style='font:20px sans-serif;height:3000px'>%s", name, name)
	}))
	defer pages.Close()

	a := newTestSession(t)
	if res := a.Exec(`t.goto("`+pages.URL+`/one"); tab("`+pages.URL+`/two"); t.sleep(500); true`, 60*time.Second); !res.OK {
		t.Fatalf("tabs: %s", res.Error)
	}
	ms, err := a.b.UseScreen("127.0.0.1:7823")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ms.Close() })
	if _, err := a.b.HandoverTake("current"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = a.b.HandoverRelease() }()

	opts := DefaultOptions()
	opts.Headless, opts.ProfileDir, opts.DownloadDir = true, filepath.Join(t.TempDir(), "p"), filepath.Join(t.TempDir(), "d")
	opts.WindowSize, opts.DefaultTimeout = "1300,900", 30*time.Second
	b := New(opts)
	t.Cleanup(b.Stop)
	s := NewSession(b)

	probe := `JSON.stringify({
		mode: window.__mode || "", drawn: window.__drawn || 0,
		w: document.getElementById("c").width, h: document.getElementById("c").height,
		titles: Array.prototype.map.call(document.querySelectorAll("#tabs .tab .t"), function (e) { return e.textContent; }),
		blobs: ((performance.getEntriesByType && performance.getEntriesByType("resource")) || []).filter(function (e) { return e.name.indexOf("blob:") === 0; }).length
	})`

	res := s.Exec(`t.goto(`+strconv.Quote("http://"+ms.addr+"/ui")+`); t.sleep(5000); t.eval(`+strconv.Quote(probe)+`)`, 90*time.Second)
	if !res.OK {
		t.Fatalf("window: %s", res.Error)
	}
	got := fmt.Sprint(res.Value)
	fmt.Printf("окно: %s\n", got)

	for _, want := range []string{`"mode":"stream"`, `"blobs":0`, `Page one`, `Page two`} {
		if !strings.Contains(got, want) {
			t.Fatalf("в окне нет %s: %s", want, got)
		}
	}
	if strings.Contains(got, `"drawn":0`) {
		t.Fatalf("ни одного кадра не нарисовано: %s", got)
	}

	// A scroll has to reach the page and come back as a picture.
	before := ms.frames.Load()
	wheel := `window.dispatchEvent(new WheelEvent("wheel", { deltaY: 900, clientX: 300, clientY: 300, bubbles: true, cancelable: true }))`
	if res := s.Exec(`t.eval(`+strconv.Quote(wheel)+`); t.sleep(1500); true`, 30*time.Second); !res.OK {
		t.Fatalf("wheel: %s", res.Error)
	}
	if after := ms.frames.Load(); after <= before {
		t.Fatalf("прокрутка не дала кадров: %d -> %d", before, after)
	}
}
