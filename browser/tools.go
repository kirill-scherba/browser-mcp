// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	toolmcp "github.com/kirill-scherba/toolargs/mcp"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// Version is the server version, replaced at build time if needed.
var Version = "0.8.1"

// ExecArgs are the arguments of browser_exec.
type ExecArgs struct {
	Code string `arg:"code,required" desc:"JavaScript run in the persistent session; the value of its last expression is the answer"`
	// TimeoutMs bounds the call. The default is the server timeout (60s).
	TimeoutMs int `arg:"timeout_ms" desc:"Milliseconds to allow for this call (default: server timeout)"`
}

// ResetArgs are the arguments of js_reset; there are none.
type ResetArgs struct{}

// HelpArgs are the arguments of browser_help.
type HelpArgs struct {
	Topic string `arg:"topic" desc:"Section to print: tabs, navigation, looking, acting, waiting, result. Empty prints everything"`
}

// StatusArgs are the arguments of browser_status; there are none.
type StatusArgs struct{}

// RestartArgs are the arguments of browser_restart.
type RestartArgs struct {
	// FreshProfile starts with a clean profile, which is how a poisoned session
	// is thrown away.
	FreshProfile bool `arg:"fresh_profile" desc:"Also delete cookies and storage of the profile before starting"`
}

// TabInfo is one line of browser_status.
type TabInfo struct {
	ID    string `json:"id"`
	URL   string `json:"url,omitempty"`
	Title string `json:"title,omitempty"`
}

// HandoverArgs are the arguments of browser_handover.
type HandoverArgs struct {
	Take bool   `arg:"take,required" desc:"true: stop the agent and open the live view; false: take the tab back and return a fresh snapshot"`
	Tab  string `arg:"tab" desc:"Tab to hand over (default: the current one)"`
}

// Status is what browser_status answers.
type Status struct {
	Running         bool      `json:"running"`
	Version         string    `json:"version"`
	Chrome          string    `json:"chrome"`
	Headless        bool      `json:"headless"`
	Profile         string    `json:"profile"`
	Downloads       string    `json:"downloads"`
	UptimeSec       int64     `json:"uptime_sec,omitempty"`
	IdleSec         int64     `json:"idle_sec,omitempty"`
	IdleTimeout     string    `json:"idle_timeout,omitempty"`
	RestoredTabs    int       `json:"restored_tabs,omitempty"`
	DefaultTimeout  string    `json:"default_timeout"`
	Handover        *Handover `json:"handover,omitempty"`
	HandoverIdleSec int64     `json:"handover_idle_sec,omitempty"`
	HandoverTimeout string    `json:"handover_timeout,omitempty"`
	Tabs            []TabInfo `json:"tabs"`
	LastError       string    `json:"last_error,omitempty"`
}

// Tools returns the tool set of the server.
func Tools(b *Browser, s *Session) []server.ServerTool {
	return []server.ServerTool{
		execTool(s),
		handoverTool(b),
		helpTool(),
		statusTool(b, s),
		restartTool(b, s),
		resetTool(s),
	}
}

func execTool(s *Session) server.ServerTool {
	tool := mcp.NewTool("browser_exec",
		mcp.WithDescription("Run JavaScript against a real Chromium and return the value, the console output "+
			"and any screenshots. The scope is kept between calls, so one call can find an element, click it, wait "+
			"for the result and read the page, and the next call continues in the same tab. Read the API with "+
			"browser_help, or from the browser://api resource."),
		mcp.WithString("code", mcp.Required(),
			mcp.Description("JavaScript in the persistent session. `t` is the current tab: "+
				"t.goto(url), t.snapshot(), t.click({role:\"button\",name:\"Save\"}), t.fill(\"e7\",\"text\"), "+
				"t.waitFor({text:\"Saved\"}), t.text(), t.shot()")),
		mcp.WithNumber("timeout_ms", mcp.Description("Milliseconds to allow for this call (default: server timeout)")),
	)

	return toolmcp.Tool(tool, func(ctx context.Context, in ExecArgs) (*mcp.CallToolResult, error) {
		timeout := time.Duration(in.TimeoutMs) * time.Millisecond
		res := s.Exec(in.Code, timeout)
		return execResult(res), nil
	})
}

// execResult turns one exec into an MCP result: text plus images.
func execResult(res ExecResult) *mcp.CallToolResult {
	out := map[string]any{
		"ok":          res.OK,
		"duration_ms": res.Duration,
	}
	if res.Value != nil {
		out["value"] = res.Value
	}
	if len(res.Logs) > 0 {
		out["logs"] = res.Logs
	}
	if res.Error != "" {
		out["error"] = res.Error
	}
	if res.Note != "" {
		out["note"] = res.Note
	}
	if res.File != "" {
		out["file"] = res.File
		out["chars"] = res.Chars
		out["hint"] = "the value is too large for an answer; read the file in slices"
	}
	if res.Tab != "" {
		out["tab"] = res.Tab
	}
	if res.URL != "" {
		out["url"] = res.URL
	}
	if res.Title != "" {
		out["title"] = res.Title
	}
	if res.Snapshot != "" {
		out["snapshot"] = res.Snapshot
	}
	if len(res.Images) > 0 {
		names := make([]string, 0, len(res.Images))
		for i, img := range res.Images {
			names = append(names, fmt.Sprintf("shot %d: %d bytes %s", i+1, len(img.Data), img.MIME))
		}
		out["images"] = names
	}

	raw, err := json.Marshal(out)
	if err != nil {
		return mcp.NewToolResultErrorf("Error: encode result: %v", err)
	}
	result := mcp.NewToolResultText(string(raw))
	result.IsError = !res.OK
	for _, img := range res.Images {
		result.Content = append(result.Content,
			mcp.NewImageContent(base64Encode(img.Data), img.MIME))
	}
	return result
}

// handoverTool stops the agent and lets a person log in.
func handoverTool(b *Browser) server.ServerTool {
	tool := mcp.NewTool("browser_handover",
		mcp.WithDescription("Hand the tab to a person, or take it back. Use it when a page wants a "+
			"login, a password, a one-time code or a consent the agent must not know. With take=true the "+
			"agent loses the tab (scripts, snapshots and screenshots are refused) and the answer carries "+
			"the screen address and the snapshot of where the agent stopped; the person drives the tab "+
			"in the Browser window of the client. With take=false the answer carries a fresh snapshot of "+
			"the page the person left — read it and continue."),
		mcp.WithBoolean("take", mcp.Required(),
			mcp.Description("true: stop the agent and open the live view; false: take the tab back")),
		mcp.WithString("tab", mcp.Description("Tab to hand over (default: the current one)")),
	)

	return toolmcp.Tool(tool, func(ctx context.Context, in HandoverArgs) (*mcp.CallToolResult, error) {
		if in.Take {
			h, err := b.HandoverTake(in.Tab)
			if err != nil {
				return mcp.NewToolResultErrorFromErr("Error: handover: ", err), nil
			}
			return jsonResult(map[string]any{
				"ok":       true,
				"handover": h,
				"snapshot": h.Snapshot,
				"hint": "a person opens the Browser window of AnyText (the module screen), " +
					"logs in there and presses «Отдать»; the password never reaches the chat " +
					"and is not logged. live_url is the screen on loopback — the installation " +
					"proxies it to the client, so it is not meant to be opened directly",
			}), nil
		}
		snap, err := b.HandoverRelease()
		if err != nil {
			return mcp.NewToolResultErrorFromErr("Error: handover: ", err), nil
		}
		out := map[string]any{"ok": true, "snapshot": snap}
		if t := b.Current(); t != nil {
			out["tab"] = t.ID()
			out["url"] = t.URL()
			out["title"] = t.Title()
		}
		return jsonResult(out), nil
	})
}

// jsonResult encodes a value as one text block, the shape every other answer in
// this server has.
func jsonResult(v any) *mcp.CallToolResult {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return mcp.NewToolResultErrorf("Error: encode result: %v", err)
	}
	return mcp.NewToolResultText(string(raw))
}

func helpTool() server.ServerTool {
	tool := mcp.NewTool("browser_help",
		mcp.WithDescription("Print the scripting API of browser_exec: tabs, navigation, snapshots, selectors, "+
			"actions, waiting, and the shape of the result. Read it once per session."),
		mcp.WithString("topic", mcp.Description("Section: tabs, navigation, looking, acting, waiting, "+
			"frames, files, dialogs, network, assertions, result")),
	)
	return toolmcp.Tool(tool, func(ctx context.Context, in HelpArgs) (string, error) {
		if strings.TrimSpace(in.Topic) == "" {
			return helpDoc, nil
		}
		section, ok := helpSection(in.Topic)
		if !ok {
			return "", fmt.Errorf("no such section %q: %s", in.Topic, strings.Join(helpTopics(), ", "))
		}
		return section, nil
	})
}

// helpTopics lists the sections of the cheat sheet, so a wrong topic reports the
// real ones instead of a list somebody forgot to update.
func helpTopics() []string {
	var out []string
	for _, line := range strings.Split(helpDoc, "\n") {
		if strings.HasPrefix(line, "## ") {
			out = append(out, strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "## "))))
		}
	}
	return out
}

// helpSection cuts one "## name" block out of the cheat sheet.
func helpSection(topic string) (string, bool) {
	want := strings.ToLower(strings.TrimSpace(topic))
	parts := strings.Split(helpDoc, "\n## ")
	for _, part := range parts {
		head := part
		if i := strings.IndexByte(head, '\n'); i >= 0 {
			head = head[:i]
		}
		if strings.ToLower(strings.TrimSpace(head)) == want {
			return "## " + part, true
		}
	}
	return "", false
}

func statusTool(b *Browser, s *Session) server.ServerTool {
	tool := mcp.NewTool("browser_status",
		mcp.WithDescription("Report the browser: whether it runs, which binary, the profile, the tabs and the "+
			"JavaScript scope. Use it when a call failed for a reason that looks like a broken session."),
	)
	return toolmcp.Tool(tool, func(ctx context.Context, in StatusArgs) (Status, error) {
		st := Status{
			Running:        b.Running(),
			Version:        Version,
			Chrome:         b.ChromePath(),
			Headless:       b.Options().Headless,
			Profile:        b.Options().ProfileDir,
			Downloads:      b.Options().DownloadDir,
			DefaultTimeout: b.Options().DefaultTimeout.String(),
			IdleTimeout:    b.Options().IdleTimeout.String(),
			Tabs:           []TabInfo{},
		}
		if st.Version == "" {
			st.Version = "dev"
		}
		if b.Running() {
			st.UptimeSec = int64(time.Since(b.StartedAt()).Seconds())
			st.IdleSec = int64(b.IdleFor().Seconds())
			st.RestoredTabs = b.RestoredTabs()
			for _, t := range b.Tabs() {
				st.Tabs = append(st.Tabs, TabInfo{ID: t.ID(), URL: t.CachedURL(), Title: t.CachedTitle()})
			}
		}
		if err := b.LastError(); err != nil {
			st.LastError = err.Error()
		}
		if product := b.Version(); product != "" {
			st.Chrome = fmt.Sprintf("%s (%s)", st.Chrome, product)
		}
		st.Handover = b.HandoverInfo()
		if st.Handover != nil {
			st.HandoverIdleSec = int64(b.ScreenIdle(st.Handover).Seconds())
			st.HandoverTimeout = b.HandoverTimeout().String()
		}
		return st, nil
	})
}

func restartTool(b *Browser, s *Session) server.ServerTool {
	tool := mcp.NewTool("browser_restart",
		mcp.WithDescription("Restart Chromium and reset the JavaScript scope. Tabs are lost; the profile — "+
			"cookies and logins — stays, unless fresh_profile is set."),
		mcp.WithBoolean("fresh_profile", mcp.Description("Also throw the profile away: cookies, storage, logins")),
	)
	return toolmcp.Tool(tool, func(ctx context.Context, in RestartArgs) (map[string]any, error) {
		if h := b.HandoverInfo(); h != nil {
			return nil, fmt.Errorf("refusing to restart while a person drives tab %s: "+
				"call browser_handover with take=false first", h.TabID)
		}
		b.Stop()
		if in.FreshProfile {
			if err := removeProfile(b.Options().ProfileDir); err != nil {
				return nil, err
			}
		}
		if err := b.Start(); err != nil {
			return nil, err
		}
		s.Reset()
		return map[string]any{"ok": true, "chrome": b.ChromePath(), "profile": b.Options().ProfileDir}, nil
	})
}

func resetTool(s *Session) server.ServerTool {
	tool := mcp.NewTool("js_reset",
		mcp.WithDescription("Forget the JavaScript scope: variables and helper state go, the browser, its tabs "+
			"and their refs stay. Use it when the scope is cluttered or a variable shadows a name."),
	)
	return toolmcp.Tool(tool, func(ctx context.Context, in ResetArgs) (map[string]any, error) {
		s.Reset()
		return map[string]any{"ok": true, "note": "javascript scope reset; tabs and refs kept"}, nil
	})
}

// APIText is the cheat sheet, served as a resource as well as by browser_help.
func APIText() string { return helpDoc }

// APIDescription is the resource description.
func APIDescription() string {
	return "browser_exec scripting API: tabs, navigation, snapshot, selectors, actions, waiting"
}
