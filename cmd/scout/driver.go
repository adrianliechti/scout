package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/adrianliechti/scout/webdriver"
)

const driverAddress = "127.0.0.1:4444"

// driverCommand serves scout over WebDriver: the classic HTTP protocol
// (Selenium, WebdriverIO, Nightwatch: like chromedriver or geckodriver) and
// WebDriver BiDi on the same port. A classic session asking for
// webSocketUrl: true gets a BiDi WebSocket (ws://host:port/session/<id>)
// next to its HTTP endpoints; BiDi-only clients open ws://host:port/session
// and send session.new.
func driverCommand(fs *flag.FlagSet, o *options) runFunc {
	o.viewport, o.timeout = sizeFlag{1920, 1080}, 60*time.Second
	sf := newServerFlags(fs, 30*time.Second)
	maxSessions := fs.Int("max-sessions", 0, "allow at most this `number` of sessions at a time")
	urlBase := fs.String("url-base", "", "`path` in front of every endpoint, such as /wd/hub")
	return func(ctx context.Context, args []string, _ io.Writer) error {
		bo, err := o.browser(ctx)
		if err != nil {
			return err
		}
		bo.ScriptTimeout = sf.scriptTimeout
		srv := webdriver.NewServer(webdriver.Options{
			Browser:      bo,
			URLBase:      *urlBase,
			MaxSessions:  *maxSessions,
			AllowOrigins: sf.origins,
			AllowHosts:   sf.hosts,
			Logger:       bo.Logger,
			Trace:        sf.tracer(),
		})
		ln, err := listen(bo.Logger, args, driverAddress)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "scout WebDriver server on http://%s%s\n", ln.Addr(), *urlBase)
		return srv.Serve(ctx, ln)
	}
}
