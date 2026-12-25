package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/settings"
)

// options are the flags that commands share.
type options struct {
	// of all commands
	config, userAgent, timeZone string
	viewport                    sizeFlag
	log                         slog.Level
	dark, media, systemFonts    bool
	timeout                     time.Duration
	// of those that read a page
	wait       waitFlag
	noJS, note bool
}

func defaultOptions() *options {
	return &options{viewport: sizeFlag{1440, 900}, log: slog.LevelError, timeout: 30 * time.Second, wait: waitFlag{until: "dcl"}}
}

func (o *options) browserFlags(fs *flag.FlagSet) {
	fs.StringVar(&o.config, "config", "", "block content as this settings.json `file` of Scout says")
	fs.BoolVar(&o.dark, "dark", false, "prefer dark colors")
	fs.TextVar(&o.log, "log", o.log, "log this `level` and above to stderr: debug, info, warn, error")
	fs.BoolVar(&o.media, "media", false, "play audio and video, as Chrome does")
	fs.BoolVar(&o.systemFonts, "system-fonts", false, "use the fonts installed on this computer")
	fs.DurationVar(&o.timeout, "timeout", o.timeout, "give up on a page after this `time`")
	fs.StringVar(&o.timeZone, "timezone", "", "time `zone`, such as Europe/Zurich (default the system's)")
	fs.StringVar(&o.userAgent, "user-agent", "", "send this `string` as the user agent (default Chrome's on macOS)")
	fs.Var(&o.viewport, "viewport", "`size` of the window")
}

func (o *options) pageFlags(fs *flag.FlagSet) {
	fs.BoolVar(&o.noJS, "no-js", false, "do not run the page's scripts (fastest)")
	fs.BoolVar(&o.note, "v", false, "tell what happens (navigation, dialogs, errors) on stderr")
	fs.Var(&o.wait, "wait", "wait for this `event`: dcl (DOMContentLoaded), load, idle (the network too),\n"+strings.Repeat(" ", 25)+
		"a time such as 2s, or an element (CSS selector); repeatable")
}

// check returns what is wrong with the options, if anything.
func (o *options) check() error {
	if err := browser.CheckTimeZone(o.timeZone); err != nil {
		return usageError(fmt.Sprintf("bad -timezone: %v", err))
	}
	return nil
}

// browser returns the options of the browser.
func (o *options) browser(ctx context.Context) (browser.Options, error) {
	blocker, err := loadBlocker(ctx, o.config)
	if err != nil {
		return browser.Options{}, fmt.Errorf("-config: %w", err)
	}
	return browser.Options{
		ContentBlocker:    blocker,
		UserAgent:         o.userAgent,
		TimeZone:          o.timeZone,
		NavigationTimeout: o.timeout,
		ViewportWidth:     o.viewport.w,
		ViewportHeight:    o.viewport.h,
		PrefersDark:       o.dark,
		SystemFonts:       o.systemFonts,
		Logger:            slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: o.log})),
	}.WithMedia(o.media), nil
}

// loadBlocker returns the content blocker that the settings file at path
// asks for, nil if none.
func loadBlocker(ctx context.Context, path string) (*browser.ContentBlocker, error) {
	if path == "" {
		return nil, nil
	}
	s, err := settings.Read(path)
	if err != nil {
		return nil, err
	}
	lists, err := s.Privacy.Lists(ctx, settings.IfExpired)
	if err != nil || len(lists.Text) == 0 && !s.Privacy.CookieConsent {
		return nil, err
	}
	b := new(browser.ContentBlocker)
	b.SetLists(lists.Text...)
	b.SetCookieConsent(s.Privacy.CookieConsent)
	return b, nil
}

// waitFlag says when a page is ready to be read.
type waitFlag struct {
	until    string // dcl, load or idle
	time     time.Duration
	selector string
}

func (w *waitFlag) String() string { return w.until }

func (w *waitFlag) Set(v string) error {
	d, err := time.ParseDuration(v)
	switch {
	case v == "dcl" || v == "load" || v == "idle":
		w.until = v
	case err == nil && d >= 0:
		w.time = d
	case v == "" || strings.ContainsAny(v[:1], "-0123456789"): // (no selector starts so)
		return errors.New("want dcl, load, idle, a time such as 2s, or a CSS selector")
	default:
		w.selector = v
	}
	return nil
}

// sizeFlag is a size, WxH.
type sizeFlag struct{ w, h int }

func (s *sizeFlag) String() string { return fmt.Sprintf("%dx%d", s.w, s.h) }

func (s *sizeFlag) Set(v string) error {
	ws, hs, _ := strings.Cut(strings.ToLower(v), "x")
	w, err1 := strconv.Atoi(ws)
	h, err2 := strconv.Atoi(hs)
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return errors.New("want a size such as 1280x800")
	}
	*s = sizeFlag{w, h}
	return nil
}

// listFlag is a repeatable, comma-separated string flag.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }

func (l *listFlag) Set(v string) error {
	for s := range strings.SplitSeq(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			*l = append(*l, s)
		}
	}
	return nil
}

// listen listens at the address in args (a port of this computer or
// HOST:PORT), or at def, and warns if others can reach it.
func listen(log *slog.Logger, args []string, def string) (net.Listener, error) {
	addr := def
	if len(args) > 0 {
		addr = args[0]
		if _, err := strconv.ParseUint(addr, 10, 16); err == nil {
			addr = net.JoinHostPort("127.0.0.1", addr)
		}
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, usageError(fmt.Sprintf("bad address %q: want a port or HOST:PORT", addr))
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		log.Warn("listening on a non-loopback address: anyone who can reach it can control the browser", "addr", addr)
	}
	return ln, nil
}
