package main

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/adrianliechti/go-cli"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/cdp"
)

func cdpCommand() *cli.Command {
	return &cli.Command{
		Name:         "cdp",
		Category:     "Servers",
		Usage:        "Serve the Chrome DevTools Protocol on 127.0.0.1:9222",
		Description:  "Connect with Puppeteer, Playwright (connectOverCDP) or chromedp. Clients discover the browser endpoint at /json/version.",
		ValidateArgs: cli.ExactArgs(0),
		Flags:        append(automationFlags("127.0.0.1:9222", 30*time.Second, 10*time.Second), mediaFlag),
		Action:       runCDP,
	}
}

func runCDP(ctx context.Context, cmd *cli.Command) error {
	opts, err := browserOptions(ctx, cmd)
	if err != nil {
		return err
	}
	b := browser.New(opts)
	defer b.Close()
	srv := cdp.NewServer(b, cdp.Options{
		AllowOrigins: listValues(cmd, "allow-origin"),
		AllowHosts:   listValues(cmd, "allow-host"),
		Logger:       opts.Logger,
		Trace:        protocolTrace(cmd),
	})

	addr := cmd.String("addr")
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	warnPublic(opts.Logger, addr)
	// Same line Chrome prints, which some launchers parse.
	fmt.Fprintf(cmd.ErrWriter, "DevTools listening on ws://%s/devtools/browser/%s\n", ln.Addr(), srv.BrowserID())
	return srv.Serve(ctx, ln)
}
