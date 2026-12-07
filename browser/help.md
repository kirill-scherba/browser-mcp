# browser_exec — the scripting API

One call runs a whole script against a real Chromium. The JavaScript scope is
kept between calls: variables, tab handles and the page itself stay where the
previous call left them. The value of the last expression is the answer.

Rules that save a call:

- `var` survives to the next call. `let`/`const` do not: at the top level they
  are declared once and a second declaration is an error.
- `return` at the top level works, but the code is then run as a function and
  nothing it declares survives.
- Refs (`e12`) come from `snapshot()`. They live until the page navigates; after
  that, take a fresh snapshot.
- A failed selector answers with a fresh snapshot, so read it instead of
  retrying blind.

## Tabs

```js
t                       // the current tab, bound at the start of every call
tab()                   // the current tab as a handle
tab("t2")               // that tab, made current
tab("https://x.y")      // a new tab with the url
tab({url: "https://x.y"})
tabs()                  // [{id, url, title, current}]
t = tab("t2")           // switch, and keep the handle
t.close()
```

## Navigation

```js
t.goto("https://hh.ru")   // -> {url, title, note?}, waits until the page is readable
t.back(); t.forward(); t.reload()
t.url(); t.title()
```

`goto` returns as soon as the document is parsed and its scripts have run
(`readyState`). It does not wait for the load event, because a page that keeps a
request open never fires it. When the page is still loading after the ready
timeout, the answer carries `note` — read what you need with `waitFor` instead of
calling `goto` again:

```js
t.waitFor({css: "#result"})
```

## Looking

```js
t.snapshot()                            // accessibility tree with refs
t.snapshot({max_lines: 150})            // shorter
t.snapshot({within: "e5"})              // one subtree
t.snapshot({interactive: true})         // only things to act on
t.snapshot({diff: true})                // what changed since the last snapshot
t.text()                                // visible text of the page
t.text("css=table")                     // of one element
t.html("e3"); t.attr("e3", "href"); t.value("e7")
t.count("css=tr"); t.exists("e9"); t.visible("e9")
t.eval("document.querySelectorAll('a').length")   // JSON-able result
t.console()                             // console output of the page
t.shot()                                // viewport, returned as an image
t.shot({full: true})                    // whole page
t.shot({target: "e3"})                  // one element
```

## Acting

A selector is a ref, a CSS string, or an object:

```js
t.click("e12")
t.click("css=button.submit")
t.click({role: "button", name: "Откликнуться"})     // substring by default
t.click({text: "Отправить", exact: true})
t.click({label: "Имя"}); t.click({placeholder: "Поиск"})
t.click({testid: "submit"}); t.click({xpath: "//a[2]"})
t.click({role: "link", name: "Next", index: 1})     // the second match
t.clickAt(120, 340)                                 // a point, not an element
```

```js
t.dblclick("e12"); t.hover("e12"); t.drag("e3", "e9")
t.fill("e7", "Baron")            // focus, replace, -> {value}
t.type("e7", "Baron", {delay_ms: 40})   // real keystrokes
t.press("Enter"); t.press("Tab"); t.press("Control+a")
t.scroll(600)                    // by pixels
t.scroll("e20")                  // that element into view
t.select("e4", "spb"); t.select("e4", ["a", "b"])
t.check("e5", true)              // -> {checked}
t.clipboard("text"); t.clipboard()   // write / read
```

Clicks go through the browser input pipeline at real coordinates: controls that
ignore `element.click()` — and sites that look for trusted events — behave as
they do for a person. When a click is intercepted by an overlay, the error says
so; then aim with `clickAt`.

## Frames

```js
t.frames()                       // [{id, url, name, depth}], the page first
t.frame({url: "/pay"})           // by url substring
t.frame({name: "checkout"}); t.frame(1)   // by name attribute, by position
t.mainFrame()                    // back to the page itself
```

While a frame is active, element search, `eval`, `text` and clicks work inside
it; refs and coordinates follow the frame. `snapshot()` shows the frame's tree.

## Files

```js
t.upload("css=input[type=file]", ["/tmp/report.pdf"])    // -> {files: 1}
t.waitForDownload("report", 30000)                       // -> {name, path, bytes}
t.downloads()                                            // what is already there
```

The paths are on the machine the browser runs on — the same machine the agent
works on.

## Dialogs

A page that opens `alert`, `confirm` or `prompt` blocks every call on the tab
until it is answered, so the screen answers at once and records what happened:

```js
t.dialogs()                      // [{type, message, action, answer}]
t.dialogPolicy("accept", "Baron") // answer everything, prompt() gets "Baron"
t.dialogPolicy("dismiss")
t.dialogs({clear: true})
```

The default accepts an `alert` (it only informs) and dismisses `confirm` and
`prompt`: consent is not given on someone's behalf.

## Network

For a page that renders from JSON, read the answer instead of the DOM:

```js
t.click("css=#load");
const r = t.waitForResponse("/api/items", {status: 200, timeout_ms: 10000});
const data = JSON.parse(t.responseBody(r));
t.responses()                    // what the page received recently
```

## Assertions

```js
t.assertVisible({role: "button", name: "Save"});
t.assertText("css=h1", "Заказ оформлен");
t.assertCount("css=tr", 10);
```

A failure names the selector, what it saw and what it wanted — the value of an
e2e script is in the message it leaves behind.

## Waiting

```js
t.waitFor({css: "#result"})                 // visible, default 20s
t.waitFor({role: "button", name: "Готово"}, 30000)
t.waitFor({text: "Отклик отправлен"})
t.waitFor({url: "/vacancy/"})               // url contains
t.waitFor({css: ".spinner", gone: true})    // disappeared
t.waitForResponse("/api/items")             // a network answer arrived
t.waitFor("css=#done")                      // string shorthand
t.sleep(500)                                // only when nothing else fits
```

## Answer

```js
t.goto(url);
const rows = t.count("css=tr");
({rows: rows, title: t.title()})     // last expression -> value
```

`console.log(...)` from the script, and `console` output of the page, come back
under `logs`. Images come back as image content of the result.

## Login and handover

When a page wants a password, a one-time code or a consent the agent must not
know, stop and hand the tab to the person:

```js
// the agent, before a login form
browser_handover({take: true})     // -> {live_url, tab, url, snapshot}
browser_handover({take: false})    // -> {snapshot} of the page after the login
```

While the handover is on, the agent has no access to the tab: `browser_exec`,
snapshots and screenshots are refused with the reason and the way back. The
person opens `live_url`, sees the tab, clicks and types in it — the password goes
straight into the page and never into the chat. They press «Отдать управление»
(or the agent calls `take: false`), and the answer carries a fresh snapshot.
Refs from that snapshot are valid: continue from the page the person left.

## Result

```json
{"ok": true, "value": ..., "logs": [], "duration_ms": 812, "tab": "t1",
 "url": "...", "title": "..."}
```

On a failure `ok` is false and `error` says why; a failed selector also brings
`snapshot`. A value larger than 20 000 characters is written to a file and
`file` points at it.
