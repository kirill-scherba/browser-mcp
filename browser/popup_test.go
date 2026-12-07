package browser

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestPopupWindowIsPickedUp is the Google sign-in case: the page opens a window of
// its own, and the person driving the tab has to see it and be able to act in it.
func TestPopupWindowIsPickedUp(t *testing.T) {
	s := newTestSession(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/popup" {
			_, _ = w.Write([]byte(`<!doctype html><title>Sign in</title><h1>Popup window</h1>
				<button onclick="window.close()">Close</button>`))
			return
		}
		_, _ = w.Write([]byte(`<!doctype html><title>Main</title>
			<button id=open onclick="window.open('/popup','_blank','width=420,height=560')">Sign in with Google</button>`))
	}))
	t.Cleanup(srv.Close)

	if res := s.Exec(`t.goto("`+srv.URL+`"); t.waitFor({css:"#open"}, 10000); true`, 40*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}
	if _, err := s.b.HandoverTake("current"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = s.b.HandoverRelease() }()

	// A person clicks the button; the page opens a window.
	if res := s.Exec(`t.click("css=#open"); true`, 30*time.Second); res.OK {
		// the agent is blocked during a handover — this call must be refused
		t.Fatal("exec must be refused while a handover is on")
	}
	tab := s.b.Current()
	if err := tab.Click(Selector{CSS: "#open"}, ClickOptions{}); err != nil {
		t.Fatalf("click: %v", err)
	}
	time.Sleep(time.Second)

	if err := s.b.SyncTargets(); err != nil {
		t.Fatalf("sync: %v", err)
	}
	tabs := s.b.Tabs()
	var urls []string
	for _, tb := range tabs {
		urls = append(urls, tb.CachedURL())
	}
	fmt.Printf("вкладки после окна: %d %v, текущая %s\n", len(tabs), urls, s.b.Current().CachedURL())
	if len(tabs) != 2 {
		t.Fatalf("tabs = %v, want 2 (the page and the window)", urls)
	}
	if cur := s.b.Current(); cur == nil || cur.CachedURL() != srv.URL+"/popup" {
		t.Fatalf("the window is not the current tab: %v", urls)
	}
}
