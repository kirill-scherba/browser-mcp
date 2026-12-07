package browser

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestStreamSendsOnlyChanges is the answer to "why send the same picture again":
// a still page must cost nothing, and a scroll must be answered at once.
func TestStreamSendsOnlyChanges(t *testing.T) {
	a := newTestSession(t)
	// A page that never animates: it is the honest measure of what a still screen
	// costs. A real site repaints small parts of itself (a caret, a carousel) and
	// those frames are honest too.
	js := `t.goto("about:blank");
		t.eval("var d=document.createElement('div'); d.style.height='4000px'; d.textContent='text '.repeat(3000); document.body.appendChild(d);");
		true`
	if res := a.Exec(js, 90*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}
	ms, err := a.b.UseScreen("127.0.0.1:7818")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ms.Close() })
	if _, err := a.b.HandoverTake("current"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = a.b.HandoverRelease() }()

	base := "http://" + ms.addr
	_, token, _ := ms.current()

	resp, err := http.Get(base + "/api/stream?t=" + token)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	type frame struct {
		At   time.Time
		Size int
	}
	frames := make(chan frame, 256)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 1<<22), 1<<22)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var f struct {
				JPEG string  `json:"jpeg"`
				SY   float64 `json:"sy"`
				SH   float64 `json:"sh"`
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &f); err != nil {
				continue
			}
			b, _ := base64.StdEncoding.DecodeString(f.JPEG)
			frames <- frame{At: time.Now(), Size: len(b)}
		}
		close(frames)
	}()

	count := func(d time.Duration) int {
		deadline := time.After(d)
		n := 0
		for {
			select {
			case _, ok := <-frames:
				if !ok {
					return n
				}
				n++
			case <-deadline:
				return n
			}
		}
	}

	// A page that stands still: the window needs one picture, not ten a second.
	still := count(2 * time.Second)
	if still > 2 {
		t.Errorf("still page sent %d frames in 2s, want no more than 1-2", still)
	}

	// A scroll is drawn by the compositor and arrives without waiting for a capture.
	for i := 0; i < 3; i++ {
		body := strings.NewReader(`{"type":"wheel","x":480,"y":400,"dx":0,"dy":600}`)
		req, _ := http.NewRequest(http.MethodPost, base+"/api/input?t="+token, body)
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		time.Sleep(120 * time.Millisecond)
	}
	got := count(1500 * time.Millisecond)
	if got < 3 {
		t.Errorf("scroll sent %d frames in 1.5s, want the picture to follow the page", got)
	}
	t.Logf("still page: %d frames in 2s; scrolling: %d frames in 1.5s; from chrome: %d", still, got, a.b.Current().castSeen.Load())

	opts := DefaultOptions()
	opts.Headless, opts.ProfileDir, opts.DownloadDir = true, filepath.Join(t.TempDir(), "p"), filepath.Join(t.TempDir(), "d")
}
