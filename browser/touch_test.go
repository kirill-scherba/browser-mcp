// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
)

// phoneScreen starts a second browser that behaves like a phone — a narrow
// window and touch events — and opens the screen of a handed-over tab in it.
// It returns the screen's tab.
func phoneScreen(t *testing.T, a *Session) *Tab {
	t.Helper()
	ms, err := a.b.UseScreen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("screen: %v", err)
	}
	t.Cleanup(func() { _ = ms.Close() })
	if _, err := a.b.HandoverTake("current"); err != nil {
		t.Fatalf("handover: %v", err)
	}
	t.Cleanup(func() { _, _ = a.b.HandoverRelease() })

	opts := DefaultOptions()
	opts.Headless = true
	opts.ProfileDir = filepath.Join(t.TempDir(), "p2")
	opts.DownloadDir = filepath.Join(t.TempDir(), "d2")
	opts.WindowSize = "420,860"
	opts.DefaultTimeout = 30 * time.Second
	b2 := New(opts)
	t.Cleanup(b2.Stop)
	s2 := NewSession(b2)

	screenURL := a.b.ScreenURL()
	if res := s2.Exec(`t.goto("`+screenURL+`"); t.waitFor({css:"canvas"}, 10000); t.sleep(2200); true`,
		60*time.Second); !res.OK {
		t.Fatalf("screen page: %s", res.Error)
	}
	tab := b2.Current()
	if err := tab.run(func(ctx context.Context) error {
		return emulation.SetTouchEmulationEnabled(true).WithMaxTouchPoints(1).Do(ctx)
	}, 10*time.Second); err != nil {
		t.Fatalf("touch emulation: %v", err)
	}
	return tab
}

// canvasRect is where the frame is drawn on the screen.
func canvasRect(t *testing.T, tab *Tab) (x, y, w, h float64) {
	t.Helper()
	var r []float64
	if err := tab.Evaluate(`(function(){var b=document.getElementById("c").getBoundingClientRect();
		return [b.left,b.top,b.width,b.height];})()`, &r); err != nil || len(r) != 4 {
		t.Fatalf("canvas rect: %v", err)
	}
	return r[0], r[1], r[2], r[3]
}

func touch(tab *Tab, kind input.TouchType, points []*input.TouchPoint) error {
	return tab.run(func(ctx context.Context) error {
		return input.DispatchTouchEvent(kind, points).Do(ctx)
	}, 10*time.Second)
}

// TestTouchTapReachesThePage is the regression test for "nothing happens when I
// tap": a touch pointer that made setPointerCapture throw lost the whole
// gesture, and the click never reached the page.
func TestTouchTapReachesThePage(t *testing.T) {
	a := newTestSession(t)
	srv := newTestServer(t)
	if res := a.Exec(`t.goto("`+srv.URL+`");
		t.eval("document.addEventListener('click', function(e){document.title='click:'+Math.round(e.clientX)+','+Math.round(e.clientY)}, true); true")`,
		40*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}
	screen := phoneScreen(t, a)

	x, y, w, h := canvasRect(t, screen)
	cx, cy := x+w/2, y+h/2
	pt := []*input.TouchPoint{{X: cx, Y: cy, RadiusX: 1, RadiusY: 1, Force: 1, ID: 1}}
	if err := touch(screen, input.TouchStart, pt); err != nil {
		t.Fatalf("touch start: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if err := touch(screen, input.TouchEnd, nil); err != nil {
		t.Fatalf("touch end: %v", err)
	}
	time.Sleep(700 * time.Millisecond)

	var title string
	_ = a.b.Current().Evaluate(`document.title`, &title)
	if !strings.HasPrefix(title, "click:") {
		var note string
		_ = screen.Evaluate(`document.getElementById("note").textContent`, &note)
		t.Fatalf("the tap did not reach the page; screen says: %q", note)
	}
	fmt.Printf("tap landed as %q\n", title)
}

// TestTouchDragScrollsThePage checks the other half of the gesture: a finger
// that moves scrolls, and does not leave a click behind.
func TestTouchDragScrollsThePage(t *testing.T) {
	a := newTestSession(t)
	srv := newTestServer(t)
	// A page tall enough to scroll.
	if res := a.Exec(`t.goto("`+srv.URL+`");
		t.eval("document.body.style.height='3000px';"+
			"document.addEventListener('click', function(){document.title='clicked'}, true); true")`,
		40*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}
	screen := phoneScreen(t, a)

	x, y, w, h := canvasRect(t, screen)
	cx := x + w/2
	start := y + h*0.7
	pt := []*input.TouchPoint{{X: cx, Y: start, RadiusX: 1, RadiusY: 1, Force: 1, ID: 1}}
	if err := touch(screen, input.TouchStart, pt); err != nil {
		t.Fatalf("touch start: %v", err)
	}
	for i := 1; i <= 6; i++ {
		pt[0].Y = start - float64(i)*25
		if err := touch(screen, input.TouchMove, pt); err != nil {
			t.Fatalf("touch move: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := touch(screen, input.TouchEnd, nil); err != nil {
		t.Fatalf("touch end: %v", err)
	}
	time.Sleep(800 * time.Millisecond)

	var scrollY float64
	if err := a.b.Current().Evaluate(`window.scrollY`, &scrollY); err != nil {
		t.Fatalf("scrollY: %v", err)
	}
	if scrollY < 20 {
		t.Fatalf("the page did not scroll: scrollY=%.0f", scrollY)
	}
	var title string
	_ = a.b.Current().Evaluate(`document.title`, &title)
	if title == "clicked" {
		t.Fatal("a drag must not leave a click behind")
	}
	fmt.Printf("drag scrolled to %.0f\n", scrollY)
}
