// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// browser-mcp gives a model hands in a browser: one long-lived Chromium, a
// persistent JavaScript scope over it, and a single tool — browser_exec — that
// runs a whole multi-step scenario in one call.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/kirill-scherba/browser-mcp/browser"
)

func main() {
	def := browser.DefaultOptions()

	chromePath := flag.String("chrome", "", "path to a Chromium-based browser (default: find one; env BROWSER_MCP_CHROME)")
	headless := flag.Bool("headless", envBool("BROWSER_MCP_HEADLESS", def.Headless), "run without a window")
	profile := flag.String("profile", def.ProfileDir, "profile directory: cookies and logins live here")
	downloads := flag.String("downloads", def.DownloadDir, "download directory")
	windowSize := flag.String("window-size", def.WindowSize, "window size, WIDTH,HEIGHT")
	userAgent := flag.String("user-agent", os.Getenv("BROWSER_MCP_USER_AGENT"),
		"user agent to send (default: a normal Chrome user agent when headless)")
	timeout := flag.Duration("timeout", def.DefaultTimeout, "timeout of one browser operation")
	readyTimeout := flag.Duration("ready-timeout", def.ReadyTimeout,
		"how long a navigation waits for the page to become readable")
	idleTimeout := flag.Duration("idle-timeout", def.IdleTimeout,
		"stop Chromium after this much silence (0 keeps it running)")
	handoverTimeout := flag.Duration("handover-timeout", def.HandoverTimeout,
		"release a handover nobody touched for this long (0 keeps it)")
	liveAddr := flag.String("live-addr", def.LiveAddr,
		"where the live view listens while a person drives a tab (empty disables it)")
	httpAddr := flag.String("http", "", "serve Streamable HTTP on this address instead of stdio, e.g. 127.0.0.1:7790")
	moduleAddr := flag.String("addr", "", "run as an AnyText module on this address: screen, API and MCP in one process")
	showVersion := flag.Bool("version", false, "print the version and exit")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: browser-mcp [options]\n\n")
		fmt.Fprintf(os.Stderr, "MCP server that drives one Chromium and runs JavaScript in a persistent scope.\n")
		fmt.Fprintf(os.Stderr, "By default it speaks JSON-RPC over stdin/stdout; --http switches to Streamable HTTP.\n\n")
		fmt.Fprintf(os.Stderr, "Options:\n")
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nEnvironment:\n")
		fmt.Fprintf(os.Stderr, "  BROWSER_MCP_CHROME     browser binary (same as --chrome)\n")
		fmt.Fprintf(os.Stderr, "  BROWSER_MCP_HEADLESS   1 or 0 (same as --headless)\n")
		fmt.Fprintf(os.Stderr, "  BROWSER_MCP_USER_AGENT user agent (same as --user-agent)\n")
		fmt.Fprintf(os.Stderr, "\nThe live view binds to loopback: forward it over ssh to open it elsewhere.\n")
	}

	flag.Parse()
	if *showVersion {
		fmt.Println(browser.Version)
		return
	}

	opts := browser.Options{
		ChromePath:      *chromePath,
		Headless:        *headless,
		ProfileDir:      *profile,
		DownloadDir:     *downloads,
		WindowSize:      *windowSize,
		UserAgent:       *userAgent,
		DefaultTimeout:  *timeout,
		ReadyTimeout:    *readyTimeout,
		IdleTimeout:     *idleTimeout,
		HandoverTimeout: *handoverTimeout,
		LiveAddr:        *liveAddr,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := browser.Config{
		Options:    opts,
		HTTPAddr:   *httpAddr,
		ModuleAddr: *moduleAddr,
		Version:    browser.Version,
	}
	if cfg.ModuleAddr != "" {
		// The module registry passes the address; the screen must use it, not a
		// random port, or the installation would proxy into nothing.
		opts.LiveAddr = cfg.ModuleAddr
		cfg.Options = opts
	}
	if err := browser.Run(ctx, cfg); err != nil {
		fmt.Fprintf(os.Stderr, "browser-mcp: %v\n", err)
		os.Exit(1)
	}
}

// envBool reads a boolean environment variable, falling back to def.
func envBool(name string, def bool) bool {
	v := os.Getenv(name)
	switch v {
	case "":
		return def
	case "1", "true", "TRUE", "yes", "on":
		return true
	case "0", "false", "FALSE", "no", "off":
		return false
	}
	return def
}
