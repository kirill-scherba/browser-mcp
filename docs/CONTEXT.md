# Context — browser-mcp

## Project Overview

browser-mcp is an MCP server that gives a model hands in a browser. It runs one
Chromium as a child of the server process, keeps a JavaScript scope open over it,
and exposes a single tool — `browser_exec` — that runs a whole multi-step
scenario in one call: navigate, find an element, click it, wait for the result,
read the page.

## Key Problem Solved

Reading a page is solved: `web_fetch` renders JavaScript and returns text. What
is not solved is acting on a page — logging in, filling a form, dismissing a
banner, walking a multi-step flow, reading a page that only exists after three
clicks. Those are the cases where an agent currently asks a person to do it.

A tool-per-action MCP server does not fit either: a six-step scenario costs six
round trips, the model pays context for thirty tool schemas, and the page has to
be re-identified after every call. Here the surface is five tools, and the API is
a language with state.

## What it is, in one table

| Part | Choice |
|---|---|
| Browser | Chromium over CDP via `chromedp v0.15.1` |
| JavaScript scope | `goja`, held in the server process, synchronous API, no event loop |
| Lifecycle | Chromium is a child of the server: starts on first use, dies with it |
| Profile | `~/.config/browser-mcp/profile`, so cookies and logins survive a restart |
| Transport | stdio (default) or Streamable HTTP (`--http`) |
| Tool arguments | `toolargs v0.2.0` (`toolmcp.Tool`) |
| MCP library | `mark3labs/mcp-go v1.7.0` |

## Tools

- `browser_exec` — JavaScript in the persistent scope; returns value, logs, images
- `browser_handover` — stops the agent and hands the tab to a person, or takes it back
- `browser_help` — the API cheat sheet (`browser://api` resource serves the same text)
- `browser_status` — running, binary, profile, tabs, timeout, last error
- `browser_restart` — restart Chromium; `fresh_profile` also throws cookies away
- `js_reset` — forget the JavaScript scope, keep tabs and refs

## Decisions worth remembering

1. **Synchronous JS API, no promises.** `goja` has no event loop; chromedp calls
   block anyway. A promise layer would add `goja_nodejs/eventloop` and a second
   failure mode for zero benefit. The cost is that `await` does not exist — and
   does not need to.
2. **`return` at the top level is accepted** by re-running the body as a function,
   because refusing it costs more than supporting it. The answer notes that vars
   declared inside that body do not survive.
3. **Refs, not selectors, in the happy path.** `snapshot()` renders the
   accessibility tree with `e12`-style refs; a ref is one lookup server-side,
   where a CSS selector costs a page round trip. Refs die on navigation.
4. **A failed selector answers with a fresh snapshot.** That is what makes the
   agent loop converge in one step instead of guessing.
5. **Clicks are real mouse events at coordinates** (`Input.dispatchMouseEvent`
   after `DOM.getBoxModel`), not `element.click()`. hh-bot learned this the hard
   way: some controls ignore scripted clicks.
6. **Headless user agent is rewritten** to a normal Chrome one, for the same
   reason: hh.ru serves a degraded page to `HeadlessChrome`.
7. **The profile belongs to this server only.** A second process on the same
   `user-data-dir` is refused by Chromium, so the directory is not shared with a
   person's own browser.
8. **No per-tab refactor across process restarts.** Tabs and JS state die with
   the server; the profile survives. A daemon that outlives the MCP server was
   rejected: the house rule is that everything a server needs starts with it.
9. **Images travel as MCP image content**, not as base64 inside JSON text.
10. **The screen is a module, not a link.** One process serves the screen and
    `/mcp`; the installation proxies `/api/module/browser/…`, and the relay
    already carries that path to a phone. A port forward was the first answer and
    it was wrong: the person is on a phone, and the machine has no display.
11. **The page is told to be the size of the window.** The screen measures itself
    and applies `Emulation.setDeviceMetricsOverride`, so the site reflows like on
    a phone; a desktop page shrunk into a thumbnail is unreadable and cannot be
    scrolled. On release the override is cleared before the snapshot.
12. **A password is never asked for in chat.** The tab changes hands:
    `browser_handover({take:true})` refuses every agent call on that tab and hands
    out a live URL; the person types in the page; `take:false` returns a fresh
    snapshot. The screen is served by the MCP server itself, as a module of the
    installation, because this host has no display and because a second service
    would be a second thing to install.
13. **Navigation waits for `readyState`, not for `load`.** A page that holds a
    request open never fires the load event; waiting for it turned a 0.7 s page
    (cooksy.teonet.app) into a 60 s timeout. The wait is capped by
    `-ready-timeout`, and hitting the cap is a note, not an error.
14. **The screen keeps two frames in flight.** A phone link costs 100–150 ms per
    round trip and a capture costs 35 ms: one request at a time is dominated by
    waiting, not by drawing. Two in flight nearly double the frame rate (measured
    5.6 → 10.4 fps against a 100 ms proxy); three add nothing.
15. **SSE does not survive the installation proxy**, which buffers it: the first
    bytes of a stream arrived after 5.1 s instead of 0.1 s. The screen asks for a
    stream first and falls back to polling, so a direct connection takes the better
    path and a phone takes the working one.
16. **The browser remembers where it was, and sleeps when ignored.** Tabs live in
    `tabs.json` next to the profile (URLs only, up to eight, ignored after a
    month); cookies live in the profile. Chromium stops after `-idle-timeout` of
    silence, because an idle browser is ~300 MB plus a renderer per tab, and a
    start costs about 300 ms.
17. **Frames are a context, not a coordinate system.** Switching a frame creates
    an isolated world for its JavaScript; `DOM.getBoxModel` already answers in page
    coordinates, so clicks need no offset. A test with a frame at 120×180 settled
    it after a wrong first guess.
18. **Dialogs are answered immediately.** A dialog blocks the renderer, so an
    unanswered one turns every call on the tab into a timeout. The policy is
    explicit: accept an alert, dismiss a confirm or a prompt unless told otherwise.
19. **An untouched handover expires.** Thirty minutes without a touch on the
    screen releases it; otherwise a person who walked away keeps the agent blind
    and the browser awake for hours, which happened on 07.12.2026.
20. **Big values spill to a file.** A value over 20 000 characters is written to
    the temp directory and the answer points at it, so one call cannot burn the
    context.

## Layout

```
cmd/browser-mcp/main.go   flags, signals, one call into the package
browser/browser.go        Chromium lifecycle, tabs, profile, downloads, chrome lookup
browser/tab.go            one page: navigation, evaluate, console, refs, screenshots
browser/snapshot.go       accessibility tree → indented text with refs
browser/find.go           selector parsing and resolution (ref, css, role, text, …)
browser/actions.go        click, fill, type, press, scroll, select, check, wait, read
browser/keys.go           the keyboard: named keys, modifiers, raw vs text events
browser/api.go            the operation table: one JSON-in/JSON-out dispatcher
browser/session.go        goja runtime, logs, images, exec, timeout, spill
browser/api.js            the JS API (embedded): tabs, methods, console
browser/help.md           the cheat sheet (embedded), served by tool and resource
browser/live.go           handover: state, refusals, live view (SSE + input)
browser/live.html         the page a person drives the tab with
browser/tools.go          MCP tools with toolargs
browser/run.go            server wiring, transports, resource
```

## Related

- `docs/DESIGN.md` — why the pieces are shaped this way
- `docs/STATUS.md` — what is done, what is known to be missing
