// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

// liveToken extracts the token from the URL a handover hands out.
func liveToken(t *testing.T, liveURL string) (base, token string) {
	t.Helper()
	u, err := url.Parse(liveURL)
	if err != nil {
		t.Fatalf("live url: %v", err)
	}
	return u.Scheme + "://" + u.Host, u.Query().Get("t")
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
		t.Fatal("handover must hand out a live url")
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

// TestLiveInputReachesThePage drives the handover the way a person does: the
// live page posts a click and a keystroke, and the site's field receives them.
func TestLiveInputReachesThePage(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)

	// Put the caret in the field before handing over, then type through the live
	// view: this is exactly the login path, without any password in the chat.
	if res := s.Exec(`
		t.goto("`+srv.URL+`");
		t.click({label: "Name"});
		true
	`, 40*time.Second); !res.OK {
		t.Fatalf("setup: %s", res.Error)
	}

	h, err := s.b.HandoverTake("current")
	if err != nil {
		t.Fatalf("handover: %v", err)
	}
	base, token := liveToken(t, h.LiveURL)

	post := func(payload map[string]any) int {
		body, _ := json.Marshal(payload)
		resp, err := http.Post(base+"/input?t="+token, "application/json", strings.NewReader(string(body)))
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

// TestLiveViewAuthorization checks that the token is the only way in.
func TestLiveViewAuthorization(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)
	if res := s.Exec(`t.goto("`+srv.URL+`")`, 40*time.Second); !res.OK {
		t.Fatalf("goto: %s", res.Error)
	}
	h, err := s.b.HandoverTake("current")
	if err != nil {
		t.Fatalf("handover: %v", err)
	}
	base, token := liveToken(t, h.LiveURL)

	if code := getStatus(t, base+"/live?t="+token); code != http.StatusOK {
		t.Fatalf("live page with token = %d, want 200", code)
	}
	if code := getStatus(t, base+"/live?t=wrong"); code != http.StatusNotFound {
		t.Fatalf("live page with a bad token = %d, want 404", code)
	}
	if code := getStatus(t, base+"/live"); code != http.StatusNotFound {
		t.Fatalf("live page without a token = %d, want 404", code)
	}

	// The stream needs the same token and must actually produce frames.
	resp, err := http.Get(base + "/frames?t=" + token)
	if err != nil {
		t.Fatalf("frames: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("frames = %d, want 200", resp.StatusCode)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 1<<20), 4<<20)
	deadline := time.After(15 * time.Second)
	got := make(chan bool, 1)
	go func() {
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data: ") && strings.Contains(line, "jpeg") {
				got <- true
				return
			}
		}
		got <- false
	}()
	select {
	case ok := <-got:
		if !ok {
			t.Fatal("the stream ended without a frame")
		}
	case <-deadline:
		t.Fatal("no frame arrived in 15s")
	}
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
