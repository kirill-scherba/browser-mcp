// browser-mcp script prelude.
//
// This file is loaded into every JavaScript scope, so it is both the API and
// its documentation: what is written here is what a script may call. It is kept
// in plain ES5 on purpose — it has to run in goja, not in a browser.
(function (g) {
  "use strict";

  var call = __bm.call;

  function invoke(op, tab, args) {
    return JSON.parse(call(op, tab, JSON.stringify(args || {})));
  }

  // Tab is a handle: it holds the tab id, nothing else. All the state — refs,
  // console, history — lives in the server, which is why the handle survives a
  // navigation and a js_reset.
  function Tab(id) {
    this.id = id;
  }

  Tab.prototype["goto"] = function (url) {
    return invoke("goto", this.id, { url: url });
  };
  Tab.prototype.back = function () { return invoke("back", this.id); };
  Tab.prototype.forward = function () { return invoke("forward", this.id); };
  Tab.prototype.reload = function () { return invoke("reload", this.id); };
  Tab.prototype.url = function () { return invoke("url", this.id); };
  Tab.prototype.title = function () { return invoke("title", this.id); };

  Tab.prototype.snapshot = function (opts) {
    return invoke("snapshot", this.id, opts || {});
  };
  Tab.prototype.find = function (target) {
    return invoke("find", this.id, { target: target });
  };

  Tab.prototype.click = function (target, opts) {
    return invoke("click", this.id, merge({ target: target }, opts || {}));
  };
  // clickAt acts on a point of the page, which is how a control that ignores
  // scripted clicks is reached.
  Tab.prototype.clickAt = function (x, y, opts) {
    return invoke("click", this.id, merge({ xy: [x, y] }, opts || {}));
  };
  Tab.prototype.dblclick = function (target, opts) {
    return invoke("dblclick", this.id, merge({ target: target }, opts || {}));
  };
  Tab.prototype.hover = function (target) {
    return invoke("hover", this.id, { target: target });
  };
  Tab.prototype.drag = function (from, to) {
    return invoke("drag", this.id, { from: from, to: to });
  };
  Tab.prototype.fill = function (target, text) {
    return invoke("fill", this.id, { target: target, text: String(text) });
  };
  Tab.prototype.type = function (target, text, opts) {
    return invoke("type", this.id, merge({ target: target, text: String(text) }, opts || {}));
  };
  Tab.prototype.press = function (key) {
    return invoke("press", this.id, { key: key });
  };
  Tab.prototype.scroll = function (target, dy) {
    // Three shapes, because all three are written by hand: scroll(400),
    // scroll("e12"), scroll({target: "e12", dy: 300}).
    if (typeof target === "number") {
      return invoke("scroll", this.id, { dy: target });
    }
    if (target && typeof target === "object" && !isSelectorKey(target)) {
      return invoke("scroll", this.id, {
        target: target.target === undefined ? null : target.target,
        dy: target.dy || 0,
        dx: target.dx || 0
      });
    }
    return invoke("scroll", this.id, { target: target, dy: dy || 0 });
  };

  // isSelectorKey tells a selector object {role, css, text…} from an options
  // object {target, dy, dx}.
  function isSelectorKey(o) {
    var keys = ["ref", "css", "role", "name", "text", "label", "placeholder", "testid", "xpath"];
    for (var i = 0; i < keys.length; i++) {
      if (o[keys[i]] !== undefined) return true;
    }
    return false;
  }
  Tab.prototype.select = function (target, values) {
    return invoke("select", this.id, {
      target: target,
      values: Object.prototype.toString.call(values) === "[object Array]" ? values : [values]
    });
  };
  Tab.prototype.check = function (target, checked) {
    return invoke("check", this.id, { target: target, checked: !!checked });
  };

  Tab.prototype.text = function (target) {
    return invoke("text", this.id, target === undefined ? {} : { target: target });
  };
  Tab.prototype.attr = function (target, name) {
    return invoke("attr", this.id, { target: target, name: name });
  };
  Tab.prototype.html = function (target) {
    return invoke("html", this.id, target === undefined ? {} : { target: target });
  };
  Tab.prototype.value = function (target) {
    return invoke("value", this.id, { target: target });
  };
  Tab.prototype.count = function (target) {
    return invoke("count", this.id, { target: target });
  };
  Tab.prototype.exists = function (target) {
    return invoke("exists", this.id, { target: target });
  };
  Tab.prototype.visible = function (target) {
    return invoke("visible", this.id, { target: target });
  };
  Tab.prototype.eval = function (js) {
    return invoke("eval", this.id, { js: js });
  };

  Tab.prototype.waitFor = function (cond, timeoutMs) {
    if (typeof cond === "string") {
      var m = /^([a-z]+)=(.*)$/.exec(cond);
      cond = m ? makeCondition(m[1], m[2]) : { text: cond };
    }
    return invoke("waitFor", this.id, merge({ timeout_ms: timeoutMs || 20000 }, cond));
  };

  Tab.prototype.shot = function (opts) {
    return invoke("shot", this.id, opts || {});
  };
  Tab.prototype.console = function (opts) {
    return invoke("console", this.id, merge({ drain: true }, opts || {}));
  };
  Tab.prototype.clipboard = function (write) {
    return write === undefined ? invoke("clipboard", this.id, {})
      : invoke("clipboard", this.id, { write: String(write) });
  };
  // dialogs() shows what the page asked and how it was answered. A confirm or a
  // prompt is dismissed unless a policy says otherwise: consent is not given on
  // someone's behalf.
  Tab.prototype.dialogs = function (opts) {
    return invoke("dialogs", this.id, opts || {});
  };
  Tab.prototype.dialogPolicy = function (policy, text) {
    return invoke("dialogs", this.id, { policy: policy, text: text === undefined ? "" : String(text) });
  };

  // frames() lists them, frame({index|url|name}) makes the following calls work
  // inside one, mainFrame() comes back.
  Tab.prototype.frames = function () {
    return invoke("frames", this.id, {});
  };
  Tab.prototype.frame = function (sel) {
    if (sel === undefined || sel === null || sel === "main") {
      return invoke("frame", this.id, { main: true });
    }
    if (typeof sel === "number") {
      return invoke("frame", this.id, { index: sel });
    }
    if (typeof sel === "string") {
      return invoke("frame", this.id, { url: sel });
    }
    return invoke("frame", this.id, sel);
  };
  Tab.prototype.mainFrame = function () {
    return invoke("frame", this.id, { main: true });
  };

  Tab.prototype.upload = function (target, paths) {
    return invoke("upload", this.id, {
      target: target,
      paths: Object.prototype.toString.call(paths) === "[object Array]" ? paths : [paths]
    });
  };
  Tab.prototype.downloads = function () {
    return invoke("downloads", "", {});
  };
  Tab.prototype.waitForDownload = function (name, timeoutMs) {
    return invoke("waitForDownload", this.id, { name: name || "", timeout_ms: timeoutMs || 60000 });
  };

  // Network: what the page asked for and got. Reading the JSON a page rendered
  // from is one call instead of a scraping loop.
  Tab.prototype.responses = function () {
    return invoke("responses", this.id, {});
  };
  Tab.prototype.waitForResponse = function (url, opts) {
    return invoke("waitForResponse", this.id, merge({ url: url || "", timeout_ms: 30000 }, opts || {}));
  };
  Tab.prototype.responseBody = function (idOrResponse) {
    var id = typeof idOrResponse === "string" ? idOrResponse : idOrResponse.request_id;
    return invoke("responseBody", this.id, { id: id });
  };

  // Assertions for e2e scripts: a failure says what it expected and what it saw.
  Tab.prototype.assertVisible = function (target) {
    if (!this.visible(target)) {
      throw new Error("assertVisible: " + JSON.stringify(target) + " is not visible");
    }
    return true;
  };
  Tab.prototype.assertText = function (target, want, opts) {
    var got = this.text(target);
    var exact = opts && opts.exact;
    var ok = exact ? got === want : String(got).indexOf(want) >= 0;
    if (!ok) {
      throw new Error("assertText: " + JSON.stringify(target) + " contains " +
        JSON.stringify(String(got).slice(0, 200)) + ", want " + (exact ? "exactly " : "") + JSON.stringify(want));
    }
    return true;
  };
  Tab.prototype.assertCount = function (target, want) {
    var got = this.count(target);
    if (got !== want) {
      throw new Error("assertCount: " + JSON.stringify(target) + " has " + got + ", want " + want);
    }
    return true;
  };

  Tab.prototype.clearStorage = function () {
    return invoke("clearStorage", this.id, {});
  };
  Tab.prototype.close = function () {
    return invoke("closeTab", "", { id: this.id });
  };
  Tab.prototype.sleep = function (ms) {
    __bm.sleep(ms || 100);
  };

  // makeCondition turns "url=login" or "css=#done" into a wait condition.
  function makeCondition(kind, value) {
    var c = {};
    if (kind === "url") c.url = value;
    else if (kind === "css") c.css = value;
    else if (kind === "role") c.role = value;
    else c.text = value;
    return c;
  }

  // merge is a small Object.assign: goja has Object.assign, but keeping the
  // prelude free of newer builtins makes it portable to older runtimes.
  function merge(a, b) {
    for (var k in b) {
      if (Object.prototype.hasOwnProperty.call(b, k)) a[k] = b[k];
    }
    return a;
  }

  // tab() — no argument: the current tab. A name: that tab, made current. A url
  // or {url}: a new tab. {id}: an existing tab.
  function tab(arg) {
    if (arg === undefined || arg === null) {
      return new Tab("current");
    }
    if (typeof arg === "string") {
      if (/^t\d+$/.test(arg)) {
        invoke("selectTab", "", { id: arg });
        return new Tab(arg);
      }
      return new Tab(invoke("newTab", "", { url: arg }).id);
    }
    if (typeof arg === "object") {
      if (arg.id) {
        invoke("selectTab", "", { id: arg.id });
        return new Tab(arg.id);
      }
      return new Tab(invoke("newTab", "", { url: arg.url || "" }).id);
    }
    throw new Error("tab(): expected nothing, a tab id, a url or {url}");
  }

  function tabs() {
    return invoke("tabs", "", {});
  }

  g.tab = tab;
  g.tabs = tabs;
  g.Tab = Tab;
  // currentTab is a handle that follows whatever tab is current: it never goes
  // stale, and it needs no round trip.
  g.__bm.currentTab = function () {
    return new Tab("current");
  };

  g.console = {
    log: function () { __bm.log("log", joinArgs(arguments)); },
    info: function () { __bm.log("info", joinArgs(arguments)); },
    warn: function () { __bm.log("warn", joinArgs(arguments)); },
    error: function () { __bm.log("error", joinArgs(arguments)); },
    debug: function () { __bm.log("debug", joinArgs(arguments)); }
  };

  function joinArgs(args) {
    var out = [];
    for (var i = 0; i < args.length; i++) {
      var v = args[i];
      if (typeof v === "string") out.push(v);
      else {
        try { out.push(JSON.stringify(v)); } catch (e) { out.push(String(v)); }
      }
    }
    return out.join(" ");
  }
})(this);
