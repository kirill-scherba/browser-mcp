// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testPage = `<!doctype html>
<html><head><title>Probe</title></head>
<body>
<h1>Probe page</h1>
<label for="name">Name</label>
<input id="name" placeholder="your name">
<button id="go" onclick="document.title='clicked:'+document.getElementById('name').value">Press me</button>
<div id="late"></div>
<script>
  setTimeout(function(){ document.getElementById('late').innerHTML = '<p>ready now</p>'; }, 300);
</script>
</body></html>`

// newTestSession starts a headless browser for one test. It is an integration
// test: it needs a Chromium binary, and it is skipped when there is none or when
// BROWSER_MCP_TEST is not set.
func newTestSession(t *testing.T) *Session {
	t.Helper()
	return newTestSessionWith(t, nil)
}

// newTestSessionWith starts a headless browser and lets a test adjust the
// options before it does.
func newTestSessionWith(t *testing.T, adjust func(*Options)) *Session {
	t.Helper()
	if os.Getenv("BROWSER_MCP_TEST") == "" {
		t.Skip("set BROWSER_MCP_TEST=1 to run browser tests")
	}
	opts := DefaultOptions()
	opts.Headless = true
	opts.ProfileDir = filepath.Join(t.TempDir(), "profile")
	opts.DownloadDir = filepath.Join(t.TempDir(), "downloads")
	opts.DefaultTimeout = 30 * time.Second
	if adjust != nil {
		adjust(&opts)
	}

	b := New(opts)
	t.Cleanup(b.Stop)
	return NewSession(b)
}

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(testPage))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestGotoSnapshotClick(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)

	res := s.Exec(`
		var r = t.goto("`+srv.URL+`");
		t.snapshot()
	`, 40*time.Second)
	if !res.OK {
		t.Fatalf("goto failed: %s", res.Error)
	}
	snap, _ := res.Value.(string)
	if !strings.Contains(snap, `button "Press me" [e`) {
		t.Fatalf("snapshot has no button ref:\n%s", snap)
	}
	if !strings.Contains(snap, `textbox "Name" [e`) {
		t.Fatalf("snapshot has no textbox ref:\n%s", snap)
	}

	// Fill by ref taken from the snapshot, then click by role and name.
	res = s.Exec(`
		t.fill({label: "Name"}, "Baron");
		t.click({role: "button", name: "Press me"});
		t.title()
	`, 40*time.Second)
	if !res.OK {
		t.Fatalf("click failed: %s\n%s", res.Error, res.Snapshot)
	}
	if title, _ := res.Value.(string); title != "clicked:Baron" {
		t.Fatalf("title = %q, want clicked:Baron", title)
	}
}

func TestVariablesPersistBetweenCalls(t *testing.T) {
	s := newTestSession(t)

	if res := s.Exec(`var answer = 41`, 10*time.Second); !res.OK {
		t.Fatalf("first call: %s", res.Error)
	}
	res := s.Exec(`answer + 1`, 10*time.Second)
	if !res.OK {
		t.Fatalf("second call: %s", res.Error)
	}
	if n, _ := res.Value.(float64); n != 42 {
		t.Fatalf("value = %v, want 42", res.Value)
	}

	s.Reset()
	if res := s.Exec(`typeof answer`, 10*time.Second); !res.OK {
		t.Fatalf("after reset: %s", res.Error)
	} else if s, _ := res.Value.(string); s != "undefined" {
		t.Fatalf("after js_reset answer is %v, want undefined", res.Value)
	}
}

func TestWaitForAndText(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)

	res := s.Exec(`
		t.goto("`+srv.URL+`");
		t.waitFor({text: "ready now"}, 10000);
		t.text("css=#late")
	`, 40*time.Second)
	if !res.OK {
		t.Fatalf("waitFor failed: %s", res.Error)
	}
	if txt, _ := res.Value.(string); !strings.Contains(txt, "ready now") {
		t.Fatalf("text = %q", txt)
	}
}

func TestMissingSelectorAnswersWithSnapshot(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)

	res := s.Exec(`
		t.goto("`+srv.URL+`");
		t.click({role: "button", name: "Nowhere"})
	`, 40*time.Second)
	if res.OK {
		t.Fatal("click on a missing element must fail")
	}
	if !strings.Contains(res.Error, "no element matching") {
		t.Fatalf("error = %q", res.Error)
	}
	if !strings.Contains(res.Snapshot, `button "Press me"`) {
		t.Fatalf("a failed selector must bring a snapshot, got:\n%s", res.Snapshot)
	}
}

func TestScreenshotBecomesImage(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)

	res := s.Exec(`
		t.goto("`+srv.URL+`");
		t.shot()
	`, 40*time.Second)
	if !res.OK {
		t.Fatalf("shot failed: %s", res.Error)
	}
	if len(res.Images) != 1 {
		t.Fatalf("images = %d, want 1", len(res.Images))
	}
	if !strings.HasPrefix(string(res.Images[0].Data[1:4]), "PNG") {
		t.Fatalf("screenshot is not a PNG")
	}
}

func TestReturnAtTopLevel(t *testing.T) {
	s := newTestSession(t)
	res := s.Exec(`return 7`, 10*time.Second)
	if !res.OK {
		t.Fatalf("return failed: %s", res.Error)
	}
	if n, _ := res.Value.(float64); n != 7 {
		t.Fatalf("value = %v, want 7", res.Value)
	}
	if res.Note == "" {
		t.Fatal("a wrapped return must be noted")
	}
}

func TestTabsAreHandles(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)

	res := s.Exec(`
		var a = tab("`+srv.URL+`");
		var b = tab("`+srv.URL+`");
		t = b;
		tabs().length
	`, 40*time.Second)
	if !res.OK {
		t.Fatalf("tabs failed: %s", res.Error)
	}
	if n, _ := res.Value.(float64); n < 2 {
		t.Fatalf("tabs = %v, want at least 2", res.Value)
	}

	res = s.Exec(`b.close(); a.id`, 20*time.Second)
	if !res.OK {
		t.Fatalf("close failed: %s", res.Error)
	}
}


// TestGotoReturnsWhilePageKeepsLoading is the regression test for a page that
// never fires the load event: a response that starts, flushes its body and then
// stays open. Before the fix the call sat until the operation timeout.
func TestGotoReturnsWhilePageKeepsLoading(t *testing.T) {
	// The server is created before the session so that its cleanup — which waits
	// for open handlers — runs after the browser is gone.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if _, err := io.WriteString(w, `<!doctype html><html><head><title>Slow</title></head>`+
			`<body><h1>Slow page</h1><p>content is here already</p>`); err != nil {
			return
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)

	s := newTestSessionWith(t, func(o *Options) {
		o.ReadyTimeout = 2 * time.Second
	})

	start := time.Now()
	res := s.Exec(`
		var nav = t.goto("`+srv.URL+`");
		({note: nav.note || "", text: t.text("css=h1")})
	`, 60*time.Second)
	elapsed := time.Since(start)

	if !res.OK {
		t.Fatalf("goto failed: %s", res.Error)
	}
	if elapsed > 15*time.Second {
		t.Fatalf("goto took %s: it must not wait for the load event", elapsed)
	}
	value, _ := res.Value.(map[string]any)
	if note, _ := value["note"].(string); note == "" {
		t.Fatalf("a page that never finishes loading must be reported in a note, got %v", value)
	}
	if text, _ := value["text"].(string); !strings.Contains(text, "Slow page") {
		t.Fatalf("the page is not readable: %q", text)
	}
}

func TestBackAndForward(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)

	res := s.Exec(`
		t.goto("`+srv.URL+`/first");
		t.goto("`+srv.URL+`/second");
		var second = t.url();
		t.back();
		var first = t.url();
		t.forward();
		({second: second, first: first, forward: t.url()})
	`, 60*time.Second)
	if !res.OK {
		t.Fatalf("history failed: %s", res.Error)
	}
	value, _ := res.Value.(map[string]any)
	if first, _ := value["first"].(string); !strings.HasSuffix(first, "/first") {
		t.Fatalf("back went to %q", first)
	}
	if forward, _ := value["forward"].(string); !strings.HasSuffix(forward, "/second") {
		t.Fatalf("forward went to %q", forward)
	}
}
