// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"os"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// Config is everything the server needs to run.
type Config struct {
	Options Options
	// HTTPAddr switches from stdio to Streamable HTTP, e.g. "127.0.0.1:7790".
	HTTPAddr string
	// ModuleAddr runs the binary as an AnyText module: the screen for a person
	// and the MCP endpoint on one address, which the installation proxies.
	ModuleAddr string
	// Version is reported to the client.
	Version string
}

// Run builds the server, starts nothing yet — Chromium comes up on the first
// call that needs it — and serves until the context is cancelled. The browser
// is a child of this process: it dies with it and there is no second service to
// install.
func Run(ctx context.Context, cfg Config) error {
	version := cfg.Version
	if version == "" {
		version = Version
	}

	b := New(cfg.Options)
	defer b.Stop()

	s := NewSession(b)
	srv := newMCPServer(b, s, version)
	go b.watchIdle(ctx)

	srv.AddResource(
		mcp.NewResource("browser://api", "browser_exec scripting API",
			mcp.WithMIMEType("text/markdown"),
			mcp.WithResourceDescription(APIDescription())),
		func(ctx context.Context, req mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
			return []mcp.ResourceContents{
				mcp.TextResourceContents{
					URI:      "browser://api",
					MIMEType: "text/markdown",
					Text:     helpDoc,
				},
			}, nil
		},
	)

	if cfg.ModuleAddr != "" {
		// Module mode: one process answers the screen, its API and MCP. The
		// installation proxies /api/module/browser/ here and registers /mcp as a
		// remote server, so nothing is started twice.
		ms, err := b.UseScreen(cfg.ModuleAddr)
		if err != nil {
			return err
		}
		ms.MountMCP(server.NewStreamableHTTPServer(srv))
		log.Printf("browser-mcp %s: module on %s (screen %s, mcp %s/mcp), headless %v, profile %q",
			version, ms.url(), ms.url(), ms.url(), cfg.Options.Headless, cfg.Options.ProfileDir)
		select {
		case <-ctx.Done():
			b.Stop()
			return nil
		}
	}

	if cfg.HTTPAddr != "" {
		log.Printf("browser-mcp %s: streamable http on %s, chrome %q, headless %v, profile %q",
			version, cfg.HTTPAddr, b.ChromePath(), cfg.Options.Headless, cfg.Options.ProfileDir)
		return server.NewStreamableHTTPServer(srv).Start(cfg.HTTPAddr)
	}

	log.Printf("browser-mcp %s: stdio, headless %v, profile %q", version, cfg.Options.Headless, cfg.Options.ProfileDir)
	return server.ServeStdio(srv)
}

// newMCPServer builds the server with its tools and its resource. It is separate
// from Run so module mode and tests can mount the same server themselves.
func newMCPServer(b *Browser, s *Session, version string) *server.MCPServer {
	if version == "" {
		version = Version
	}
	srv := server.NewMCPServer("browser-mcp", version,
		server.WithToolCapabilities(true),
		server.WithResourceCapabilities(true, false),
		server.WithRecovery(),
	)
	for _, tool := range Tools(b, s) {
		srv.AddTool(tool.Tool, tool.Handler)
	}
	srv.AddResource(
		mcp.NewResource("browser://api", "browser_exec scripting API",
			mcp.WithMIMEType("text/markdown"),
			mcp.WithResourceDescription(APIDescription())),
		func(ctx context.Context, req mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
			return []mcp.ResourceContents{
				mcp.TextResourceContents{
					URI:      "browser://api",
					MIMEType: "text/markdown",
					Text:     helpDoc,
				},
			}, nil
		},
	)
	return srv
}

func base64Encode(data []byte) string {
	return base64.StdEncoding.EncodeToString(data)
}

// removeProfile deletes the profile directory. It is only ever the profile the
// server owns: browser_restart with fresh_profile is the one destructive action
// in the tool set, and it touches nothing else.
func removeProfile(dir string) error {
	if dir == "" {
		return fmt.Errorf("profile directory is empty")
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove profile %s: %w", dir, err)
	}
	return nil
}
