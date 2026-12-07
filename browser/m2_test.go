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
	"strings"
	"testing"
	"time"
)

// TestUploadPutsFilesInTheInput checks the path a person takes through a file
// picker, without a picker: the files go straight into the input.
func TestUploadPutsFilesInTheInput(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)
	if res := s.Exec(`t.goto("`+srv.URL+`"); t.eval("document.body.insertAdjacentHTML('beforeend','<input type=file id=f multiple>')"); true`,
		40*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}

	dir := t.TempDir()
	first := filepath.Join(dir, "one.txt")
	second := filepath.Join(dir, "two.txt")
	if err := os.WriteFile(first, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("world"), 0o600); err != nil {
		t.Fatal(err)
	}

	res := s.Exec(fmt.Sprintf(`
		var r = t.upload("css=#f", [%q, %q]);
		({uploaded: r.files,
		  count: t.eval("document.querySelector('#f').files.length"),
		  first: t.eval("document.querySelector('#f').files[0].name")})
	`, first, second), 30*time.Second)
	if !res.OK {
		t.Fatalf("upload: %s", res.Error)
	}
	value, _ := res.Value.(map[string]any)
	if fmt.Sprint(value["count"]) != "2" {
		t.Fatalf("input has %v files, want 2", value["count"])
	}
	if fmt.Sprint(value["first"]) != "one.txt" {
		t.Fatalf("first file is %v", value["first"])
	}
}

// TestDownloadIsWaitedFor clicks a link that saves a file and waits for it.
func TestDownloadIsWaitedFor(t *testing.T) {
	s := newTestSession(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/file" {
			w.Header().Set("Content-Disposition", `attachment; filename="report.txt"`)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("downloaded content"))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><title>D</title><a id=dl href="/file">download</a>`))
	}))
	t.Cleanup(srv.Close)

	if res := s.Exec(`t.goto("`+srv.URL+`"); true`, 40*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}
	res := s.Exec(`t.click("css=#dl"); t.waitForDownload("report", 15000)`, 40*time.Second)
	if !res.OK {
		t.Fatalf("download: %s", res.Error)
	}
	value, _ := res.Value.(map[string]any)
	name, _ := value["name"].(string)
	if !strings.Contains(name, "report") {
		t.Fatalf("downloaded %q", name)
	}
	if size, _ := value["bytes"].(float64); size <= 0 {
		t.Fatalf("downloaded file is empty: %v", value)
	}
}

// TestFramesAreReachable checks that a call can work inside an iframe: read it
// and click in it, then come back to the page.
func TestFramesAreReachable(t *testing.T) {
	s := newTestSession(t)
	inner := `<button id=in onclick="parent.document.title='inner-clicked'">Inner</button><p id=txt>inside frame</p>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/inner" {
			_, _ = w.Write([]byte("<!doctype html><title>inner</title>" + inner))
			return
		}
		_, _ = w.Write([]byte(`<!doctype html><title>outer</title>
			<body><h1 id=out>outside</h1>
			<iframe id=f src="/inner" style="position:absolute;left:120px;top:180px;width:400px;height:220px;border:0"></iframe>`))
	}))
	t.Cleanup(srv.Close)

	if res := s.Exec(`t.goto("`+srv.URL+`"); true`, 40*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}

	// The list has the page and the frame.
	res := s.Exec(`t.frames()`, 20*time.Second)
	if !res.OK {
		t.Fatalf("frames: %s", res.Error)
	}
	list, _ := res.Value.([]any)
	if len(list) < 2 {
		t.Fatalf("frames = %v, want at least 2", res.Value)
	}

	// Inside the frame: eval and text see the frame's document.
	res = s.Exec(`
		var f = t.frame({url: "/inner"});
		var inside = t.eval("document.getElementById('txt').textContent");
		var outer = null;
		t.mainFrame();
		var after = t.eval("document.getElementById('out').textContent");
		({frame: f.url, inside: inside, after: after})
	`, 30*time.Second)
	if !res.OK {
		t.Fatalf("frame context: %s", res.Error)
	}
	value, _ := res.Value.(map[string]any)
	if value["inside"] != "inside frame" {
		t.Fatalf("inside = %v, want 'inside frame'", value["inside"])
	}
	if value["after"] != "outside" {
		t.Fatalf("after mainFrame = %v, want outside", value["after"])
	}

	// A click inside the frame lands on the frame's button.
	res = s.Exec(`
		t.frame({url: "/inner"});
		t.click({role: "button", name: "Inner"});
		t.mainFrame();
		t.sleep(300);
		t.title()
	`, 30*time.Second)
	if !res.OK {
		t.Fatalf("click in frame: %s", res.Error)
	}
	if title, _ := res.Value.(string); title != "inner-clicked" {
		t.Fatalf("title = %q: the click inside the frame did not land", title)
	}
}
