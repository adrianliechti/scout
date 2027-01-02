package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/engine"
	"github.com/adrianliechti/scout/proxy"
)

// runProxy serves an HTTP proxy that isolates the browsers set up with it
// from the web: pages load and run in scout, and the browsers get their
// pixels.
func runProxy(args []string) {
	fs := flag.NewFlagSet("scout proxy", flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, `usage: scout proxy [flags]

An HTTP proxy for a browser that isolates it from the web: scout loads and
runs the pages, and the browser only shows their picture. The browser has to
trust the proxy's CA, which is made on the first run.

flags:`)
		fs.PrintDefaults()
	}
	addr := fs.String("addr", "127.0.0.1:3128", "listen address (host:port)")
	dir := fs.String("dir", "", "directory of the CA and the users' profiles (default: Scout/Proxy in the user's configuration directory)")
	allowCopy := fs.Bool("allow-copy", false, "what users copy in pages goes to their computer's clipboard, as text")
	allowPaste := fs.Bool("allow-paste", false, "users can paste text of their computer's clipboard into pages")
	allowLocal := fs.Bool("allow-local", false, "pages can connect to this computer (loopback and link-local addresses)")
	idle := fs.Duration("idle", 24*time.Hour, "end a user's session, and its session cookies, after this time without a page")
	expire := fs.Duration("expire", 30*24*time.Hour, "remove the profile of a browser that was not used for this time")
	config := fs.String("config", "", configHelp)
	ua := fs.String("user-agent", "", "user agent (default: Scout's own, for the system of the user's browser)")
	tz := fs.String("timezone", "", "time zone, an IANA name such as Europe/Zurich (default: that of the user's browser)")
	systemFonts := fs.Bool("system-fonts", false, "set text in the fonts installed on this computer")
	navTimeout := fs.Duration("nav-timeout", 30*time.Second, "navigation and request timeout")
	logLevel := fs.String("log", "warn", "log level: debug, info, warn, error")
	_ = fs.Parse(args)
	if err := browser.CheckTimeZone(*tz); err != nil {
		fatalf("bad -timezone: %v", err)
	}
	if *dir == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			fatalf("%v (set -dir)", err)
		}
		*dir = filepath.Join(config, "Scout", "Proxy")
	}

	logger := newLogger(*logLevel)
	s, err := proxy.New(proxy.Options{
		Dir: *dir,
		Browser: browser.Options{
			UserAgent:         *ua,
			ContentBlocker:    serverBlocker(*config),
			TimeZone:          *tz,
			SystemFonts:       *systemFonts,
			NavigationTimeout: *navTimeout,
			Logger:            logger,
		},
		Copy: *allowCopy, Paste: *allowPaste, Local: *allowLocal,
		Idle: *idle, Expire: *expire,
		Logger: logger,
	})
	if err != nil {
		fatalf("%v", err)
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fatalf("%v", err)
	}
	if host, _, _ := net.SplitHostPort(*addr); host != "localhost" && !net.ParseIP(host).IsLoopback() {
		logger.Warn("listening on a non-loopback address: anyone who can reach it can browse from here", "addr", *addr)
	}
	fmt.Fprintf(os.Stderr, "scout proxy on http://%s\nCA to trust: %s\nSHA-256: %s\n", ln.Addr(), filepath.Join(*dir, "ca.pem"), s.Fingerprint())

	engine.ManageMemory()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err = s.Serve(ctx, ln)
	s.Close() // (writes the profiles)
	if err != nil {
		fatalf("%v", err)
	}
}
