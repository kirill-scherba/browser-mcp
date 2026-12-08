// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"html"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
)

// Handover is the state of a tab a person is driving. While it is on, the agent
// has no access to the tab: no scripts, no snapshots, no screenshots. The point
// is a login form or a two-factor prompt: the agent stops, the person types into
// the same tab, and the agent continues from the page the person left behind.
type Handover struct {
	TabID string    `json:"tab"`
	Since time.Time `json:"since"`
	URL   string    `json:"url,omitempty"`
	Title string    `json:"title,omitempty"`
	// LiveURL is the module screen on loopback. A person reaches it through the
	// installation (the Browser window), not by opening this address directly.
	LiveURL string `json:"live_url,omitempty"`
	// Snapshot is the page as the agent last saw it, so it knows what it was
	// doing when it stopped.
	Snapshot string `json:"snapshot,omitempty"`
}

// Modifier bits as the screen reports them; CDP uses the same values.
const (
	modAlt   = 1
	modCtrl  = 2
	modMeta  = 4
	modShift = 8
)

// liveInput is one event the screen forwards.
type liveInput struct {
	Type       string  `json:"type"` // mouse, wheel, key, text
	Kind       string  `json:"kind,omitempty"`
	X          float64 `json:"x,omitempty"`
	Y          float64 `json:"y,omitempty"`
	Button     string  `json:"button,omitempty"`
	ClickCount int     `json:"click_count,omitempty"`
	Modifiers  int64   `json:"modifiers,omitempty"`
	DeltaX     float64 `json:"dx,omitempty"`
	DeltaY     float64 `json:"dy,omitempty"`
	Key        string  `json:"key,omitempty"`
	Code       string  `json:"code,omitempty"`
	VK         int64   `json:"vk,omitempty"`
	Text       string  `json:"text,omitempty"`
}

// HandoverTake stops the agent and gives a person the tab. It returns the module
// screen, the state of the page and a snapshot of where the agent stopped.
func (b *Browser) HandoverTake(tabID string) (*Handover, error) {
	t, err := b.tabByID(tabID)
	if err != nil {
		return nil, err
	}
	b.handoverMu.Lock()
	defer b.handoverMu.Unlock()
	b.Touch()

	if err := b.ensureScreen(); err != nil {
		return nil, err
	}
	_ = t.wake()
	snap, serr := t.Snapshot(SnapshotOptions{MaxLines: 200})
	if serr != nil {
		snap = ""
	}

	b.handover = &Handover{
		TabID:    t.ID(),
		Since:    time.Now(),
		URL:      t.URL(),
		Title:    t.Title(),
		LiveURL:  b.screen.url(),
		Snapshot: snap,
	}
	b.screen.setTab(t)
	return b.handover, nil
}

// HandoverRelease gives the tab back to the agent and returns the page as it is
// now: the state after the person logged in.
func (b *Browser) HandoverRelease() (string, error) {
	b.handoverMu.Lock()
	defer b.handoverMu.Unlock()
	if b.handover == nil {
		return "", fmt.Errorf("no handover is in progress")
	}
	tabID := b.handover.TabID
	b.handover = nil
	if b.screen != nil {
		// The page was reflowed to the phone; the agent continues from the
		// desktop layout, and the snapshot describes what it will actually see.
		b.screen.stopScreencast()
		b.screen.ClearViewport()
		b.screen.setTab(nil)
	}

	t, err := b.tabByID(tabID)
	if err != nil {
		return "", err
	}
	snap, err := t.Snapshot(SnapshotOptions{MaxLines: 300})
	if err != nil {
		return "", err
	}
	return snap, nil
}

// HandoverInfo returns the current handover, or nil.
func (b *Browser) HandoverInfo() *Handover {
	b.handoverMu.Lock()
	defer b.handoverMu.Unlock()
	if b.handover == nil {
		return nil
	}
	cp := *b.handover
	return &cp
}

func (b *Browser) tabByID(id string) (*Tab, error) {
	if !b.Running() {
		if err := b.Start(); err != nil {
			return nil, err
		}
	}
	if id == "" || id == "current" {
		if t := b.Current(); t != nil {
			return t, nil
		}
		return nil, fmt.Errorf("no tab is open")
	}
	t := b.Tab(id)
	if t == nil {
		return nil, fmt.Errorf("no such tab: %s (tabs: %s)", id, tabIDs(b))
	}
	return t, nil
}

// ensureScreen brings the module screen up once and returns it.
func (b *Browser) ensureScreen() error {
	if b.screen != nil {
		return nil
	}
	addr := b.opts.LiveAddr
	if addr == "" {
		return fmt.Errorf("the module screen is disabled (--live-addr is empty)")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("screen: %w", err)
	}
	b.screen = NewModuleServer(b, ln.Addr().String())
	go func() { _ = b.screen.Serve(ln) }()
	return nil
}

// UseScreen binds the screen to a known address and serves it. The module mode
// of the binary calls it at start, because the installation needs the address
// to be fixed: it is written in the module registry.
func (b *Browser) UseScreen(addr string) (*ModuleServer, error) {
	b.handoverMu.Lock()
	defer b.handoverMu.Unlock()
	if b.screen != nil {
		return b.screen, nil
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("screen: %w", err)
	}
	b.screen = NewModuleServer(b, ln.Addr().String())
	go func() { _ = b.screen.Serve(ln) }()
	return b.screen, nil
}

// ScreenURL is the loopback address of the module screen, or "" when it is not
// running. A person does not open it: the installation proxies it to the client.
func (b *Browser) ScreenURL() string {
	b.handoverMu.Lock()
	defer b.handoverMu.Unlock()
	if b.screen == nil {
		return ""
	}
	return b.screen.url()
}

// ModuleServer serves the screen a person uses to see and drive a tab, and the
// module's own API. It is a module process of AnyText: the installation proxies
// /api/module/<id>/ here, so the screen works in the client on a phone exactly
// like on the machine, with no port forwarding anywhere.
type ModuleServer struct {
	b    *Browser
	addr string

	mu     sync.Mutex
	token  string
	ln     net.Listener
	srv    *http.Server
	mux    *http.ServeMux
	mcpSrv http.Handler

	// The screen measures itself and asks the page to be that size, so the
	// phone shows the site reflowed as on a phone, not a desktop window shrunk
	// to a thumbnail.
	vpMu       sync.Mutex
	wantW      int
	wantH      int
	wantDPR    float64
	appliedW   int
	appliedH   int
	appliedDPR float64
	vw, vh     int
	vpAt       time.Time

	// Chrome's screencast is the picture source of the stream: it draws a frame
	// only when the page repainted, so nothing is captured or encoded while the
	// page stands still (07.12.2026). castMu guards castTab and the sink; a
	// watcher is one open stream, and the last one to leave stops the screencast.
	castMu   sync.Mutex
	castTab  *Tab
	sink     *frameSink
	watchers atomic.Int64

	// Counters: what the screen is actually asked for. Guessing about load from a
	// person's "it is slow" is how a frame rate gets fixed by lowering a number
	// that was not the problem (07.12.2026).
	requests atomic.Int64
	frames   atomic.Int64
	// polls is how often the window asked for a picture one at a time, which is
	// the slow path it takes when the stream is not flowing. A screen that polls
	// while nobody forces it is a bug, and it has to be visible in a number
	// (07.12.2026).
	polls atomic.Int64
	// clientVersion is what the page in a person's window says about itself.
	clientVersion atomic.Value
	lastReport    atomic.Value
	clientDrawn   atomic.Value
	clientMode    atomic.Value

	// screenAt is the last moment a person did anything on the screen. A
	// handover nobody touches is released by the idle monitor: leaving the agent
	// blind for hours because a person walked away is worse than asking again.
	screenAt atomic.Int64
}

// NewModuleServer builds the screen server without starting it.
func NewModuleServer(b *Browser, addr string) *ModuleServer {
	ms := &ModuleServer{b: b, addr: addr, mux: http.NewServeMux()}
	ms.routes()
	return ms
}

func (ms *ModuleServer) url() string { return "http://" + ms.addr + "/ui" }

// ClearViewport restores the desktop size after a handover.
func (ms *ModuleServer) ClearViewport() {
	ms.vpMu.Lock()
	ms.appliedW, ms.appliedH, ms.appliedDPR = 0, 0, 0
	ms.wantW, ms.wantH = 0, 0
	ms.vw, ms.vh = 0, 0
	ms.vpMu.Unlock()
	if t := ms.b.Current(); t != nil {
		_ = t.ClearViewport()
	}
}

// Serve serves HTTP on the listener until it is closed.
func (ms *ModuleServer) Serve(ln net.Listener) error {
	srv := &http.Server{Handler: ms.mux, ReadHeaderTimeout: 10 * time.Second}
	ms.mu.Lock()
	ms.srv = srv
	ms.ln = ln
	ms.mu.Unlock()
	return srv.Serve(ln)
}

// Close stops the screen. The browser it shows dies separately: this is only the
// door a person comes through.
func (ms *ModuleServer) Close() error {
	ms.mu.Lock()
	ln, srv := ms.ln, ms.srv
	ms.ln, ms.srv = nil, nil
	ms.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
	if ln != nil {
		return ln.Close()
	}
	return nil
}

// Handler exposes the routes for tests and for an installation that mounts a
// module by itself.
func (ms *ModuleServer) Handler() http.Handler { return ms.mux }

// MountMCP wires the MCP server to the module's /mcp endpoint.
func (ms *ModuleServer) MountMCP(h http.Handler) {
	ms.mu.Lock()
	ms.mcpSrv = h
	ms.mu.Unlock()
}

func (ms *ModuleServer) routes() {
	ms.mux.HandleFunc("GET /api/hello", func(w http.ResponseWriter, r *http.Request) {
		if v := r.URL.Query().Get("v"); v != "" {
			ms.clientVersion.Store(v)
		}
		if d := r.URL.Query().Get("d"); d != "" {
			ms.clientDrawn.Store(d)
		}
		if m := r.URL.Query().Get("m"); m != "" {
			ms.clientMode.Store(m)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	ms.mux.HandleFunc("GET /api/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"requests":   ms.requests.Load(),
			"frames":     ms.frames.Load(),
			"polls":      ms.polls.Load(),
			"watchers":   ms.watchers.Load(),
			"screencast": ms.castTab != nil,
			"version":    Version,
			"client":     fmt.Sprint(ms.clientVersion.Load()),
			"drawn":      fmt.Sprint(ms.clientDrawn.Load()),
			"mode":       fmt.Sprint(ms.clientMode.Load()),
			"report":     fmt.Sprint(ms.lastReport.Load()),
		})
	})
	ms.mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "version": Version})
	})
	ms.mux.HandleFunc("GET /{$}", ms.page)
	ms.mux.HandleFunc("GET /ui", ms.page)
	ms.mux.HandleFunc("GET /ui/{$}", ms.page)
	ms.mux.HandleFunc("GET /api/state", ms.state)
	ms.mux.HandleFunc("GET /api/frame", ms.frame)
	ms.mux.HandleFunc("POST /api/report", ms.handleReport)
	ms.mux.HandleFunc("GET /api/login", ms.handleLoginForm)
	ms.mux.HandleFunc("POST /api/login", ms.handleLoginSubmit)
	ms.mux.HandleFunc("POST /api/take", ms.handleTake)
	ms.mux.HandleFunc("POST /api/input", ms.handleInput)
	ms.mux.HandleFunc("POST /api/release", ms.handleRelease)
	ms.mux.HandleFunc("GET /api/tabs", ms.handleTabs)
	ms.mux.HandleFunc("POST /api/tabs", ms.handleTabs)
	ms.mux.HandleFunc("POST /api/navigate", ms.handleNavigate)
	ms.mux.HandleFunc("POST /api/viewport", ms.handleViewport)
	ms.mux.HandleFunc("GET /api/stream", ms.handleStream)
	ms.mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		ms.mu.Lock()
		h := ms.mcpSrv
		ms.mu.Unlock()
		if h == nil {
			http.Error(w, "mcp is not mounted", http.StatusServiceUnavailable)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// markScreen records that a person is present.
func (ms *ModuleServer) markScreen() { ms.screenAt.Store(time.Now().UnixNano()) }

// Idle returns how long the screen has been untouched by a person. Before the
// first request it counts from the moment the handover started.
func (ms *ModuleServer) Idle(since time.Time) time.Duration {
	last := ms.screenAt.Load()
	if last == 0 {
		return time.Since(since)
	}
	return time.Since(time.Unix(0, last))
}

func (ms *ModuleServer) setTab(t *Tab) {
	ms.mu.Lock()
	token, err := randomToken()
	if err == nil {
		ms.token = token
	}
	ms.mu.Unlock()
}

// current is the tab the person drives: whatever tab is current in the browser,
// so the tab strip works and a new tab can be opened from the screen.
func (ms *ModuleServer) current() (*Tab, string, bool) {
	ms.mu.Lock()
	token := ms.token
	ms.mu.Unlock()
	if token == "" || ms.b.HandoverInfo() == nil {
		return nil, "", false
	}
	t := ms.b.Current()
	if t == nil {
		return nil, "", false
	}
	return t, token, true
}

// authorized accepts the token in a query parameter or in a header: the screen
// sends it both ways, and a bare GET from the installation still works.
func (ms *ModuleServer) authorized(r *http.Request) bool {
	_, token, ok := ms.current()
	if !ok {
		return false
	}
	got := r.URL.Query().Get("t")
	if got == "" {
		got = r.Header.Get("X-Browser-Token")
	}
	return got == token
}

// page renders the screen. The prefix is the module's public path inside the
// installation; every relative address resolves against it.
func (ms *ModuleServer) page(w http.ResponseWriter, r *http.Request) {
	ms.b.Touch()
	ms.markScreen()
	ms.requests.Add(1)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	prefix := strings.TrimRight(r.Header.Get("X-AnyText-Prefix"), "/")
	if prefix == "" {
		// Opened directly, not through the installation: resolve relative
		// addresses against the page's own directory, so /ui and / both work.
		prefix = strings.TrimSuffix(strings.TrimSuffix(r.URL.Path, "/ui"), "/")
	}
	_, token, on := ms.current()
	tab := ""
	url := ""
	if on {
		if t, _, ok := ms.current(); ok {
			tab, url = t.ID(), t.CachedURL()
		}
	}
	body := strings.NewReplacer(
		"{{PREFIX}}", html.EscapeString(prefix),
		"{{TOKEN}}", html.EscapeString(token),
		"{{TAB}}", html.EscapeString(tab),
		"{{URL}}", html.EscapeString(url),
		"{{VERSION}}", html.EscapeString(Version),
	).Replace(modulePage)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write([]byte(body))
}

func (ms *ModuleServer) state(w http.ResponseWriter, r *http.Request) {
	ms.b.Touch()
	ms.markScreen()
	ms.requests.Add(1)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	h := ms.b.HandoverInfo()
	if h == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"handover": false})
		return
	}
	tab, _, _ := ms.current()
	ms.applyViewport(tab)
	vw, vh := ms.viewport(tab)
	_, token, _ := ms.current()
	_ = json.NewEncoder(w).Encode(map[string]any{
		"handover": true,
		"token":    token,
		"tab":      h.TabID,
		"url":      h.URL,
		"title":    h.Title,
		"since":    h.Since.Format(time.RFC3339),
		"vw":       vw,
		"vh":       vh,
		"tabs":     ms.tabList(),
		"login":    loginSummary(tab),
		"version":  Version,
	})
}

func (ms *ModuleServer) frame(w http.ResponseWriter, r *http.Request) {
	ms.b.Touch()
	ms.markScreen()
	ms.requests.Add(1)
	ms.polls.Add(1)
	if !ms.authorized(r) {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}
	tab, _, _ := ms.current()
	if tab == nil {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}
	ms.applyViewport(tab)
	quality := int64(45)
	if q := r.URL.Query().Get("q"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n >= 20 && n <= 90 {
			quality = int64(n)
		}
	}
	shot, err := tab.FrameJPEG(quality, ms.frameWidth(), ms.pixelRatio())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	vw, vh := ms.viewport(tab)
	// The same picture is not sent twice: a client that asks for a frame every
	// quarter of a second must not decode a picture that has not changed
	// (07.12.2026).
	sum := crc32.ChecksumIEEE(shot)
	have, _ := strconv.ParseUint(r.URL.Query().Get("have"), 10, 32)
	scroll := pageScroll(tab)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	out := map[string]any{
		"vw":  vw,
		"vh":  vh,
		"url": tab.CachedURL(),
		"w":   vw,
		"h":   vh,
		"sy":  scroll[1],
		"sh":  scroll[3],
		"sx":  scroll[0],
		"sw":  scroll[2],
	}
	// The client says which picture it already has. Remembering that on the
	// server was a mistake: a window that failed to draw the picture it was sent
	// then got "not changed" for the rest of the session and stayed white
	// (07.12.2026).
	out["hash"] = sum
	if uint32(have) != sum {
		out["jpeg"] = base64.StdEncoding.EncodeToString(shot)
	}
	_ = json.NewEncoder(w).Encode(out)
}

// handleLoginForm tells the window which fields a sign-in needs.
func (ms *ModuleServer) handleLoginForm(w http.ResponseWriter, r *http.Request) {
	ms.b.Touch()
	ms.markScreen()
	ms.requests.Add(1)
	if !ms.authorized(r) {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}
	tab, _, _ := ms.current()
	if tab == nil {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}
	form, err := tab.DetectLoginForm()
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"found": false})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"found": true, "form": form})
}

// handleLoginSubmit puts the credentials into the page. They are never logged,
// never stored and never sent anywhere else: they go straight into the fields
// the person is looking at (07.12.2026).
func (ms *ModuleServer) handleLoginSubmit(w http.ResponseWriter, r *http.Request) {
	ms.b.Touch()
	ms.markScreen()
	ms.requests.Add(1)
	if !ms.authorized(r) {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}
	tab, _, _ := ms.current()
	if tab == nil {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Submit   bool   `json:"submit"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<13)).Decode(&in); err != nil {
		http.Error(w, "bad credentials: "+err.Error(), http.StatusBadRequest)
		return
	}
	form, err := tab.DetectLoginForm()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err := tab.FillLogin(form, in.Email, in.Password); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if in.Submit && form.Submit != "" {
		if err := tab.Click(Selector{Ref: form.Submit}, ClickOptions{}); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (ms *ModuleServer) handleInput(w http.ResponseWriter, r *http.Request) {
	ms.b.Touch()
	ms.markScreen()
	ms.requests.Add(1)
	if !ms.authorized(r) {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}
	tab, _, _ := ms.current()
	if tab == nil {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}
	var ev liveInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&ev); err != nil {
		http.Error(w, "bad event: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := tab.applyInput(ev); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleTake gives the screen to the person in the window. It is the same handover the agent takes
// through MCP, started by a button: asking an agent for permission to look at one's own browser is
// not a workflow (07.12.2026).
func (ms *ModuleServer) handleTake(w http.ResponseWriter, r *http.Request) {
	ms.b.Touch()
	ms.markScreen()
	ms.requests.Add(1)
	if ms.b.HandoverInfo() != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if _, err := ms.b.HandoverTake("current"); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (ms *ModuleServer) handleRelease(w http.ResponseWriter, r *http.Request) {
	ms.b.Touch()
	ms.markScreen()
	ms.requests.Add(1)
	if !ms.authorized(r) {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}
	if _, err := ms.b.HandoverRelease(); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// viewport returns the page size in CSS pixels, cached briefly: it is needed for
// every frame and changes almost never.
func (ms *ModuleServer) viewport(t *Tab) (int, int) {
	ms.vpMu.Lock()
	defer ms.vpMu.Unlock()
	if t != nil && time.Since(ms.vpAt) < 2*time.Second && ms.vw > 0 {
		return ms.vw, ms.vh
	}
	if t == nil {
		return ms.vw, ms.vh
	}
	var size []float64
	if err := t.Evaluate("[window.innerWidth, window.innerHeight]", &size); err == nil && len(size) == 2 {
		ms.vw, ms.vh = int(size[0]), int(size[1])
		ms.vpAt = time.Now()
	}
	return ms.vw, ms.vh
}

// handleStream pushes frames over one long response. The person's phone may be
// far away: a request per frame costs a round trip, and at 100 ms per trip the
// screen updates seven times a second no matter how fast the server is.
func (ms *ModuleServer) handleStream(w http.ResponseWriter, r *http.Request) {
	ms.b.Touch()
	ms.markScreen()
	ms.requests.Add(1)
	if !ms.authorized(r) {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming is not supported behind this proxy", http.StatusInternalServerError)
		return
	}
	tab, _, _ := ms.current()
	if tab == nil {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("retry: 1500\n\n"))
	flusher.Flush()

	ms.applyViewport(tab)
	// The last watcher to leave stops the screencast: a browser that draws frames
	// for nobody is a core spent for nothing.
	ms.watchers.Add(1)
	defer func() {
		if ms.watchers.Add(-1) == 0 {
			ms.stopScreencast()
		}
	}()
	sink := ms.startScreencast(tab)
	castWidth := ms.frameWidth()
	if sink == nil {
		// Chrome's screencast is not available: the screen falls back to taking
		// pictures at a pace, which is the old way and still works.
		sink = newFrameSink()
		go ms.pollFrames(tab, sink)
	}

	// Windows the page opens while a person is driving it (a Google sign-in does)
	// are part of the job: keep the list of tabs equal to what the browser has.
	_ = ms.b.SyncTargets()
	lastSync := time.Now()
	lastAt := time.Time{}
	lastWrite := time.Now()

	for r.Context().Err() == nil {
		t, _, ok := ms.current()
		if !ok || t == nil {
			return
		}
		if t != tab {
			tab = t
			ms.applyViewport(tab)
			if next := ms.startScreencast(tab); next != nil {
				sink = next
			}
			castWidth = ms.frameWidth()
			lastAt = time.Now()
			continue
		}
		// The window was resized or moved to another display: the picture follows it.
		if w := ms.frameWidth(); w != castWidth {
			castWidth = w
			ms.restartScreencast(tab)
			lastAt = time.Now()
			continue
		}

		// The wait is on the picture itself, not on a clock: a frame is sent the
		// moment Chrome has drawn it, and a page that stands still sends nothing
		// at all (07.12.2026).
		shot, at := sink.next(lastAt, 500*time.Millisecond)
		if shot == nil {
			if time.Since(lastSync) > 2*time.Second {
				_ = ms.b.SyncTargets()
				lastSync = time.Now()
			}
			if time.Since(lastWrite) > 3*time.Second {
				// An open screen is a person at the screen: the idle monitor must not
				// take the browser away while somebody is looking at it.
				ms.b.Touch()
				ms.markScreen()
				if _, err := w.Write([]byte(": alive\n\n")); err != nil {
					return
				}
				flusher.Flush()
				lastWrite = time.Now()
			}
			continue
		}
		lastAt = at
		payload, ok := ms.framePayload(tab, shot)
		if !ok {
			continue
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
			return
		}
		flusher.Flush()
		ms.frames.Add(1)
		lastWrite = time.Now()
	}
}

// pageScroll is where the page is scrolled to and how big it is: scrollX, scrollY, scrollWidth,
// scrollHeight. Both directions are needed - a wide page is scrolled sideways, and the window draws
// both bars (08.12.2026).
func pageScroll(t *Tab) []float64 {
	var v []float64
	err := t.Evaluate("[window.scrollX || 0, window.scrollY || 0, document.documentElement.scrollWidth || 0, document.documentElement.scrollHeight || 0]", &v)
	if err != nil || len(v) != 4 {
		return []float64{0, 0, 0, 0}
	}
	return v
}

// framePayload is one frame as the window receives it: the picture, the size it
// was measured at, the address and where the page is scrolled to.
func (ms *ModuleServer) framePayload(tab *Tab, shot []byte) ([]byte, bool) {
	vw, vh := ms.viewport(tab)
	// The position of the page goes with the picture: the window draws the site's
	// scrollbar, and a stream without it looked like a screenshot with no
	// scrolling at all.
	scroll := pageScroll(tab)
	payload, err := json.Marshal(map[string]any{
		"jpeg": base64.StdEncoding.EncodeToString(shot),
		"vw":   vw,
		"vh":   vh,
		"url":  tab.CachedURL(),
		"sy":   scroll[1],
		"sh":   scroll[3],
		"sx":   scroll[0],
		"sw":   scroll[2],
	})
	if err != nil {
		return nil, false
	}
	return payload, true
}

// pollFrames is the old picture loop: it captures at a pace and feeds the sink.
// It is used only when Chrome refuses to screencast.
func (ms *ModuleServer) pollFrames(tab *Tab, sink *frameSink) {
	const active, idle = 100 * time.Millisecond, 300 * time.Millisecond
	interval := active
	quiet := 0
	for ms.watchers.Load() > 0 {
		time.Sleep(interval)
		shot, err := tab.FrameJPEG(45, ms.frameWidth(), ms.pixelRatio())
		if err != nil {
			continue
		}
		before := quiet
		if len(shot) > 0 {
			sink.put(shot)
			quiet = 0
		} else {
			quiet++
		}
		if quiet > 5 && before > 5 {
			interval = idle
		}
	}
}

// startScreencast makes the tab draw frames into the screen's sink.
func (ms *ModuleServer) startScreencast(tab *Tab) *frameSink {
	ms.castMu.Lock()
	defer ms.castMu.Unlock()
	if ms.sink == nil {
		ms.sink = newFrameSink()
	}
	if ms.castTab == tab && ms.castTab != nil {
		return ms.sink
	}
	if ms.castTab != nil {
		ms.castTab.stopScreencast()
	}
	if err := tab.startScreencast(ms.sink, ms.frameWidth()); err != nil {
		log.Printf("screen: screencast is not available (%v), falling back to captures", err)
		ms.castTab = nil
		return nil
	}
	ms.castTab = tab
	return ms.sink
}

// pushFrame captures one picture now and hands it to the stream: a resize must not wait for the
// next repaint of the page.
func (ms *ModuleServer) pushFrame(tab *Tab) {
	ms.castMu.Lock()
	sink := ms.sink
	ms.castMu.Unlock()
	if sink == nil || tab == nil {
		return
	}
	shot, err := tab.FrameJPEG(62, ms.frameWidth(), ms.pixelRatio())
	if err == nil && len(shot) > 0 {
		sink.put(shot)
	}
}

// restartScreencast draws the frames at a new width.
func (ms *ModuleServer) restartScreencast(tab *Tab) {
	ms.castMu.Lock()
	defer ms.castMu.Unlock()
	if ms.castTab != nil {
		ms.castTab.stopScreencast()
		ms.castTab = nil
	}
	if err := tab.startScreencast(ms.sink, ms.frameWidth()); err != nil {
		log.Printf("screen: screencast is not available (%v), falling back to captures", err)
		return
	}
	ms.castTab = tab
}

// stopScreencast stops the frames of the watched tab.
func (ms *ModuleServer) stopScreencast() {
	ms.castMu.Lock()
	defer ms.castMu.Unlock()
	if ms.castTab != nil {
		ms.castTab.stopScreencast()
		ms.castTab = nil
	}
}

// handleReport takes what the page in a person's window says about itself. A white screen far
// away through a relay cannot be looked at, so the page has to be able to complain (07.12.2026).
func (ms *ModuleServer) handleReport(w http.ResponseWriter, r *http.Request) {
	ms.b.Touch()
	var in struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	text := fmt.Sprintf("%s %s", time.Now().Format("15:04:05"), strings.TrimSpace(in.Text))
	if len(text) > 400 {
		text = text[:400]
	}
	log.Printf("screen report: %s", text)
	ms.lastReport.Store(text)
	w.WriteHeader(http.StatusNoContent)
}

// loginSummary describes the sign-in fields of the page the person is looking at, and does nothing
// at all when the page has no password field: walking the accessibility tree of every page every
// ten seconds was a hidden cost of the screen (07.12.2026).
func loginSummary(t *Tab) map[string]any {
	if t == nil {
		return nil
	}
	var has bool
	if err := t.Evaluate("!!document.querySelector('input[type=password]')", &has); err != nil || !has {
		return nil
	}
	form, err := t.DetectLoginForm()
	if err != nil {
		return nil
	}
	return map[string]any{"email": form.Email, "password": form.Password, "submit": form.Submit, "site": form.Site}
}

// handleViewport remembers the size the screen was measured at.
func (ms *ModuleServer) handleViewport(w http.ResponseWriter, r *http.Request) {
	ms.b.Touch()
	ms.markScreen()
	ms.requests.Add(1)
	if !ms.authorized(r) {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}
	var in struct {
		W   int     `json:"w"`
		H   int     `json:"h"`
		DPR float64 `json:"dpr"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if in.W < 320 || in.H < 320 || in.W > 4000 || in.H > 4000 {
		http.Error(w, "size out of range", http.StatusBadRequest)
		return
	}
	ms.vpMu.Lock()
	ms.wantW, ms.wantH = in.W, in.H
	if in.DPR >= 1 && in.DPR <= 3 {
		ms.wantDPR = in.DPR
	}
	ms.vpMu.Unlock()
	// A resized window waits for nothing: the page takes the new size here, and a fresh picture is
	// pushed into the stream at once. Waiting for the stream loop to notice left the picture
	// stretched and stale for seconds (08.12.2026).
	if tab, _, ok := ms.current(); ok && tab != nil {
		ms.applyViewport(tab)
		ms.pushFrame(tab)
	}
	w.WriteHeader(http.StatusNoContent)
}

// applyViewport makes the page as wide as the screen when the two disagree.
func (ms *ModuleServer) applyViewport(t *Tab) {
	if t == nil {
		return
	}
	ms.vpMu.Lock()
	w, h, dpr := ms.wantW, ms.wantH, ms.wantDPR
	if dpr < 1 {
		dpr = 1
	}
	done := w == ms.appliedW && h == ms.appliedH && dpr == ms.appliedDPR
	ms.vpMu.Unlock()
	if w <= 0 || h <= 0 || done {
		return
	}
	if err := t.SetViewport(w, h, dpr); err != nil {
		return
	}
	ms.vpMu.Lock()
	ms.appliedW, ms.appliedH, ms.appliedDPR = w, h, dpr
	ms.vw, ms.vh = w, h
	ms.vpAt = time.Now()
	ms.vpMu.Unlock()
}

// tabList is the strip at the top of the screen.
func (ms *ModuleServer) tabList() []map[string]any {
	cur := ms.b.Current()
	out := []map[string]any{}
	for _, t := range ms.b.Tabs() {
		item := map[string]any{"id": t.ID(), "url": t.CachedURL(), "title": t.CachedTitle()}
		if cur != nil && cur.ID() == t.ID() {
			item["current"] = true
		}
		out = append(out, item)
	}
	return out
}

// handleTabs opens, selects and closes tabs from the screen.
func (ms *ModuleServer) handleTabs(w http.ResponseWriter, r *http.Request) {
	ms.b.Touch()
	ms.markScreen()
	ms.requests.Add(1)
	if !ms.authorized(r) {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"tabs": ms.tabList()})
		return
	}
	var in struct {
		Action string `json:"action"`
		ID     string `json:"id"`
		URL    string `json:"url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var err error
	switch in.Action {
	case "open":
		_, err = ms.b.NewTab(in.URL)
	case "select":
		err = ms.b.SelectTab(in.ID)
	case "close":
		err = ms.b.CloseTab(in.ID)
	default:
		err = fmt.Errorf("unknown action %q", in.Action)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// A new tab starts with the desktop viewport and may be throttled: the next
	// frame fixes both.
	ms.vpMu.Lock()
	ms.appliedW, ms.appliedH, ms.appliedDPR = 0, 0, 0
	ms.vpMu.Unlock()
	if t := ms.b.Current(); t != nil {
		_ = t.wake()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"tabs": ms.tabList()})
}

// handleNavigate goes to an address typed in the screen's address bar.
func (ms *ModuleServer) handleNavigate(w http.ResponseWriter, r *http.Request) {
	ms.b.Touch()
	ms.markScreen()
	ms.requests.Add(1)
	if !ms.authorized(r) {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}
	var in struct {
		URL    string `json:"url"`
		Action string `json:"action"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	tab, _, _ := ms.current()
	if tab == nil {
		http.Error(w, "no handover", http.StatusConflict)
		return
	}
	// History and reload: the window has arrows of its own, because a mouse with side buttons
	// sends them nowhere in a picture (08.12.2026).
	switch in.Action {
	case "back":
		_, err := tab.Back()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	case "forward":
		_, err := tab.Forward()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	case "reload":
		_, err := tab.Reload()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	url := strings.TrimSpace(in.URL)
	if !strings.Contains(url, "://") {
		url = "https://" + url
	}
	if _, err := tab.Navigate(url); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// wake keeps a headless tab rendering. Chrome throttles a page it considers
// hidden or inactive: a screenshot then blocks until it times out, and the
// screen looks like it freezes every other frame. Focus emulation, an active
// lifecycle and a bring-to-front are what make the tab behave like a tab
// somebody is looking at.
func (t *Tab) wake() error {
	return t.run(func(ctx context.Context) error {
		if err := emulation.SetFocusEmulationEnabled(true).Do(ctx); err != nil {
			return err
		}
		if err := page.SetWebLifecycleState(page.SetWebLifecycleStateStateActive).Do(ctx); err != nil {
			return err
		}
		return page.BringToFront().Do(ctx)
	}, 10*time.Second)
}

// SetViewport makes the page the size of the screen: the site reflows as on a
// phone instead of being shrunk into a thumbnail.
// SetViewport makes the page the size of the window, and renders it at the window's pixel ratio:
// text on a 2x display is sharp only if the page is drawn at 2x, not scaled up afterwards
// (08.12.2026).
func (t *Tab) SetViewport(width, height int, dpr float64) error {
	if dpr < 1 {
		dpr = 1
	}
	if dpr > 2.5 {
		dpr = 2.5
	}
	return t.run(func(ctx context.Context) error {
		return emulation.SetDeviceMetricsOverride(int64(width), int64(height), dpr, false).Do(ctx)
	}, 20*time.Second)
}

// ClearViewport returns the page to its desktop size.
func (t *Tab) ClearViewport() error {
	return t.run(func(ctx context.Context) error {
		return emulation.ClearDeviceMetricsOverride().Do(ctx)
	}, 20*time.Second)
}

// A frame is as wide as the window that shows it, in the window's own pixels: a screen measured at
// 1100 CSS pixels on a display with ratio 2 wants 1600 pixels of picture, not 840. The bounds keep a
// silly size from turning into a page of traffic (08.12.2026).
const (
	frameMinWidth     = 480
	frameMaxWidth     = 1600
	frameDefaultWidth = 840
)

// pixelRatio is the ratio of the window that is watching, at least one.
func (ms *ModuleServer) pixelRatio() float64 {
	ms.vpMu.Lock()
	dpr := ms.wantDPR
	ms.vpMu.Unlock()
	if dpr < 1 {
		dpr = 1
	}
	if dpr > 2.5 {
		dpr = 2.5
	}
	return dpr
}

// frameWidth is the width of one frame for the window that is watching.
func (ms *ModuleServer) frameWidth() int {
	ms.vpMu.Lock()
	w, dpr := ms.wantW, ms.wantDPR
	ms.vpMu.Unlock()
	if w <= 0 {
		return frameDefaultWidth
	}
	if dpr < 1 {
		dpr = 1
	}
	if dpr > 2.5 {
		dpr = 2.5
	}
	n := int(float64(w)*dpr + 0.5)
	if n < frameMinWidth {
		n = frameMinWidth
	}
	if n > frameMaxWidth {
		n = frameMaxWidth
	}
	return n
}

// FrameJPEG captures the viewport as a JPEG. A screenshot per frame is cheaper
// to reason about than a screencast: no session, no acknowledgement, no stale
// last frame, and it goes through any proxy that can pass a JSON response.
func (t *Tab) FrameJPEG(quality int64, maxWidth int, dpr float64) ([]byte, error) {
	var buf []byte
	err := t.run(func(ctx context.Context) error {
		_, _, _, vp, _, _, err := page.GetLayoutMetrics().Do(ctx)
		if err != nil {
			return err
		}
		// The clip is in document coordinates, so it has to start where the page is scrolled to:
		// a clip at the origin of a scrolled page is empty ground above the content, and the screen
		// showed a black rectangle instead of the site (07.12.2026).
		var scroll []float64
		if err := t.Evaluate("[window.scrollX || 0, window.scrollY || 0]", &scroll); err != nil || len(scroll) != 2 {
			scroll = []float64{0, 0}
		}
		if maxWidth <= 0 {
			maxWidth = frameDefaultWidth
		}
		// The clip is given in CSS pixels, and the device ratio multiplies the result: the scale
		// has to undo that ratio to land exactly on the width the window asked for (08.12.2026).
		if dpr < 1 {
			dpr = 1
		}
		scale := float64(maxWidth) / (float64(vp.ClientWidth) * dpr)
		if scale < 0.2 {
			scale = 0.2
		}
		if scale > 4 {
			scale = 4
		}
		shot, err := page.CaptureScreenshot().
			WithFormat(page.CaptureScreenshotFormatJpeg).
			WithQuality(quality).
			WithOptimizeForSpeed(true).
			WithFromSurface(true).
			WithCaptureBeyondViewport(true).
			WithClip(&page.Viewport{X: scroll[0], Y: scroll[1], Width: float64(vp.ClientWidth), Height: float64(vp.ClientHeight), Scale: scale}).
			Do(ctx)
		if err != nil {
			return err
		}
		buf = shot
		return nil
	}, 15*time.Second)
	if err != nil {
		return nil, err
	}
	return buf, nil
}

func randomToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// applyInput sends one event from the screen into the page being driven.
// Coordinates arrive in CSS pixels: the screen converts them from image pixels,
// so scaling stays a display concern.
func (t *Tab) applyInput(ev liveInput) error {
	switch ev.Type {
	case "mouse":
		typ := input.MouseMoved
		var buttons int64
		switch ev.Kind {
		case "down":
			typ = input.MousePressed
			buttons = 1
		case "up":
			typ = input.MouseReleased
		}
		button := input.Left
		switch ev.Button {
		case "right":
			button = input.Right
		case "middle":
			button = input.Middle
		case "none", "":
			if typ == input.MouseMoved {
				button = input.None
			}
		}
		count := ev.ClickCount
		if count <= 0 {
			count = 1
		}
		return t.run(func(ctx context.Context) error {
			return input.DispatchMouseEvent(typ, ev.X, ev.Y).
				WithButton(button).
				WithButtons(buttons).
				WithClickCount(int64(count)).
				WithModifiers(input.Modifier(ev.Modifiers)).
				Do(ctx)
		}, 10*time.Second)

	case "wheel":
		return t.run(func(ctx context.Context) error {
			p := input.DispatchMouseEvent(input.MouseWheel, ev.X, ev.Y)
			p.DeltaX, p.DeltaY = ev.DeltaX, ev.DeltaY
			return p.Do(ctx)
		}, 10*time.Second)

	case "key":
		typ := input.KeyRawDown
		shortcut := ev.Modifiers&(modAlt|modCtrl|modMeta) != 0
		if ev.Kind == "up" {
			typ = input.KeyUp
		} else if ev.Text != "" && !shortcut {
			// A character, shifted or not: send it as text so the field gets it.
			typ = input.KeyDown
		}
		return t.run(func(ctx context.Context) error {
			p := input.DispatchKeyEvent(typ).
				WithKey(ev.Key).
				WithCode(ev.Code).
				WithWindowsVirtualKeyCode(ev.VK).
				WithModifiers(input.Modifier(ev.Modifiers))
			if typ == input.KeyDown {
				p = p.WithText(ev.Text).WithUnmodifiedText(ev.Text)
			}
			return p.Do(ctx)
		}, 10*time.Second)

	case "text":
		return t.run(func(ctx context.Context) error {
			return input.InsertText(ev.Text).Do(ctx)
		}, 10*time.Second)
	}
	return fmt.Errorf("unknown input type %q", ev.Type)
}
