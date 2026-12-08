// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// jpegSize reads the picture size out of a JPEG header.
func jpegSize(b []byte) (int, int) {
	for i := 2; i+9 < len(b); {
		if b[i] != 0xFF {
			break
		}
		m := b[i+1]
		if m >= 0xC0 && m <= 0xC3 {
			h := int(binary.BigEndian.Uint16(b[i+5 : i+7]))
			w := int(binary.BigEndian.Uint16(b[i+7 : i+9]))
			return w, h
		}
		i += 2 + int(binary.BigEndian.Uint16(b[i+2:i+4]))
	}
	return 0, 0
}

// TestFrameFollowsTheWindow is the answer to "why not make the picture the size of the window it is
// shown in": the width of a frame is the window's width in its own pixels, within bounds.
func TestFrameFollowsTheWindow(t *testing.T) {
	if os.Getenv("BROWSER_MCP_TEST") == "" {
		t.Skip("set BROWSER_MCP_TEST=1 to run browser tests")
	}
	pages := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<!doctype html><title>Frame</title><body style='font:28px sans-serif'>frame size")
	}))
	defer pages.Close()

	a := newTestSession(t)
	if res := a.Exec(`t.goto("`+pages.URL+`/"); t.sleep(300); true`, 60*time.Second); !res.OK {
		t.Fatalf("page: %s", res.Error)
	}
	ms, err := a.b.UseScreen("127.0.0.1:7831")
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

	measure := func(w, h int, dpr float64) (int, int) {
		body, _ := json.Marshal(map[string]any{"w": w, "h": h, "dpr": dpr})
		req, _ := http.NewRequest(http.MethodPost, base+"/api/viewport?t="+token, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		// No sleep: a resize has to be in the picture at once, not after the stream loop notices
		// (08.12.2026).
		fresp, err := http.Get(base + "/api/frame?q=50&t=" + token + "&have=0")
		if err != nil {
			t.Fatal(err)
		}
		defer fresp.Body.Close()
		var f struct {
			JPEG string `json:"jpeg"`
		}
		if err := json.NewDecoder(fresp.Body).Decode(&f); err != nil || f.JPEG == "" {
			t.Fatalf("no picture: %v", err)
		}
		raw, _ := base64.StdEncoding.DecodeString(f.JPEG)
		return jpegSize(raw)
	}

	for _, c := range []struct {
		w, h int
		dpr  float64
		want int
	}{
		{1600, 900, 1, 1600},
		{800, 700, 1, 800},
		{900, 700, 2, 1600}, // 1800 asked, capped at the maximum
		{400, 500, 1, frameMinWidth},
	} {
		got, _ := measure(c.w, c.h, c.dpr)
		fmt.Printf("окно %dx%d dpr %.1f -> картинка %d (ждали %d)\n", c.w, c.h, c.dpr, got, c.want)
		if got != c.want {
			t.Fatalf("окно %dx%d dpr %.1f: картинка %d, ждали %d", c.w, c.h, c.dpr, got, c.want)
		}
	}
}
