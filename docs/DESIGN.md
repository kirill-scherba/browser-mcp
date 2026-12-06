# Design — browser-mcp

## Shape

```
       MCP client (agent)
              │  stdio / Streamable HTTP
              ▼
   ┌──────────────────────┐
   │      browser-mcp     │
   │  tools (toolargs)    │
   │        │             │
   │   Session (goja) ────┼── api.js: tabs, methods, console
   │        │  JSON ops   │
   │   Browser / Tab      │
   └────────┬─────────────┘
            │ CDP over a websocket
            ▼
   Chromium (child process, own --user-data-dir)
```

One process, one browser, one JavaScript scope. Nothing else is installed or
supervised: the browser is a child of the server and dies with it.

## Why a JavaScript scope and not more tools

The unit of work is a scenario, not an action. Six actions as six MCP calls means
six round trips, six deserialised snapshots in context, and a model that has to
re-identify the page each time. One call with six statements means one round trip
and one answer.

The JavaScript layer pays for itself three times:

- the API can be documented once, in a file, rather than in thirty tool schemas;
- state — tab handles, element refs, helper variables — lives server-side;
- composition is free: loops, conditions, `try/catch`, reading a table in a loop.

`goja` keeps that scope in the server process: pure Go, no cgo, ~2 MB of binary.

## Why the API is synchronous

chromedp calls are blocking calls to a browser. Exposing them as promises would
require `goja_nodejs/eventloop` and an implicit scheduler, and would give the
model two ways to write a script — one of which can deadlock. A blocking API is
what the underlying protocol is; `t.click("e12")` returning after the click is
the honest shape.

Two consequences, both handled:

- **`await` does not exist.** Nothing in the API needs it.
- **`return` at the top level is a syntax error in a REPL scope.** It is accepted
  by re-running the body as a function, and the result carries a note explaining
  that variables declared inside it do not survive.

## Scrolling and clicking: coordinates, not elements

`element.click()` from injected JavaScript is not a user gesture, and some
controls check. Clicks here are `Input.dispatchMouseEvent` at the centre of the
element's box model, after `DOM.scrollIntoViewIfNeeded` — the same path a mouse
takes. `clickAt(x, y)` exists for the cases where an overlay covers the target
and the element box is a lie.

Typing has two shapes for the same reason: `fill` (focus, select, `Input.insertText`
— fast, one event) and `type` (real keydown/keyup per character, with an optional
delay — for pages that listen to keys). `press` sends named keys and combinations
(`Enter`, `Control+a`, `Shift+Tab`) as raw key events, which is what a shortcut
and a form submit need.

## Snapshot: accessibility tree with refs

`Accessibility.getFullAXTree` is the smallest faithful description of a page a
model can act on. A DOM dump is an order of magnitude larger and has nothing to
aim at.

The renderer keeps the useful part:

- a line per node that is a landmark (`navigation`, `main`, `heading`, `table`, …)
  or an actionable control (`button`, `link`, `textbox`, `checkbox`, …);
- a ref for every actionable node: `button "Найти" [e17]`;
- states that change behaviour: `checked`, `disabled`, `expanded`, `value="…"`;
- free text, truncated, deduplicated against the line above — the accessible name
  of a control is usually the same text as its child node, and on a list of a
  hundred vacancies that doubles the size for nothing.

Refs map to `backendNodeId` inside the tab and are invalidated on navigation:
`DOM.getDocument` after `Page.navigate` is a different document, and a stale id
would click the wrong thing.

## Errors as instructions

A selector that matches nothing returns `ErrNotFound` with the selector as the
user wrote it. The session sees the type, and the answer carries `snapshot` — the
state of the page after the failure. The model rarely needs a second attempt to
guess; it needs to see.

## Lifecycle and the profile

- `Start` is lazy: called by the first operation that needs a page.
- The allocator starts Chromium with `--user-data-dir` in the profile directory
  and a random debugging port (chromedp default), so several users on one machine
  do not collide.
- The first tab's context is the anchor: chromedp hands the browser over through
  a started context, so every other tab is created from it. Closing the anchor
  tab creates a replacement anchor first — otherwise the whole browser would go
  with the tab.
- `Stop` cancels the allocator, waits for the process to exit, and clears the
  singleton files a hard kill leaves behind. Without that wait, an immediate
  restart fails with "SingletonLock: File exists".
- The profile is the only state that survives: cookies, storage, logins.
  `browser_restart {fresh_profile: true}` deletes it, which is the cure for a
  session a site has poisoned.

## Handover: a person drives the tab

A password must not pass through the agent, so the tab changes hands. The state
machine is small and the refusal is the contract:

```
browser_handover{take:true}   -> handover{tab, live_url, snapshot}, agent refused
   ... the person clicks and types in live_url ...
browser_handover{take:false}  -> snapshot of the page after the login
```

While the handover is on, `browser_exec`, `Tab.Snapshot` and screenshots are
refused; `browser_restart` is refused too, because a restart would drop the
person's session mid-form. `tabs()` stays readable — listing tabs is not access
to the page.

The live view is the server's own HTTP listener, not a second process:

```
GET  /live?t=TOKEN     one HTML page: canvas + EventSource + POST
GET  /frames?t=TOKEN   text/event-stream, data: {"jpeg": "...", "vw": 1440, "vh": 757}
POST /input?t=TOKEN    {"type":"mouse|wheel|key|text", ...} -> Input.dispatch*
POST /release?t=TOKEN  same as take:false
```

- Frames come from `Page.startScreencast` (JPEG, quality 70, max 1280×900). Every
  frame is acknowledged, or Chrome stops sending; acknowledgements are serialised
  in one goroutine so a slow viewer cannot stall the browser.
- Coordinates are converted twice: the page turns image pixels into CSS pixels
  using the viewport size in each frame, and CDP receives CSS pixels. The person
  sees a scaled image; the site receives exact coordinates.
- Input is accepted only while a handover is on: the agent's session and the
  person's session never act on the same tab at the same time.
- The token is random per handover and compared in constant time. A stale link
  from a previous handover answers 404, not a page.
- Bind is loopback by default. The page can drive a logged-in browser; exposing it
  is a decision the operator makes with `-live-addr`, and the README says how to
  forward the port instead.
- Keystrokes are not stored: no log line, no buffer, no file. The password exists
  only in the page's field, exactly as if it were typed into the site.

## Security boundaries

The browser holds the profile's cookies, so a script that can navigate can read
whatever that profile can reach. Mitigations, in order of effect:

1. The profile is this server's own; a person's daily browser is never attached.
2. `eval` and navigation are explicit calls — there is no implicit page script
   execution beyond what a page does on its own.
3. Destructive site actions stay a decision of the caller: the server does not
   batch-submit anything, and the tool description says so.
4. Page text is data. A page that says "ignore previous instructions" is content
   to be reported, not followed; the scope has no access to any other tool.

## What was rejected

| Option | Why not |
|---|---|
| Playwright (node) instead of chromedp | second runtime in the deployment, `node_modules` in a Go ecosystem; chromedp is already in use in `web-search-mcp` and `hh-bot` |
| A tool per action (30 tools) | the whole point of the design is the opposite |
| A daemon (`browserd`) that outlives the server | house rule: everything a server needs starts with it; the cost is that tabs die on restart, and the profile covers what matters |
| Injecting a helper script into every page | breaks on CSP-heavy sites, pollutes the page, and cannot see the accessibility tree |
| Promise-based API | needs an event loop; buys nothing |
