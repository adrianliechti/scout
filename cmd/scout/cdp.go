package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/cdp"
)

const cdpAddress = "127.0.0.1:9222"

// cdpCommand serves scout over the Chrome DevTools Protocol, so that
// Puppeteer (puppeteer.connect), Playwright (chromium.connectOverCDP),
// chromedp and other CDP clients can drive it. Clients discover the browser
// endpoint at http://127.0.0.1:9222/json/version.
func cdpCommand(fs *flag.FlagSet, o *options) runFunc {
	o.viewport = sizeFlag{1920, 1080}
	sf := newServerFlags(fs, 10*time.Second)
	return func(ctx context.Context, args []string, _ io.Writer) error {
		bo, err := o.browser(ctx)
		if err != nil {
			return err
		}
		bo.ScriptTimeout = sf.scriptTimeout
		b := browser.New(bo)
		defer b.Close()
		srv := cdp.NewServer(b, cdp.Options{AllowOrigins: sf.origins, AllowHosts: sf.hosts, Logger: bo.Logger, Trace: sf.tracer()})
		ln, err := listen(bo.Logger, args, cdpAddress)
		if err != nil {
			return err
		}
		// Same line Chrome prints, which some launchers parse.
		fmt.Fprintf(os.Stderr, "DevTools listening on ws://%s/devtools/browser/%s\n", ln.Addr(), srv.BrowserID())
		return srv.Serve(ctx, ln)
	}
}

// serverFlags are the flags that cdp and driver share.
type serverFlags struct {
	origins, hosts listFlag
	scriptTimeout  time.Duration
	trace          bool
}

func newServerFlags(fs *flag.FlagSet, scriptTimeout time.Duration) *serverFlags {
	f := &serverFlags{}
	fs.Var(&f.hosts, "allow-host", "accept this `name` as the Host header, besides localhost and IPs; repeatable")
	fs.Var(&f.origins, "allow-origin", "accept clients that are web pages of this `origin` (* for any); repeatable")
	fs.DurationVar(&f.scriptTimeout, "script-timeout", scriptTimeout, "stop a script task after this `time`")
	fs.BoolVar(&f.trace, "trace", false, "print the messages on stderr")
	return f
}

// tracer returns what prints the messages, nil without -trace.
func (f *serverFlags) tracer() func(dir string, msg []byte) {
	if !f.trace {
		return nil
	}
	var mu sync.Mutex
	return func(dir string, msg []byte) {
		mu.Lock()
		defer mu.Unlock()
		if len(msg) > 2000 {
			msg = append(msg[:2000:2000], "…"...)
		}
		fmt.Fprintf(os.Stderr, "%s %s %s\n", time.Now().Format("15:04:05.000"), dir, msg)
	}
}
