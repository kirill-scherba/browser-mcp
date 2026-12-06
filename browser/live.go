// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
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
	// LiveURL is where a person watches and drives the tab. It carries a token
	// that is rotated for every handover, so a stale link stops working.
	LiveURL string `json:"live_url,omitempty"`
	// Snapshot is the page as the agent last saw it, so it knows what it was
	// doing when it stopped.
	Snapshot string `json:"snapshot,omitempty"`
}

// Modifier bits as the live page reports them; CDP uses the same values.
const (
	modAlt   = 1
	modCtrl  = 2
	modMeta  = 4
	modShift = 8
)

// liveInput is one event the live page forwards.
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

// HandoverTake stops the agent and gives a person the tab. It returns the live
// URL, the state of the page and a snapshot of where the agent stopped.
func (b *Browser) HandoverTake(tabID string) (*Handover, error) {
	t, err := b.tabByID(tabID)
	if err != nil {
		return nil, err
	}
	b.handoverMu.Lock()
	defer b.handoverMu.Unlock()

	token, err := randomToken()
	if err != nil {
		return nil, err
	}
	url, err := b.startLive(token)
	if err != nil {
		return nil, err
	}
	snap, serr := t.Snapshot(SnapshotOptions{MaxLines: 200})
	if serr != nil {
		snap = ""
	}

	b.handover = &Handover{
		TabID:    t.ID(),
		Since:    time.Now(),
		URL:      t.URL(),
		Title:    t.Title(),
		LiveURL:  url,
		Snapshot: snap,
	}
	b.live.setTab(t)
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
	if b.live != nil {
		b.live.setTab(nil)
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

// handoverTab is the tab a person drives, or nil.
func (b *Browser) handoverTab() *Tab {
	h := b.HandoverInfo()
	if h == nil {
		return nil
	}
	return b.Tab(h.TabID)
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

// startLive brings the live view up once and returns its URL with the token.
func (b *Browser) startLive(token string) (string, error) {
	if b.live == nil {
		live, err := newLiveServer(b)
		if err != nil {
			return "", err
		}
		b.live = live
	}
	b.live.setToken(token)
	return fmt.Sprintf("http://%s/live?t=%s", b.live.addr(), token), nil
}

func randomToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// liveServer serves the page a person uses to see and drive a tab: frames over
// server-sent events, input over POST. No websocket, no extra dependency, and
// nothing but loopback unless the operator says otherwise.
type liveServer struct {
	b       *Browser
	address string
	srv     *http.Server
	hub     *frameHub

	mu    sync.Mutex
	token string
	tab   *Tab
	cast  *screencast
}

func newLiveServer(b *Browser) (*liveServer, error) {
	addr := b.opts.LiveAddr
	if addr == "" {
		return nil, fmt.Errorf("the live view is disabled (--live-addr is empty)")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("live view: %w", err)
	}
	ls := &liveServer{b: b, address: ln.Addr().String(), hub: newFrameHub()}
	mux := http.NewServeMux()
	mux.HandleFunc("/live", ls.handleLive)
	mux.HandleFunc("/frames", ls.handleFrames)
	mux.HandleFunc("/input", ls.handleInput)
	mux.HandleFunc("/release", ls.handleRelease)
	ls.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = ls.srv.Serve(ln) }()
	return ls, nil
}

func (ls *liveServer) addr() string { return ls.address }

func (ls *liveServer) setToken(token string) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	ls.token = token
}

func (ls *liveServer) setTab(t *Tab) {
	ls.mu.Lock()
	prev := ls.cast
	ls.tab = t
	ls.cast = nil
	ls.mu.Unlock()
	if prev != nil {
		prev.stop()
	}
}

// currentTab returns the tab being driven and the token, if a handover is on.
func (ls *liveServer) currentTab() (*Tab, string, bool) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.tab == nil || ls.token == "" {
		return nil, "", false
	}
	return ls.tab, ls.token, true
}

func (ls *liveServer) authorized(r *http.Request) bool {
	_, token, ok := ls.currentTab()
	if !ok {
		return false
	}
	got := r.URL.Query().Get("t")
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

func (ls *liveServer) handleLive(w http.ResponseWriter, r *http.Request) {
	if !ls.authorized(r) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	tab, _, _ := ls.currentTab()
	page := strings.NewReplacer(
		"{{TAB}}", html.EscapeString(tab.ID()),
		"{{URL}}", html.EscapeString(tab.URL()),
	).Replace(livePage)
	_, _ = io.WriteString(w, page)
}

func (ls *liveServer) handleFrames(w http.ResponseWriter, r *http.Request) {
	if !ls.authorized(r) {
		http.NotFound(w, r)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming is not supported", http.StatusInternalServerError)
		return
	}

	tab, _, _ := ls.currentTab()
	cast, err := ls.screencastFor(tab)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ch, cancel := ls.hub.subscribe()
	defer cancel()
	cast.attach()

	for {
		select {
		case <-r.Context().Done():
			cast.detach()
			return
		case <-cast.done:
			cast.detach()
			return
		case frame := <-ch:
			if _, err := fmt.Fprintf(w, "data: %s\n\n", frame); err != nil {
				cast.detach()
				return
			}
			flusher.Flush()
		}
	}
}

func (ls *liveServer) screencastFor(t *Tab) (*screencast, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.cast != nil {
		return ls.cast, nil
	}
	if ls.tab == nil {
		return nil, fmt.Errorf("no handover is in progress")
	}
	cast, err := newScreencast(t, ls.hub)
	if err != nil {
		return nil, err
	}
	ls.cast = cast
	return cast, nil
}

func (ls *liveServer) handleInput(w http.ResponseWriter, r *http.Request) {
	if !ls.authorized(r) {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST is required", http.StatusMethodNotAllowed)
		return
	}
	tab, _, _ := ls.currentTab()
	if tab == nil {
		http.Error(w, "handover is off", http.StatusConflict)
		return
	}
	var ev liveInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&ev); err != nil {
		http.Error(w, "bad event: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := tab.applyInput(ev); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (ls *liveServer) handleRelease(w http.ResponseWriter, r *http.Request) {
	if !ls.authorized(r) {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST is required", http.StatusMethodNotAllowed)
		return
	}
	if _, err := ls.b.HandoverRelease(); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// applyInput sends one event from the live page into the page being driven.
// Coordinates arrive in CSS pixels: the live page converts them from image
// pixels, so scaling stays a display concern.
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

// frameHub fan-outs screencast frames to the live view clients and keeps the
// last one, so a client that connects later draws something at once.
type frameHub struct {
	mu   sync.Mutex
	subs map[chan []byte]struct{}
	last []byte
}

func newFrameHub() *frameHub {
	return &frameHub{subs: map[chan []byte]struct{}{}}
}

func (h *frameHub) subscribe() (chan []byte, func()) {
	ch := make(chan []byte, 8)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	last := h.last
	h.mu.Unlock()
	if last != nil {
		select {
		case ch <- last:
		default:
		}
	}
	return ch, func() {
		h.mu.Lock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
		h.mu.Unlock()
	}
}

func (h *frameHub) publish(frame []byte) {
	h.mu.Lock()
	h.last = frame
	for ch := range h.subs {
		select {
		case ch <- frame:
		default: // a slow viewer skips a frame instead of stalling the browser
		}
	}
	h.mu.Unlock()
}

// screencast pumps JPEG frames of one tab into the hub and acknowledges each
// frame: the browser stops sending until a frame is acknowledged.
type screencast struct {
	tab  *Tab
	hub  *frameHub
	acks chan int64
	done chan struct{}

	mu        sync.Mutex
	clients   int
	startOnce sync.Once
	stopOnce  sync.Once
}

func newScreencast(t *Tab, hub *frameHub) (*screencast, error) {
	cs := &screencast{tab: t, hub: hub, acks: make(chan int64, 16), done: make(chan struct{})}

	chromedp.ListenTarget(t.ctx, func(ev any) {
		frame, ok := ev.(*page.EventScreencastFrame)
		if !ok {
			return
		}
		payload, err := json.Marshal(map[string]any{
			"jpeg": frame.Data,
			"vw":   int(frame.Metadata.DeviceWidth),
			"vh":   int(frame.Metadata.DeviceHeight),
		})
		if err == nil {
			cs.hub.publish(payload)
		}
		select {
		case cs.acks <- frame.SessionID:
		default:
		}
	})

	go func() {
		for {
			select {
			case <-cs.done:
				return
			case id := <-cs.acks:
				_ = chromedp.Run(t.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
					return page.ScreencastFrameAck(id).Do(ctx)
				}))
			}
		}
	}()

	if err := chromedp.Run(t.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return page.StartScreencast().
			WithFormat(page.ScreencastFormatJpeg).
			WithQuality(70).
			WithMaxWidth(1280).
			WithMaxHeight(900).
			WithEveryNthFrame(1).
			Do(ctx)
	})); err != nil {
		return nil, fmt.Errorf("screencast: %w", err)
	}
	return cs, nil
}

func (cs *screencast) attach() {
	cs.mu.Lock()
	cs.clients++
	cs.mu.Unlock()
}

func (cs *screencast) detach() {
	cs.mu.Lock()
	cs.clients--
	n := cs.clients
	cs.mu.Unlock()
	if n <= 0 {
		cs.stop()
	}
}

func (cs *screencast) stop() {
	cs.stopOnce.Do(func() {
		close(cs.done)
		_ = chromedp.Run(cs.tab.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
			return page.StopScreencast().Do(ctx)
		}))
	})
}
