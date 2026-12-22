package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/webdriver"
)

// runDriver serves scout over WebDriver: the classic HTTP protocol
// (Selenium, WebdriverIO, Nightwatch: like chromedriver or geckodriver) and
// WebDriver BiDi on the same port.
func runDriver(args []string) {
	fs := flag.NewFlagSet("scout driver", flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, `usage: scout driver [flags]

Serves WebDriver: the classic HTTP protocol and WebDriver BiDi on one port.
Every session gets its own browser.

  Selenium (Python):  webdriver.Remote("http://127.0.0.1:4444", options=ChromeOptions())
  WebdriverIO:        remote({hostname: "127.0.0.1", port: 4444, capabilities: {browserName: "chrome"}})
  Puppeteer:          puppeteer.connect({browserWSEndpoint: "ws://127.0.0.1:4444/session",
                                         protocol: "webDriverBiDi"})

A classic session asking for webSocketUrl: true gets a BiDi WebSocket
(ws://host:port/session/<id>) next to its HTTP endpoints; BiDi-only clients
open ws://host:port/session and send session.new.

flags:`)
		fs.PrintDefaults()
	}
	addr := fs.String("addr", "127.0.0.1:4444", "listen address (host:port)")
	port := fs.Int("port", 0, "listen on this port of the -addr host (chromedriver's flag)")
	urlBase := fs.String("url-base", "", "path prefix of every endpoint, e.g. /wd/hub")
	maxSessions := fs.Int("max-sessions", 0, "maximum number of concurrent sessions (0: no limit)")
	config := fs.String("config", "", configHelp)
	ua := fs.String("user-agent", "", "default user agent (default: scout.UserAgent, Chrome on macOS)")
	tz := fs.String("timezone", "", "time zone, an IANA name such as Europe/Zurich (default: the system's)")
	viewport := fs.String("viewport", "1920x1080", "default viewport (window) size WxH")
	dark := fs.Bool("dark", false, "prefer the dark color scheme (prefers-color-scheme: dark): pages that support it render dark")
	navTimeout := fs.Duration("nav-timeout", 60*time.Second, "network timeout of a request")
	scriptTimeout := fs.Duration("script-timeout", 30*time.Second, "max run time of one synchronous script task")
	logLevel := fs.String("log", "warn", "log level: debug, info, warn, error")
	trace := fs.Bool("trace", false, "print every WebDriver BiDi message to stderr")
	var origins, hosts listFlag
	fs.Var(&origins, "allow-origin", "accept requests with this Origin header (repeatable, * for any)")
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
	if *port > 0 {
		host, _, err := net.SplitHostPort(*addr)
		if err != nil {
			fatalf("bad -addr: %v", err)
		}
		*addr = net.JoinHostPort(host, strconv.Itoa(*port))
	}
	var traceFn func(string, []byte)
	if *trace {
		var mu sync.Mutex
		traceFn = func(dir string, msg []byte) {
			mu.Lock()
			defer mu.Unlock()
			if len(msg) > 2000 {
				msg = append(msg[:2000:2000], "…"...)
			}
			fmt.Fprintf(os.Stderr, "%s %s %s\n", time.Now().Format("15:04:05.000"), dir, msg)
		}
	}
	srv := webdriver.NewServer(webdriver.Options{
		Browser: browser.Options{
			UserAgent:         *ua,
			ContentBlocker:    serverBlocker(*config),
			TimeZone:          *tz,
			NavigationTimeout: *navTimeout,
			ScriptTimeout:     *scriptTimeout,
			ViewportWidth:     w,
			ViewportHeight:    h,
			PrefersDark:       *dark,
			Logger:            logger,
		},
		URLBase:      *urlBase,
		MaxSessions:  *maxSessions,
		AllowOrigins: origins,
		AllowHosts:   hosts,
		Logger:       logger,
		Trace:        traceFn,
	})
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fatalf("%v", err)
	}
	warnPublic(logger, *addr)
	fmt.Fprintf(os.Stderr, "scout WebDriver server on http://%s%s\n", ln.Addr(), *urlBase)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := srv.Serve(ctx, ln); err != nil {
		fatalf("%v", err)
	}
}
