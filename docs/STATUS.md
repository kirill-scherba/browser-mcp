# Status — browser-mcp

## Current version

**v0.3.5** — six tools, one JavaScript scope over one Chromium, and a screen that
is a module of the installation: a person logs in on a phone and hands the tab
back.

## 0.4.0 — M2: the rest of the browser

- [x] **Frames**: `frames()`, `frame({url|name|index})`, `mainFrame()`. Element
      search, `eval`, `text`, clicks and `snapshot()` work inside the frame; the
      box model already carries page coordinates, so no offset is added (the first
      guess was the opposite and a test settled it)
- [x] **Dialogs**: a page that opens `alert`/`confirm`/`prompt` used to block the
      tab until the operation timeout. Dialogs are answered at once and recorded
      (`dialogs()`, `dialogPolicy()`); the default accepts alerts and dismisses
      confirm/prompt
- [x] **Files**: `upload(target, paths)` through `DOM.setFileInputFiles`,
      `waitForDownload(name)`, `downloads()`
- [x] **Network**: `waitForResponse(url, {status})`, `responseBody()`,
      `responses()` — a page that renders from JSON is read from the answer
- [x] **Assertions**: `assertVisible`, `assertText`, `assertCount` with a message
      that names the selector, what it saw and what it wanted
- [x] **Snapshot diff**: `snapshot({diff: true})` answers "did the click work"
      with the lines that changed
- [x] **A stale handover is released** after `-handover-timeout` (30 min) without
      a touch on the screen, so a person who walked away cannot keep the agent
      blind; an active screen is never cut off
- [x] `tabs.json` keeps titles, so a restored tab shows a name until the page sets
      its own
- [x] `scroll({target, dy})` is accepted next to `scroll("e12", 400)`
- [x] `browser_help` lists the real sections of the cheat sheet instead of a
      hand-written list

## 0.3.5 — the browser remembers, and sleeps

- [x] Open pages are remembered: `tabs.json` next to the profile keeps up to eight
      URLs and the current one, written after navigation and on stop, restored on
      the next start. Cookies and logins were already in the profile; this is
      "where was I"
- [x] An old tab list (over 30 days) is ignored: that is not a session, it is a
      memory
- [x] Chromium stops after `-idle-timeout` of silence (10 min by default, 0 keeps
      it running). A handover never sleeps, and an open window keeps touching the
      browser, so a person is never cut off
- [x] Tests: three pages and the current one survive a restart; a silent browser
      stops by itself

## 0.3.4 — two frames in flight, and inertia

- [x] The screen keeps **two frame requests in flight**: on a phone link the round
      trip is about ten times the capture, so waiting for an answer before asking
      for the next one was the bottleneck. Measured against a proxy with 100 ms
      round trip: 5.6 fps with one, **10.4 fps with two**, 10.6 with three (the
      capture pipeline is then the limit)
- [x] Polling asks for quality 45: about 20 KB → 12 KB per frame, which matters on
      a mobile relay more than on loopback
- [x] Inertia: a finger that lifts keeps the page moving with a decaying fling, so
      scrolling stops feeling like dragging a picture
- [x] The screen tries a server-sent event stream first and falls back to polling
      in 1.2 s. The installation proxy buffers SSE — measured: first bytes after
      5.1 s instead of 0.1 s — so on a phone the fallback is the path; the stream
      stays for a direct connection

## 0.3.3 — the screen does not freeze

- [x] A headless tab Chrome considers hidden is throttled, and a screenshot then
      blocks until it times out: every other frame took 15 s and the screen looked
      frozen. `Emulation.setFocusEmulationEnabled`, an active web lifecycle state
      and `Page.bringToFront` at handover and after a tab switch keep the renderer
      awake
- [x] Frames go out back to back (20 ms floor) instead of after a fixed 180 ms
      pause; the encoder optimises for speed
- [x] The screen shows the frame rate it actually gets, so "slow" is a number
      and not an impression

## 0.3.2 — taps work on a phone

- [x] A tap is sent as mouse down+up; a failing handler shows its error in the
      note line instead of doing nothing silently
- [x] `setPointerCapture` removed from the touch path: on a touch pointer it
      threw, and the whole gesture was lost with it — the tap arrived as
      `pointerdown/pointerup/click` and nothing reached the page
- [x] The gesture ends on a window listener too, so a finger that leaves the
      canvas still finishes the tap
- [x] Tests: a real `Input.dispatchTouchEvent` tap lands on the page at the
      canvas centre; a drag scrolls the page and leaves no click behind
- [x] The screen's listener is closed with the browser, so a restart does not
      leave a port held

## 0.3.x — the screen is a module

- [x] `-addr`: one process serves the screen, its API and MCP at `/mcp`; the
      installation proxies `/api/module/browser/…` and the relay carries it, so a
      phone gets the window without a port forward
- [x] `module.json` and a registry entry; the gateway no longer starts a second
      process on the same profile
- [x] The screen measures itself and sets the page to that size
      (`Emulation.setDeviceMetricsOverride`): the site reflows as on a phone and
      fills the window instead of being shrunk into a thumbnail, and it scrolls
- [x] Tab strip: list, switch, close, open; the address bar navigates
- [x] A tap is a click, a finger drag scrolls the page, mouse drag stays a drag;
      keys Enter/Tab/⌫/Esc and a text box for the soft keyboard
- [x] A frame is `Page.captureScreenshot` per request — no screencast session, no
      acknowledgements, nothing for a proxy to break
- [x] The page size is restored on release, before the snapshot, so the agent
      continues from the layout it will actually see

## 0.2.0 — handover and the live view (M3, without a display)

- [x] `browser_handover({take:true})` stops the agent: `browser_exec`, snapshots
      and screenshots are refused with the tab, the page and the call that gives
      control back; the answer carries `live_url` and the page the agent left
- [x] `browser_handover({take:false})` returns a fresh snapshot of the page after
      the login, with refs valid for the next call
- [x] Live view served by the MCP server: `Page.startScreencast` → SSE frames,
      `Input.dispatch*` ← POST, canvas painted page in the browser of the person
- [x] Token per handover, loopback by default, `/input` refuses unless a handover
      is on; no keystroke is stored anywhere
- [x] `browser_status` reports the handover; `browser_restart` refuses while one is on
- [x] Tests: refusal contract, text reaching a field through the live endpoint
      (including a shifted character), token authorization, a real frame in the stream
- [x] Verified: a frame of the test page with the typed value is a real screenshot

## Earlier

**v0.1.1** — five tools, one JavaScript scope over one Chromium, M1 of the plan.
0.1.1 fixed navigation: `goto`/`back`/`forward`/`reload` wait for `readyState`
instead of the load event, so a page that never finishes loading no longer hangs
the call (issue #3).

## 0.1.1 — navigation no longer waits for the load event

- [x] `goto`, `back`, `forward`, `reload` wait for `document.readyState` with
      `-ready-timeout` (15 s default); exceeding it is a note on the answer
- [x] `back`/`forward` use `GetNavigationHistory` + `NavigateToHistoryEntry`
- [x] Regression test: a response that flushes its body and then stays open; the
      call returns in seconds, the page is readable, the note says why
- [x] Verified on cooksy.teonet.app: 60 s timeout → 0.7 s, page usable

## Phase 1 (M1) — done

- [x] Chromium as a child of the server: lazy start, clean stop, stale lock cleanup
- [x] Own profile, downloads, window size, user agent override while headless
- [x] Tabs: list, open, select, close, anchor rebase when the first tab closes
- [x] Navigation: goto, back, forward, reload, url, title
- [x] Accessibility snapshot with refs, `within`, `max_lines`, `interactive`
- [x] Selectors: ref, css, xpath, role+name, text, label, placeholder, testid,
      index, exact, and Playwright-style `css=`/`text=` prefixes
- [x] Actions: click, dblclick, clickAt, hover, drag, fill, type, press, scroll,
      select, check
- [x] Reads: text, attr, value, html, count, exists, visible, eval, console
- [x] Waits: css, text, role+name, url, ref, gone, attached, with timeout
- [x] Screenshots: viewport, full page, one element; returned as image content
- [x] Failed selector answers with a fresh snapshot
- [x] Persistent JS scope: `var` survives, `let` documented as one-shot,
      top-level `return` accepted, `js_reset` throws the scope away
- [x] Timeout per call via `Runtime.Interrupt`; big values spill to a file
- [x] `toolargs` for arguments, `browser://api` resource, `browser_help`
- [x] Unit tests (no browser) and integration tests (one Chromium per test, ~8 s)
- [x] Verified on hh.ru: banner dismissed, search filled, Enter, results counted,
      no headless detection

## Phase 2 (M2) — next

- [ ] Frames: list, switch, act inside an iframe
- [ ] Downloads: wait-for-download, read the file list, open a downloaded document
- [ ] File upload: set files on an `<input type=file>` through `DOM.setFileInputFiles`
- [ ] Dialogs: `alert`/`confirm`/`prompt` handling (`Page.javascriptDialogOpening`)
- [ ] Network: wait for a response by URL pattern, read the JSON a page fetched
- [ ] `t.assert*` helpers with readable failures for e2e scripts
- [ ] Selector caching: reuse a resolved ref while the document is unchanged
- [ ] Snapshot diff between calls, so a script can say "what changed"

## Phase 3 (M3) — human in the loop

- [x] `handover(true)`: `browser_exec` refuses while a person drives the tab
- [x] Live view: `Page.startScreencast` into a small page with input forwarding
- [ ] Headful takeover: `--headless=false` on a machine with a display, so the
      person can simply use the window instead of the live view
- [ ] Frames while the page is idle: the stream repaints on change only, so a
      static page shows its last frame — fine for a login form, worth a refresh
      button later

## Known issues

- **Chromium must be installed.** The server answers with a clear error and
  `browser_status` shows the reason, but nothing installs it. On Windows Edge
  covers this out of the box.
- **The JS scope does not survive a restart of the server.** Tabs and variables
  die; the profile (cookies, logins) survives. Accepted by design.
- **`let`/`const` at the top level are one-shot** in a persistent scope: a second
  declaration is a syntax error. Documented in the cheat sheet; `var` is the way.
- **An op that blocks in the browser blocks the interrupt**, because the
  interrupt only lands when JS runs again. Each browser operation has its own
  context timeout, so the worst case is `-timeout`, not forever.
- **Selector-based element search runs in the page's main world**, so a page that
  redefines `querySelector` could break it. Not observed; a known trade-off.
- **No profile isolation per task.** One server instance, one profile: two agents
  driving the same instance share cookies. A second instance needs
  `--profile` and `--http` on another port.
