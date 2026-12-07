// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func jsonServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/items" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"id":1},{"id":2}],"total":2}`))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><title>N</title>
			<button id=load onclick="fetch('/api/items').then(function(){document.title='loaded'})">load</button>
			<div id=out></div>`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestWaitForResponseReadsTheData is the case "the page renders from JSON":
// the answer is the response, not the DOM.
func TestWaitForResponseReadsTheData(t *testing.T) {
	s := newTestSession(t)
	srv := jsonServer(t)
	if res := s.Exec(`t.goto("`+srv.URL+`"); true`, 40*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}

	res := s.Exec(`
		t.click("css=#load");
		var r = t.waitForResponse("/api/items", {status: 200, timeout_ms: 10000});
		var body = t.responseBody(r);
		({url: r.url, status: r.status, total: JSON.parse(body).total})
	`, 40*time.Second)
	if !res.OK {
		t.Fatalf("waitForResponse: %s", res.Error)
	}
	value, _ := res.Value.(map[string]any)
	if value["status"] != float64(200) {
		t.Fatalf("status = %v", value["status"])
	}
	if value["total"] != float64(2) {
		t.Fatalf("body was not read: %v", value)
	}
}

// TestAssertionsSayWhatFailed checks that e2e scripts get a readable failure.
func TestAssertionsSayWhatFailed(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)
	if res := s.Exec(`t.goto("`+srv.URL+`"); true`, 40*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}

	if res := s.Exec(`t.assertText({role: "button", name: "Press me"}, "Press")`, 20*time.Second); res.OK {
		t.Fatalf("assertText with a good value must pass: %s", res.Error)
	}
	if res := s.Exec(`t.assertText({role: "button", name: "Press me"}, "Save")`, 20*time.Second); res.OK {
		t.Fatal("assertText with a wrong value must fail")
	} else if !strings.Contains(res.Error, "assertText") || !strings.Contains(res.Error, "Save") {
		t.Fatalf("the failure must say what was expected: %q", res.Error)
	}
	if res := s.Exec(`t.assertCount("css=button", 1)`, 20*time.Second); !res.OK {
		t.Fatalf("assertCount: %s", res.Error)
	}
}

// TestSnapshotDiffShowsWhatChanged answers "did the click work" with a line or
// two instead of a tree.
func TestSnapshotDiffShowsWhatChanged(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)
	if res := s.Exec(`t.goto("`+srv.URL+`"); t.snapshot(); true`, 40*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}
	res := s.Exec(`
		t.fill({label: "Name"}, "Baron");
		t.click({role: "button", name: "Press me"});
		t.sleep(300);
		t.snapshot({diff: true})
	`, 40*time.Second)
	if !res.OK {
		t.Fatalf("diff: %s", res.Error)
	}
	diff, _ := res.Value.(string)
	if !strings.Contains(diff, "changed since the previous snapshot") {
		t.Fatalf("diff = %q", diff)
	}
	if !strings.Contains(diff, "+") {
		t.Fatalf("the click changed the title, so something must be added: %q", diff)
	}
}
