package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/cdp"
)

// runCDP serves scout over the Chrome DevTools Protocol, so that Puppeteer
// (puppeteer.connect), Playwright (chromium.connectOverCDP), chromedp and
// other CDP clients can drive it. Clients discover the browser endpoint at
// http://127.0.0.1:9222/json/version.
func runCDP(args []string) {
	fs := flag.NewFlagSet("scout cdp", flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: scout cdp [flags]\n\nServes the Chrome DevTools Protocol (Puppeteer, Playwright connectOverCDP, chromedp).\n\nflags:")
		fs.PrintDefaults()
	}
	addr := fs.String("addr", "127.0.0.1:9222", "listen address (host:port)")
	config := fs.String("config", "", configHelp)
	ua := fs.String("user-agent", "", "user agent (default: scout.UserAgent, Chrome on macOS)")
	tz := fs.String("timezone", "", "time zone, an IANA name such as Europe/Zurich (default: the system's)")
	media := fs.Bool("media", false, "play audio and video, of the types Chrome plays: media load, and canPlayType and MediaSource answer as Chrome's (default: no media)")
	viewport := fs.String("viewport", "1920x1080", "viewport size WxH")
	dark := fs.Bool("dark", false, "prefer the dark color scheme (prefers-color-scheme: dark): pages that support it render dark")
	navTimeout := fs.Duration("nav-timeout", 30*time.Second, "navigation and request timeout")
	scriptTimeout := fs.Duration("script-timeout", 10*time.Second, "max run time of one script task")
	logLevel := fs.String("log", "warn", "log level: debug, info, warn, error")
	trace := fs.Bool("trace", false, "print every CDP message to stderr")
	var origins, hosts listFlag
	fs.Var(&origins, "allow-origin", "allow WebSocket connections with this Origin header (repeatable, * for any)")
	fs.Var(&hosts, "allow-host", "accept this Host header in addition to IPs and localhost (repeatable)")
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
		ScriptTimeout:     *scriptTimeout,
		ViewportWidth:     w,
		ViewportHeight:    h,
		PrefersDark:       *dark,
		Logger:            logger,
	}.WithMedia(*media))
	defer b.Close()
	copts := cdp.Options{AllowOrigins: origins, AllowHosts: hosts, Logger: logger}
	if *trace {
		var mu sync.Mutex
		copts.Trace = func(dir string, msg []byte) {
			mu.Lock()
			defer mu.Unlock()
			if len(msg) > 2000 {
				msg = append(msg[:2000:2000], "…"...)
			}
			fmt.Fprintf(os.Stderr, "%s %s %s\n", time.Now().Format("15:04:05.000"), dir, msg)
		}
	}
	srv := cdp.NewServer(b, copts)

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fatalf("%v", err)
	}
	warnPublic(logger, *addr)
	// Same line Chrome prints, which some launchers parse.
	fmt.Fprintf(os.Stderr, "DevTools listening on ws://%s/devtools/browser/%s\n", ln.Addr(), srv.BrowserID())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := srv.Serve(ctx, ln); err != nil {
		fatalf("%v", err)
	}
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(level)); err != nil {
		fatalf("bad -log: %v", err)
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
}

// warnPublic warns when a server listens beyond the loopback interface.
func warnPublic(logger *slog.Logger, addr string) {
	host, _, _ := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		logger.Warn("listening on a non-loopback address: anyone who can reach it can control the browser", "addr", addr)
	}
}
