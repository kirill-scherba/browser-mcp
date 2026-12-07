// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"os"
	"testing"
	"time"
)

// TestStaleHandoverIsReleased is the answer to a person who walked away: a
// handover nobody touched must not keep the agent blind for hours.
func TestStaleHandoverIsReleased(t *testing.T) {
	if os.Getenv("BROWSER_MCP_TEST") == "" {
		t.Skip("set BROWSER_MCP_TEST=1 to run browser tests")
	}
	s := newTestSession(t)
	srv := newTestServer(t)
	if res := s.Exec(`t.goto("`+srv.URL+`")`, 40*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}
	s.b.opts.HandoverTimeout = 200 * time.Millisecond
	s.b.opts.IdleTimeout = time.Hour // the browser itself must not stop here

	if _, err := s.b.HandoverTake("current"); err != nil {
		t.Fatalf("handover: %v", err)
	}
	if s.b.HandoverInfo() == nil {
		t.Fatal("handover must be on")
	}

	ctx, cancel := contextWithCancel()
	defer cancel()
	go s.b.watchIdle(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if s.b.HandoverInfo() == nil {
			// The agent works again, and the page is where the person left it.
			if res := s.Exec(`1 + 1`, 20*time.Second); !res.OK {
				t.Fatalf("after an automatic release the agent must work: %s", res.Error)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("a handover nobody touched was not released")
}

// TestHandoverSurvivesActivity checks the other side: a person who is actually
// working is not cut off.
func TestHandoverSurvivesActivity(t *testing.T) {
	if os.Getenv("BROWSER_MCP_TEST") == "" {
		t.Skip("set BROWSER_MCP_TEST=1 to run browser tests")
	}
	s := newTestSession(t)
	srv := newTestServer(t)
	if res := s.Exec(`t.goto("`+srv.URL+`")`, 40*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}
	s.b.opts.HandoverTimeout = 400 * time.Millisecond
	s.b.opts.IdleTimeout = time.Hour

	if _, err := s.b.HandoverTake("current"); err != nil {
		t.Fatalf("handover: %v", err)
	}
	ctx, cancel := contextWithCancel()
	defer cancel()
	go s.b.watchIdle(ctx)

	// Someone touches the screen every 150 ms for a second: no release.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		s.b.screen.markScreen()
		time.Sleep(150 * time.Millisecond)
	}
	if s.b.HandoverInfo() == nil {
		t.Fatal("an active handover must survive")
	}
}
