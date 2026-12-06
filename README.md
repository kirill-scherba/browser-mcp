# browser-mcp 🐪🎩

MCP server that gives a model hands in a browser: one long-lived Chromium, one
tool that runs a whole multi-step scenario, and a JavaScript scope that survives
between calls.

```
t.goto("https://hh.ru/vacancies?text=golang");
t.click({role: "button", name: "Понятно"});
t.fill({role: "combobox", name: "Поиск по вакансиям"}, "perl");
t.press("Enter");
t.waitFor({url: "perl"}, 20000);
({found: t.count("css=[data-qa=vacancy-serp__vacancy]"), title: t.title()})
```

One call: navigate, dismiss a banner, type, press Enter, wait, count. The next
call continues in the same tab with the same variables.

## Why

Most tools that drive a browser expose thirty operations as thirty MCP tools.
Every step costs a round trip, the model pays context for schemas it does not
use, and the page state has to be re-identified after each call. Here the tool
set is small and the API is a language:

| | browser-mcp | a tool-per-action server |
|---|---|---|
| Calls for a 6-step scenario | 1 | 6 |
| Context for discovery | one cheat sheet | 30 tool schemas |
| State between calls | variables, tab handles, refs | whatever the model repeats |

Reading a page is not the point — `web_fetch` does that. The point is login,
clicks, forms, dynamic content and multi-step flows that only a real browser
with a real profile can reach.

## Tools

| Tool | What it does |
|---|---|
| `browser_exec` | runs JavaScript in the persistent scope; returns value, console, images |
| `browser_help` | prints the API cheat sheet (also the `browser://api` resource) |
| `browser_status` | running or not, binary, profile, tabs, timeout |
| `browser_restart` | restart Chromium, optionally with a fresh profile |
| `js_reset` | forget the JavaScript scope; tabs and refs stay |

## Quick start

```bash
go build -o browser-mcp ./cmd/browser-mcp
./browser-mcp                 # stdio, as any MCP client expects
./browser-mcp --http 127.0.0.1:7790   # Streamable HTTP
```

A Chromium-based browser must be installed. It is found automatically
(`chromium`, `google-chrome`, `msedge`, `Chromium.app`, …); `--chrome` or
`BROWSER_MCP_CHROME` points at a specific binary.

The browser is a **child of the server**: it starts on the first call that needs
it, and it dies with the server. There is no second process to install,
supervise or forget.

## Install in AnyText

1. AnyText → Настройки → MCP → «Доступные серверы» → **Browser** → «Установить».
2. Install Chromium if the machine has none. Any Chromium-based browser will do:
   on Windows Microsoft Edge is always present.
3. Tools: `browser_exec`, `browser_help`, `browser_status`, `browser_restart`,
   `js_reset`.

The profile lives in `~/.config/browser-mcp/profile` (Linux) or
`%AppData%\browser-mcp\profile` (Windows): cookies and logins survive a restart
of the server. Downloads land in the cache directory under `browser-mcp/downloads`.

## The API

`browser_help` prints it in full; `browser://api` serves the same text. The short
version:

```js
t.goto(url); t.back(); t.reload(); t.url(); t.title()
t.snapshot({max_lines: 200, within: "e5", interactive: true})   // aria tree with refs
t.click("e12"); t.click({role: "button", name: "Save"}); t.clickAt(120, 340)
t.fill("e7", "text"); t.type("e7", "text", {delay_ms: 30}); t.press("Control+a")
t.scroll(600); t.hover("e3"); t.drag("e3", "e9")
t.select("e4", "value"); t.check("e5", true)
t.text(); t.text("css=table"); t.attr("e3", "href"); t.value("e7"); t.html()
t.count("css=tr"); t.exists("e9"); t.visible("e9"); t.eval("document.title")
t.waitFor({text: "Saved"}, 10000); t.waitFor({url: "/done/"}); t.waitFor({css: ".spinner", gone: true})
t.shot(); t.shot({full: true}); t.shot({target: "e3"})
tabs(); tab("https://x.y"); tab("t2"); t.close(); t.console(); t.clipboard("text")
```

A selector is a ref (`e12`), a CSS selector, a Playwright-style string
(`css=`, `text=`, `xpath=`, `label=`, `placeholder=`, `testid=`), or an object
(`{role, name, index, exact}`).

Clicks travel through the browser input pipeline at real coordinates, so controls
that ignore `element.click()` and sites that look for trusted events behave as
they do for a person. Refs come from `snapshot()` and live until the page
navigates.

A failed selector does not just error: the answer carries a fresh snapshot, so
the next step is obvious instead of blind.

## Options

```
-chrome string        path to a Chromium-based browser (default: find one)
-headless             run without a window (default true)
-profile string       profile directory (default ~/.config/browser-mcp/profile)
-downloads string     download directory
-window-size string   window size, WIDTH,HEIGHT (default "1440,900")
-user-agent string    user agent (default: a normal Chrome user agent when headless)
-timeout duration     timeout of one browser operation (default 1m0s)
-ready-timeout dur    how long a navigation waits for the page to be readable (default 15s)
-http string          serve Streamable HTTP on this address instead of stdio
-version              print the version
```

Environment: `BROWSER_MCP_CHROME`, `BROWSER_MCP_HEADLESS`, `BROWSER_MCP_USER_AGENT`.

`timeout_ms` on `browser_exec` bounds one call; the default is `-timeout`.

## Design notes

- Chromium is driven over CDP through `chromedp`; nothing is injected into the
  page except explicit `eval`.
- The JavaScript scope is `goja`, kept in the server process. The API is
  synchronous on purpose: browser calls block, and a promise layer would only add
  an event loop and a second way to be wrong. `return` at the top level is
  accepted by re-running the body as a function, and the answer says so.
- Navigation waits for `document.readyState`, not for the load event: a page that
  keeps a request open (long polling, a beacon that never closes) never fires
  `load`, and waiting for it turned a 0.7 s page into a 60 s timeout. Exceeding
  `-ready-timeout` is a note on the answer, not a failure — the page is usually
  readable, and the script knows what it is waiting for.
- While headless, the user agent is rewritten to a normal Chrome one: several
  sites serve their pages only to browsers that do not announce
  `HeadlessChrome`.
- A profile poisoned by a site is thrown away by `browser_restart` with
  `fresh_profile`.

## Development

```bash
go test ./...                                  # unit tests, no browser needed
BROWSER_MCP_TEST=1 go test ./... -race         # integration tests: starts Chromium
BROWSER_MCP_TEST=1 go test ./browser -v        # one browser per test, ~8s
```

Docs: [CONTEXT](docs/CONTEXT.md), [DESIGN](docs/DESIGN.md),
[STATUS](docs/STATUS.md).

## License

BSD 3-Clause. See [LICENSE](LICENSE).
