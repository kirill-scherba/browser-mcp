// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// screenToken reads the token the screen was started with.
func screenToken(t *testing.T, b *Browser) (base, token string) {
	t.Helper()
	if b.screen == nil {
		t.Fatal("the screen is not running")
	}
	_, token, ok := b.screen.current()
	if !ok {
		t.Fatalf("the screen has no handover (url %s)", b.ScreenURL())
	}
	u, err := url.Parse(b.ScreenURL())
	if err != nil {
		t.Fatalf("screen url: %v", err)
	}
	return u.Scheme + "://" + u.Host, token
}

// TestHandoverStopsTheAgent is the contract of the feature: while a person
// drives a tab, the agent has no access to it at all.
func TestHandoverStopsTheAgent(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)

	if res := s.Exec(`t.goto("`+srv.URL+`")`, 40*time.Second); !res.OK {
		t.Fatalf("goto: %s", res.Error)
	}

	h, err := s.b.HandoverTake("current")
	if err != nil {
		t.Fatalf("handover take: %v", err)
	}
	if h.LiveURL == "" {
		t.Fatal("handover must hand out the screen address")
	}
	if !strings.Contains(h.Snapshot, `button "Press me"`) {
		t.Fatalf("handover must bring the page the agent left, got:\n%s", h.Snapshot)
	}

	res := s.Exec(`t.snapshot()`, 20*time.Second)
	if res.OK {
		t.Fatal("exec must be refused while a person drives the tab")
	}
	if !strings.Contains(res.Error, "a person is driving tab") {
		t.Fatalf("refusal must say why: %q", res.Error)
	}
	if !strings.Contains(res.Error, "browser_handover") {
		t.Fatalf("refusal must say how to continue: %q", res.Error)
	}

	st, err := statusTool(s.b, s).Handler(context.Background(), mcp.CallToolRequest{})
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	var status Status
	decodeResult(t, st, &status)
	if status.Handover == nil {
		t.Fatal("status must report the handover")
	}

	snap, err := s.b.HandoverRelease()
	if err != nil {
		t.Fatalf("handover release: %v", err)
	}
	if !strings.Contains(snap, `button "Press me"`) {
		t.Fatalf("release must return the page: %s", snap)
	}
	if res := s.Exec(`1 + 1`, 20*time.Second); !res.OK {
		t.Fatalf("after release the agent must work again: %s", res.Error)
	}
}

// TestScreenInputReachesThePage drives the handover the way a person does: the
// screen posts text and a keystroke, and the site's field receives them.
func TestScreenInputReachesThePage(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)

	if res := s.Exec(`
		t.goto("`+srv.URL+`");
		t.click({label: "Name"});
		true
	`, 40*time.Second); !res.OK {
		t.Fatalf("setup: %s", res.Error)
	}

	if _, err := s.b.HandoverTake("current"); err != nil {
		t.Fatalf("handover: %v", err)
	}
	base, token := screenToken(t, s.b)

	post := func(payload map[string]any) int {
		body, _ := json.Marshal(payload)
		resp, err := http.Post(base+"/api/input?t="+token, "application/json", strings.NewReader(string(body)))
		if err != nil {
			t.Fatalf("post input: %v", err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	if code := post(map[string]any{"type": "text", "text": "Baron"}); code != http.StatusNoContent {
		t.Fatalf("text input status = %d, want 204", code)
	}
	if code := post(map[string]any{"type": "mouse", "kind": "move", "x": 5, "y": 5}); code != http.StatusNoContent {
		t.Fatalf("mouse input status = %d, want 204", code)
	}
	if code := post(map[string]any{"type": "key", "kind": "down", "key": "!", "code": "Digit1", "vk": 49, "text": "!", "modifiers": 8}); code != http.StatusNoContent {
		t.Fatalf("key input status = %d, want 204", code)
	}

	if _, err := s.b.HandoverRelease(); err != nil {
		t.Fatalf("release: %v", err)
	}
	res := s.Exec(`t.value({label: "Name"})`, 20*time.Second)
	if !res.OK {
		t.Fatalf("read value: %s", res.Error)
	}
	if got, _ := res.Value.(string); got != "Baron!" {
		t.Fatalf("field holds %q, want Baron!", got)
	}
}

// TestScreenFrameAndAuthorization checks the screen's own endpoints: a frame
// arrives, and the token is the only way in.
func TestScreenFrameAndAuthorization(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)
	if res := s.Exec(`t.goto("`+srv.URL+`")`, 40*time.Second); !res.OK {
		t.Fatalf("goto: %s", res.Error)
	}
	if _, err := s.b.HandoverTake("current"); err != nil {
		t.Fatalf("handover: %v", err)
	}
	base, token := screenToken(t, s.b)

	if code := getStatus(t, base+"/ui?t="+token); code != http.StatusOK {
		t.Fatalf("screen page = %d, want 200", code)
	}
	if code := getStatus(t, base+"/api/state?t="+token); code != http.StatusOK {
		t.Fatalf("state = %d, want 200", code)
	}
	if code := getStatus(t, base+"/api/frame?t=wrong"); code != http.StatusConflict {
		t.Fatalf("frame with a bad token = %d, want 409", code)
	}

	resp, err := http.Get(base + "/api/frame?t=" + token)
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("frame = %d, want 200", resp.StatusCode)
	}
	var frame struct {
		JPEG string `json:"jpeg"`
		VW   int    `json:"vw"`
		VH   int    `json:"vh"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&frame); err != nil {
		t.Fatalf("frame json: %v", err)
	}
	if frame.VW <= 0 || frame.VH <= 0 {
		t.Fatalf("viewport = %dx%d", frame.VW, frame.VH)
	}
	data, err := base64.StdEncoding.DecodeString(frame.JPEG)
	if err != nil {
		t.Fatalf("jpeg: %v", err)
	}
	if len(data) < 3 || data[0] != 0xff || data[1] != 0xd8 {
		t.Fatalf("frame is not a JPEG: % x", data[:min(4, len(data))])
	}
}

// TestModulePageUsesTheInstallationPrefix checks that the screen resolves its
// addresses against the path the installation proxies, which is what makes it
// work behind the relay on a phone.
func TestModulePageUsesTheInstallationPrefix(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)
	if res := s.Exec(`t.goto("`+srv.URL+`")`, 40*time.Second); !res.OK {
		t.Fatalf("goto: %s", res.Error)
	}
	if _, err := s.b.HandoverTake("current"); err != nil {
		t.Fatalf("handover: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/ui", nil)
	req.Header.Set("X-AnyText-Prefix", "/s/abc/api/module/browser")
	rec := httptest.NewRecorder()
	s.b.screen.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("page = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `<base href="/s/abc/api/module/browser/">`) {
		t.Fatalf("the page does not use the installation prefix:\n%s", body[:min(400, len(body))])
	}
	if strings.Contains(body, "{{PREFIX}}") || strings.Contains(body, "{{TOKEN}}") {
		t.Fatal("placeholders were not substituted")
	}
}

// TestModuleMountsMCP is the point of module mode: one process serves the screen
// and the tools, and the installation registers /mcp as a remote server.
func TestModuleMountsMCP(t *testing.T) {
	s := newTestSession(t)
	ms := NewModuleServer(s.b, "127.0.0.1:0")

	ms.MountMCP(server.NewStreamableHTTPServer(newMCPServer(s.b, s, "test")))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	ms.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("initialize = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "browser-mcp") {
		t.Fatalf("initialize answer: %s", rec.Body.String())
	}
}

func getStatus(t *testing.T, u string) int {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// decodeResult reads the JSON a tool answered with.
func decodeResult(t *testing.T, res *mcp.CallToolResult, out any) {
	t.Helper()
	for _, c := range res.Content {
		if text, ok := c.(mcp.TextContent); ok {
			if err := json.Unmarshal([]byte(text.Text), out); err != nil {
				t.Fatalf("decode result %q: %v", text.Text, err)
			}
			return
		}
	}
	t.Fatalf("no text content in %+v", res.Content)
}
