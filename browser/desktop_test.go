package browser

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// TestDesktopScreenDoesNotScroll checks the screen at a desktop window size: the
// page with the tabs and the footer must stay put, and the site must scroll.
func TestDesktopScreenDoesNotScroll(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><title>Long</title><body style="height:4000px"><h1>top</h1></body>`))
	}))
	t.Cleanup(srv.Close)

	a := newTestSession(t)
	if res := a.Exec(`t.goto("`+srv.URL+`"); true`, 40*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}
	ms, err := a.b.UseScreen("127.0.0.1:7815")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ms.Close() })
	if _, err := a.b.HandoverTake("current"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = a.b.HandoverRelease() }()

	opts := DefaultOptions()
	opts.Headless, opts.ProfileDir, opts.DownloadDir = true, filepath.Join(t.TempDir(), "p2"), filepath.Join(t.TempDir(), "d2")
	opts.WindowSize, opts.DefaultTimeout = "1400,900", 30*time.Second
	b2 := New(opts)
	t.Cleanup(b2.Stop)
	s2 := NewSession(b2)

	if res := s2.Exec(`t.goto("http://127.0.0.1:7815/ui"); t.waitFor({css:"canvas"}, 10000); t.sleep(2500); true`, 60*time.Second); !res.OK {
		t.Fatalf("screen: %s", res.Error)
	}
	_ = b2.Current()

	res := s2.Exec(`t.click({role: "button", name: "▼"}); t.sleep(800); ({page: t.eval("window.scrollY"), doc: t.eval("document.documentElement.scrollHeight"), win: t.eval("window.innerHeight")})`, 30*time.Second)
	if !res.OK {
		t.Fatalf("press down: %s", res.Error)
	}
	fmt.Printf("экран после ▼: %v\n", res.Value)

	var site float64
	_ = a.b.Current().Evaluate(`window.scrollY`, &site)
	fmt.Printf("сайт: scrollY=%.0f\n", site)

	m, _ := res.Value.(map[string]any)
	if page, _ := m["page"].(float64); page != 0 {
		t.Fatalf("the screen page scrolled by %.0f", page)
	}
	if site < 100 {
		t.Fatalf("the site did not scroll: %.0f", site)
	}
}
