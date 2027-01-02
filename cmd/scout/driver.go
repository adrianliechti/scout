package main

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/adrianliechti/go-cli"

	"github.com/adrianliechti/scout/webdriver"
)

func driverCommand() *cli.Command {
	return &cli.Command{
		Name:         "driver",
		Aliases:      []string{"webdriver"},
		Category:     "Servers",
		Usage:        "Serve WebDriver classic and BiDi on 127.0.0.1:4444",
		Description:  "Every session gets its own browser. Set webSocketUrl to true for a BiDi socket alongside the HTTP endpoints. BiDi-only clients connect to /session and send session.new.",
		ValidateArgs: cli.ExactArgs(0),
		Flags: append(automationFlags("127.0.0.1:4444", 60*time.Second, 30*time.Second),
			cli.IntFlag{Name: "port", Usage: "listen on this port of the --addr host (chromedriver's flag)"},
			cli.StringFlag{Name: "url-base", Usage: "prefix every endpoint with this path, e.g. /wd/hub"},
			cli.IntFlag{Name: "max-sessions", Usage: "maximum number of concurrent sessions (0 for no limit)"},
		),
		Action: runDriver,
	}
}

func runDriver(ctx context.Context, cmd *cli.Command) error {
	opts, err := browserOptions(ctx, cmd)
	if err != nil {
		return err
	}
	addr := cmd.String("addr")
	if port := cmd.Int("port"); port > 0 {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return fmt.Errorf("bad --addr: %w", err)
		}
		addr = net.JoinHostPort(host, strconv.Itoa(port))
	}
	base := cmd.String("url-base")
	srv := webdriver.NewServer(webdriver.Options{
		Browser:      opts,
		URLBase:      base,
		MaxSessions:  cmd.Int("max-sessions"),
		AllowOrigins: listValues(cmd, "allow-origin"),
		AllowHosts:   listValues(cmd, "allow-host"),
		Logger:       opts.Logger,
		Trace:        protocolTrace(cmd),
	})
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	warnPublic(opts.Logger, addr)
	fmt.Fprintf(cmd.ErrWriter, "scout WebDriver server on http://%s%s\n", ln.Addr(), base)
	return srv.Serve(ctx, ln)
}
