package browser

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// TestTitlesSurviveARestart is the answer to "the tab strip shows one title for
// every tab after a reload": the title of each page has to come back with it.
func TestTitlesSurviveARestart(t *testing.T) {
	if os.Getenv("BROWSER_MCP_TEST") == "" {
		t.Skip("set BROWSER_MCP_TEST=1 to run browser tests")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, "<!doctype html><title>Page %s</title><h1>%s</h1>", name, name)
	}))
	t.Cleanup(srv.Close)

	opts := testOptions(t)
	b := New(opts)
	s := NewSession(b)
	if res := s.Exec(`
		t.goto("`+srv.URL+`/one");
		tab("`+srv.URL+`/two");
		tab("`+srv.URL+`/three");
		t.sleep(800);
		t = tab("t1");
		true
	`, 60*time.Second); !res.OK {
		t.Fatalf("setup: %s", res.Error)
	}
	fmt.Printf("до перезапуска:   %s\n", titleLine(s))
	b.Stop()

	b2 := New(opts)
	defer b2.Stop()
	s2 := NewSession(b2)
	time.Sleep(800 * time.Millisecond)
	got := titleLine(s2)
	fmt.Printf("после перезапуска: %s\n", got)
	for _, want := range []string{"Page one", "Page two", "Page three"} {
		if !strings.Contains(got, want) {
			t.Fatalf("после перезапуска нет %q: %s", want, got)
		}
	}
}

func titleLine(s *Session) string {
	res := s.Exec(`tabs()`, 20*time.Second)
	if !res.OK {
		return "tabs(): " + res.Error
	}
	list, _ := res.Value.([]any)
	var parts []string
	for _, item := range list {
		m, _ := item.(map[string]any)
		parts = append(parts, fmt.Sprintf("[%v]", m["title"]))
	}
	return strings.Join(parts, " ")
}
