package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/mcp"
)

// runMCP serves scout as a Model Context Protocol server, giving AI agents
// a headless browser through tools (browser_navigate, browser_state,
// browser_click, browser_type, …).
//
// By default it speaks MCP over stdin/stdout, for clients that launch it:
//
//	{"mcpServers": {"scout": {"command": "/path/to/scout", "args": ["mcp"]}}}
//
// With -port it serves streamable HTTP at http://127.0.0.1:PORT/mcp
// instead; every client session then gets its own tabs.
func runMCP(args []string) {
	fs := flag.NewFlagSet("scout mcp", flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: scout mcp [flags]\n\nServes Model Context Protocol tools for AI agents over stdio, or streamable HTTP with -port.\n\nflags:")
		fs.PrintDefaults()
	}
	port := fs.Int("port", 0, "serve streamable HTTP at http://HOST:PORT/mcp instead of stdio")
	host := fs.String("host", "127.0.0.1", "address to bind with -port")
	config := fs.String("config", "", configHelp)
	ua := fs.String("user-agent", "", "user agent (default: scout.UserAgent, Chrome on macOS)")
	tz := fs.String("timezone", "", "time zone, an IANA name such as Europe/Zurich (default: the system's)")
	media := fs.Bool("media", false, "play audio and video, of the types Chrome plays: media load, and canPlayType and MediaSource answer as Chrome's (default: no media)")
	viewport := fs.String("viewport", "1440x900", "viewport size WxH")
	dark := fs.Bool("dark", false, "prefer the dark color scheme (prefers-color-scheme: dark): pages that support it render dark")
	navTimeout := fs.Duration("nav-timeout", 30*time.Second, "navigation timeout")
	stateMax := fs.Int("state-max", 6000, "default character budget of browser_state")
	noEval := fs.Bool("no-eval", false, "do not offer the browser_eval (JavaScript) tool")
	logLevel := fs.String("log", "warn", "log level (logs go to stderr): debug, info, warn, error")
	var allow, block listFlag
	fs.Var(&allow, "allow-domain", "only let pages request these domains and their subdomains (repeatable, comma-separated)")
	fs.Var(&block, "block-domain", "never let pages request these domains (repeatable, comma-separated)")
	_ = fs.Parse(args)
	if err := browser.CheckTimeZone(*tz); err != nil {
		fatalf("bad -timezone: %v", err)
	}

	logger := newLogger(*logLevel)
	w, h, err := parseSize(*viewport)
	if err != nil {
		fatalf("bad -viewport: %v", err)
	}
	b := browser.New(browser.Options{
		UserAgent:         *ua,
		ContentBlocker:    serverBlocker(*config),
		TimeZone:          *tz,
		NavigationTimeout: *navTimeout,
		ViewportWidth:     w,
		ViewportHeight:    h,
		PrefersDark:       *dark,
		Logger:            logger,
	}.WithMedia(*media))
	defer b.Close()
	aopts := agent.Options{
		StateMax:       *stateMax,
		NavigationWait: *navTimeout,
		AllowedDomains: allow,
		BlockedDomains: block,
	}
	mopts := mcp.Options{DisableEval: *noEval, Logger: logger}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *port == 0 {
		sess := agent.New(b, aopts)
		defer sess.Close()
		if err := mcp.New(sess, mopts).Run(ctx, &sdk.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
			fatalf("%v", err)
		}
		return
	}

	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp.Handler(b, aopts, mopts))
	addr := net.JoinHostPort(*host, strconv.Itoa(*port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fatalf("%v", err)
	}
	warnPublic(logger, addr)
	fmt.Fprintf(os.Stderr, "scout MCP server on http://%s/mcp\n", ln.Addr())
	hs := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fatalf("%v", err)
	}
}
