// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// TestPageScrollsSideways checks a page wider than the window: the frame carries the horizontal
// position, and a sideways wheel moves it (08.12.2026).
func TestPageScrollsSideways(t *testing.T) {
	if os.Getenv("BROWSER_MCP_TEST") == "" {
		t.Skip("set BROWSER_MCP_TEST=1 to run browser tests")
	}
	pages := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><title>Wide</title>
			<body style="margin:0"><div style="width:2000px;height:800px;background:linear-gradient(90deg,#222,#8cf)">wide</div></body>`)
	}))
	defer pages.Close()

	a := newTestSession(t)
	if res := a.Exec(`t.goto("`+pages.URL+`/"); t.sleep(300); true`, 60*time.Second); !res.OK {
		t.Fatalf("page: %s", res.Error)
	}
	ms, err := a.b.UseScreen("127.0.0.1:7832")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ms.Close() })
	if _, err := a.b.HandoverTake("current"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = a.b.HandoverRelease() }()

	_, token, _ := ms.current()
	base := "http://" + ms.addr

	body, _ := json.Marshal(map[string]any{"w": 800, "h": 600, "dpr": 1})
	req, _ := http.NewRequest(http.MethodPost, base+"/api/viewport?t="+token, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	time.Sleep(500 * time.Millisecond)

	frame := func() (sx, sw, vw float64) {
		r, err := http.Get(base + "/api/frame?q=40&t=" + token + "&have=0")
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var f struct {
			SX, SW, VW float64
		}
		_ = json.NewDecoder(r.Body).Decode(&f)
		return f.SX, f.SW, f.VW
	}

	sx, sw, vw := frame()
	fmt.Printf("до прокрутки: sx=%.0f sw=%.0f vw=%.0f\n", sx, sw, vw)
	if sw <= vw+2 {
		t.Fatalf("страница не шире окна: sw=%.0f vw=%.0f", sw, vw)
	}

	wheel, _ := json.Marshal(map[string]any{"type": "wheel", "x": 400, "y": 300, "dx": 600, "dy": 0})
	r2, _ := http.NewRequest(http.MethodPost, base+"/api/input?t="+token, bytes.NewReader(wheel))
	r2.Header.Set("Content-Type", "application/json")
	resp2, err := http.DefaultClient.Do(r2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	time.Sleep(500 * time.Millisecond)

	sx2, _, _ := frame()
	fmt.Printf("после колеса вбок: sx=%.0f\n", sx2)
	if sx2 <= sx {
		t.Fatalf("страница не сдвинулась вбок: было %.0f, стало %.0f", sx, sx2)
	}
}
