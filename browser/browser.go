// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
)

// Options configures the Chromium instance the server owns.
type Options struct {
	// ChromePath is the browser binary. Empty means "find one".
	ChromePath string
	// Headless keeps the window off the screen. The server defaults to true:
	// nobody watches the screen, and the whole point is that the client speaks
	// over the protocol, not over the desktop.
	Headless bool
	// ProfileDir keeps cookies and logins between runs of the server.
	ProfileDir string
	// DownloadDir is where downloads land.
	DownloadDir string
	// WindowSize is the "--window-size" value, WIDTH,HEIGHT.
	WindowSize string
	// UserAgent overrides the user agent. Empty means: derive a normal Chrome
	// user agent when headless, so sites do not see "HeadlessChrome".
	UserAgent string
	// DefaultTimeout bounds one browser operation.
	DefaultTimeout time.Duration
	// LiveAddr is where the live view listens when a tab is handed to a
	// person. Empty disables the live view. Loopback by default: the page can
	// drive a logged-in browser, so exposing it is a decision, not a default.
	LiveAddr string
	// IdleTimeout stops Chromium after this long without a call or a frame. The
	// profile and the tabs stay on disk, so the next call wakes the same browser.
	// Zero keeps it running.
	IdleTimeout time.Duration
	// HandoverTimeout releases a handover nobody touched for this long: a person
	// who walked away must not keep the agent blind until somebody remembers.
	// Zero keeps the handover forever.
	HandoverTimeout time.Duration
	// ReadyTimeout bounds the wait for a navigation to reach a usable
	// document. Exceeding it is a note, not a failure: a page that streams or
	// long-polls never finishes loading, and the script knows better what it
	// waits for.
	ReadyTimeout time.Duration
}

// DefaultOptions returns the options the server uses when a flag is not given.
// The directories follow the platform convention: a profile is configuration,
// downloads are data.
func DefaultOptions() Options {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		cfgDir = "."
	}
	base := filepath.Join(cfgDir, "browser-mcp")

	dl := filepath.Join(base, "downloads")
	if dataDir, err := os.UserCacheDir(); err == nil {
		dl = filepath.Join(dataDir, "browser-mcp", "downloads")
	}

	return Options{
		Headless:        true,
		ProfileDir:      filepath.Join(base, "profile"),
		DownloadDir:     dl,
		WindowSize:      "1440,900",
		DefaultTimeout:  60 * time.Second,
		ReadyTimeout:    15 * time.Second,
		IdleTimeout:     10 * time.Minute,
		HandoverTimeout: 30 * time.Minute,
		LiveAddr:        "127.0.0.1:0",
	}
}

// Browser is one Chromium process and the tabs opened in it. It is a child of
// the server process: it starts on first use and dies with the server, so there
// is no second service to install, supervise or forget about.
type Browser struct {
	opts Options

	mu       sync.Mutex
	allocCtx context.Context
	// base is the context every tab is a child of: chromedp hands the browser
	// over through a started context, not through the allocator.
	base    context.Context
	cancel  context.CancelFunc
	tabs    map[string]*Tab
	order   []string
	current string
	seq     int
	started time.Time
	version string
	chrome  string
	br      *chromedp.Browser
	// handoverMu guards the tab a person drives, and the screen that shows it.
	handoverMu sync.Mutex
	handover   *Handover
	screen     *ModuleServer

	// idleAt is the last moment the browser was used; the idle monitor reads it
	// to put the process to sleep when nobody is around.
	idleAt   atomic.Int64
	restored int
	// saveMu serialises the background writes of the tab list.
	saveMu  sync.Mutex
	lastErr error
}

// New returns a browser that has not started yet.
func New(opts Options) *Browser {
	if opts.DefaultTimeout <= 0 {
		opts.DefaultTimeout = 60 * time.Second
	}
	if opts.ReadyTimeout <= 0 {
		opts.ReadyTimeout = 15 * time.Second
	}
	if opts.IdleTimeout == 0 {
		opts.IdleTimeout = 10 * time.Minute
	}
	if opts.HandoverTimeout == 0 {
		opts.HandoverTimeout = 30 * time.Minute
	}
	if opts.WindowSize == "" {
		opts.WindowSize = "1440,900"
	}
	return &Browser{opts: opts, tabs: map[string]*Tab{}}
}

// Options returns the configuration in force.
func (b *Browser) Options() Options { return b.opts }

// Running reports whether the process is up.
func (b *Browser) Running() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cancel != nil
}

// Start launches Chromium if it is not running yet and opens the first tab.
// It is idempotent: a second call while running does nothing.
func (b *Browser) Start() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.startLocked()
}

func (b *Browser) startLocked() error {
	if b.cancel != nil {
		return nil
	}

	chromePath, err := resolveChrome(b.opts.ChromePath)
	if err != nil {
		b.lastErr = err
		return err
	}
	if err := os.MkdirAll(b.opts.ProfileDir, 0o700); err != nil {
		return fmt.Errorf("profile dir: %w", err)
	}
	if err := os.MkdirAll(b.opts.DownloadDir, 0o700); err != nil {
		return fmt.Errorf("download dir: %w", err)
	}
	// A hard kill (crash, reboot, SIGKILL) leaves the singleton files behind and
	// Chromium then refuses to start on the same profile. The profile belongs to
	// this server alone, so their presence means the previous run did not exit.
	cleanStaleLocks(b.opts.ProfileDir)

	opts := append([]chromedp.ExecAllocatorOption{},
		chromedp.DefaultExecAllocatorOptions[:]...,
	)
	opts = append(opts,
		chromedp.ExecPath(chromePath),
		chromedp.Flag("headless", b.opts.Headless),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("window-size", b.opts.WindowSize),
		chromedp.UserDataDir(b.opts.ProfileDir),
	)

	root := context.Background()
	allocCtx, cancel := chromedp.NewExecAllocator(root, opts...)
	b.allocCtx = allocCtx
	b.cancel = cancel
	b.chrome = chromePath
	b.started = time.Now()
	b.version = ""

	t := b.newTabLocked("about:blank")
	if t == nil {
		b.stopLocked()
		err := fmt.Errorf("chromium did not open a tab: %v", b.lastErr)
		return err
	}
	b.tabs = map[string]*Tab{t.id: t}
	b.order = []string{t.id}
	b.current = t.id

	if err := b.setDownloadBehaviorLocked(t); err != nil {
		b.lastErr = err
	}

	// Put back the pages of the previous run. The profile already carries the
	// logins; this is only "where was I".
	entries, current := b.loadTabs()
	b.restored = 0
	for i, entry := range entries {
		var tab *Tab
		if i == 0 {
			tab = t
		} else {
			tab = b.newTabLocked(entry.URL)
			if tab == nil {
				continue
			}
			b.tabs[tab.id] = tab
			b.order = append(b.order, tab.id)
		}
		if i == 0 {
			if _, err := tab.Navigate(entry.URL); err != nil && b.lastErr == nil {
				b.lastErr = err
			}
		}
		// The remembered title is shown until the page sets its own: a restored
		// tab that first says "" and then "Home" looks like a bug.
		if entry.Title != "" {
			tab.mu.Lock()
			if tab.title == "" {
				tab.title = entry.Title
			}
			tab.mu.Unlock()
		}
		b.restored++
	}
	if current >= 0 && current < len(b.order) {
		b.current = b.order[current]
	}
	b.Touch()
	return nil
}

// Touch marks the browser as used: it is what keeps the idle monitor from
// putting a working browser to sleep.
func (b *Browser) Touch() { b.idleAt.Store(time.Now().UnixNano()) }

// HandoverTimeout is the configured limit of an untouched handover.
func (b *Browser) HandoverTimeout() time.Duration { return b.opts.HandoverTimeout }

// ScreenIdle is how long a person has been away from a handover.
func (b *Browser) ScreenIdle(h *Handover) time.Duration {
	b.handoverMu.Lock()
	ms := b.screen
	b.handoverMu.Unlock()
	if ms == nil {
		return time.Since(h.Since)
	}
	return ms.Idle(h.Since)
}

// IdleFor is how long the browser has been unused.
func (b *Browser) IdleFor() time.Duration {
	last := b.idleAt.Load()
	if last == 0 {
		return 0
	}
	return time.Since(time.Unix(0, last))
}

// watchIdle stops Chromium after a long silence. A browser nobody looks at is
// 300 MB and a renderer per tab; switching it off costs one start (about 300 ms)
// and gives the memory back.
func (b *Browser) watchIdle(ctx context.Context) {
	timeout := b.opts.IdleTimeout
	if timeout <= 0 {
		return
	}
	// Ten checks per period, for both clocks: an untouched handover has its own
	// limit, and a monitor that only wakes every thirty seconds would hold a
	// finished handover for half a minute.
	tick := 30 * time.Second
	for _, t := range []time.Duration{timeout, b.opts.HandoverTimeout} {
		if t > 0 && t/10 < tick {
			tick = t / 10
		}
	}
	if tick < 20*time.Millisecond {
		tick = 20 * time.Millisecond
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if h := b.HandoverInfo(); h != nil {
			if b.HandoverTimeout() > 0 && b.ScreenIdle(h) >= b.HandoverTimeout() {
				_, _ = b.HandoverRelease()
			}
			continue
		}
		if !b.Running() {
			continue
		}
		if b.IdleFor() >= timeout {
			b.Stop()
		}
	}
}

// Stop closes Chromium and forgets every tab. The profile on disk stays, so
// logins survive a restart of the server.
func (b *Browser) Stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopLocked()
}

func (b *Browser) stopLocked() {
	if b.cancel == nil {
		return
	}
	// The pages are the one thing worth keeping when the process goes away.
	b.saveTabsLocked()
	for _, t := range b.tabs {
		t.close()
	}
	b.tabs = map[string]*Tab{}
	b.order = nil
	b.current = ""
	b.base = nil

	var proc *os.Process
	if b.br != nil {
		proc = b.br.Process()
		b.br = nil
	}
	b.cancel()
	b.cancel = nil
	b.allocCtx = nil

	// Wait for the process to let go of the profile: an immediate restart, or a
	// test that removes the directory, would otherwise fight with a dying
	// browser.
	if proc != nil {
		done := make(chan struct{})
		go func() {
			_, _ = proc.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		// Lstat, not Stat: SingletonLock is a symlink to name-pid, and Stat
		// follows it into nothing.
		if _, err := os.Lstat(filepath.Join(b.opts.ProfileDir, "SingletonLock")); os.IsNotExist(err) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cleanStaleLocks(b.opts.ProfileDir)
}

// Restart stops and starts the process again. It is the answer to a hung
// renderer, a crash, or a profile that a site has poisoned.
func (b *Browser) Restart() error {
	b.Stop()
	return b.Start()
}

// Version is the browser product string, e.g. "Chromium/156.0.8078.79".
func (b *Browser) Version() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.version
}

// ChromePath is the binary in use.
func (b *Browser) ChromePath() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.chrome
}

// StartedAt is when the process came up.
func (b *Browser) StartedAt() time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.started
}

// LastError is the last start failure, kept for browser_status.
func (b *Browser) LastError() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastErr
}

// Tabs lists the open tabs in creation order.
func (b *Browser) Tabs() []*Tab {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]*Tab, 0, len(b.order))
	for _, id := range b.order {
		if t, ok := b.tabs[id]; ok {
			out = append(out, t)
		}
	}
	return out
}

// Current returns the tab that operations use when none is named.
func (b *Browser) Current() *Tab {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tabs[b.current]
}

// Tab returns a tab by name, or nil.
func (b *Browser) Tab(id string) *Tab {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tabs[id]
}

// NewTab opens a tab and makes it current.
func (b *Browser) NewTab(url string) (*Tab, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cancel == nil {
		if err := b.startLocked(); err != nil {
			return nil, err
		}
	}
	t := b.newTabLocked(url)
	if t == nil {
		return nil, fmt.Errorf("cannot open a tab: %v", b.lastErr)
	}
	b.tabs[t.id] = t
	b.order = append(b.order, t.id)
	b.current = t.id
	return t, nil
}

// CloseTab closes one tab and moves the current tab back to its neighbours.
func (b *Browser) CloseTab(id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	t, ok := b.tabs[id]
	if !ok {
		return fmt.Errorf("no such tab: %s", id)
	}
	if b.base == t.ctx {
		// Every other tab is a child of this context: replace the anchor before
		// it goes, or the whole browser goes with it.
		if repl := b.newTabLocked("about:blank"); repl != nil {
			b.tabs[repl.id] = repl
			b.order = append(b.order, repl.id)
			b.base = repl.ctx
		}
	}
	t.close()
	delete(b.tabs, id)
	for i, s := range b.order {
		if s == id {
			b.order = append(b.order[:i], b.order[i+1:]...)
			break
		}
	}
	if b.current == id {
		b.current = ""
		if len(b.order) > 0 {
			b.current = b.order[len(b.order)-1]
		}
	}
	b.mu.Unlock()
	b.saveTabs()
	b.mu.Lock()
	return nil
}

// SelectTab makes a tab current.
func (b *Browser) SelectTab(id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.tabs[id]; !ok {
		return fmt.Errorf("no such tab: %s", id)
	}
	b.current = id
	b.mu.Unlock()
	b.saveTabs()
	b.mu.Lock()
	return nil
}

// newTabLocked creates a tab context and waits until Chromium gives it a target
// id, which is the moment the tab really exists.
func (b *Browser) newTabLocked(url string) *Tab {
	if b.allocCtx == nil {
		return nil
	}
	parent := b.allocCtx
	if b.base != nil {
		parent = b.base
	}
	ctx, cancel := chromedp.NewContext(parent)
	t := &Tab{
		b:      b,
		ctx:    ctx,
		cancel: cancel,
		refs:   map[string]cdp.BackendNodeID{},
		url:    url,
	}

	err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		c := chromedp.FromContext(ctx)
		if c == nil || c.Target == nil {
			return errors.New("no target")
		}
		t.target = c.Target.TargetID
		return nil
	}))
	if err != nil {
		b.lastErr = err
		cancel()
		return nil
	}

	if b.base == nil {
		b.base = ctx
		if c := chromedp.FromContext(ctx); c != nil {
			b.br = c.Browser
		}
	}
	b.seq++
	t.id = fmt.Sprintf("t%d", b.seq)
	t.attachConsole()

	if b.opts.Headless && b.opts.UserAgent == "" {
		_ = b.setUserAgentLocked(t)
	}
	if url != "" && url != "about:blank" {
		if _, err := t.Navigate(url); err != nil {
			b.lastErr = err
		}
	}
	return t
}

// setUserAgentLocked hides the "HeadlessChrome" marker: several sites refuse
// their normal pages when they see it, hh.ru among them.
func (b *Browser) setUserAgentLocked(t *Tab) error {
	if b.version == "" {
		var product string
		err := chromedp.Run(t.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
			_, prod, _, _, _, err := browser.GetVersion().Do(ctx)
			if err != nil {
				return err
			}
			product = prod
			return nil
		}))
		if err != nil {
			return err
		}
		b.version = product
	}
	ua := b.opts.UserAgent
	if ua == "" {
		ua = desktopUserAgent(b.version)
	}
	return chromedp.Run(t.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return emulation.SetUserAgentOverride(ua).Do(ctx)
	}))
}

// desktopUserAgent turns "Chromium/156.0.8078.79" into the user agent a normal
// Chrome of that version sends on this platform.
func desktopUserAgent(product string) string {
	ver := product
	if _, after, ok := strings.Cut(product, "/"); ok {
		ver = after
	}
	var platform string
	switch runtime.GOOS {
	case "windows":
		platform = "Windows NT 10.0; Win64; x64"
	case "darwin":
		platform = "Macintosh; Intel Mac OS X 10_15_7"
	default:
		platform = "X11; Linux x86_64"
	}
	return fmt.Sprintf("Mozilla/5.0 (%s) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%s Safari/537.36",
		platform, ver)
}

func (b *Browser) setDownloadBehaviorLocked(t *Tab) error {
	return chromedp.Run(t.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return browser.SetDownloadBehavior(browser.SetDownloadBehaviorBehaviorAllow).
			WithDownloadPath(b.opts.DownloadDir).
			WithEventsEnabled(true).
			Do(ctx)
	}))
}

// applyUserAgent sends the current user agent to a freshly opened tab.
func (b *Browser) applyUserAgent(t *Tab) {
	b.mu.Lock()
	headless, ua := b.opts.Headless, b.opts.UserAgent
	b.mu.Unlock()
	if !headless && ua == "" {
		return
	}
	if ua == "" {
		ua = desktopUserAgent(b.Version())
	}
	_ = chromedp.Run(t.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return emulation.SetUserAgentOverride(ua).Do(ctx)
	}))
}

func (b *Browser) downloadDir() string { return b.opts.DownloadDir }

// cleanStaleLocks removes the Chromium single-instance files left by a process
// that did not exit. Only the profile owned by this server is ever touched.
func cleanStaleLocks(dir string) {
	for _, name := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie"} {
		_ = os.Remove(filepath.Join(dir, name))
	}
}

// resolveChrome finds a Chromium-based browser to drive.
func resolveChrome(given string) (string, error) {
	if given != "" {
		if _, err := os.Stat(given); err != nil {
			return "", fmt.Errorf("chrome binary %q: %w", given, err)
		}
		return given, nil
	}
	if env := os.Getenv("BROWSER_MCP_CHROME"); env != "" {
		return resolveChrome(env)
	}

	var names []string
	var dirs []string
	switch runtime.GOOS {
	case "windows":
		names = []string{"chrome.exe", "msedge.exe", "chromium.exe"}
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
			if d := os.Getenv(env); d != "" {
				dirs = append(dirs,
					filepath.Join(d, "Google", "Chrome", "Application"),
					filepath.Join(d, "Microsoft", "Edge", "Application"),
					filepath.Join(d, "Chromium", "Application"))
			}
		}
	case "darwin":
		names = []string{"Chromium", "Google Chrome", "Microsoft Edge"}
		for _, n := range names {
			p := filepath.Join("/Applications", n+".app", "Contents", "MacOS", n)
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
		return "", errors.New("no Chromium-based browser found in /Applications")
	default:
		names = []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "microsoft-edge", "chrome"}
	}

	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p, nil
		}
	}
	for _, d := range dirs {
		for _, n := range names {
			p := filepath.Join(d, n)
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
	}
	return "", errors.New("no Chromium-based browser found: install Chromium, or set --chrome / BROWSER_MCP_CHROME")
}
