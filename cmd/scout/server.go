package main

import (
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/go-cli"
)

func addrFlag(addr string) cli.StringFlag {
	return cli.StringFlag{Name: "addr", Value: addr, Usage: "listen on `HOST:PORT`"}
}

func navTimeoutFlag(timeout time.Duration) cli.DurationFlag {
	return cli.DurationFlag{Name: "nav-timeout", Value: timeout, Usage: "navigation and request timeout"}
}

// CDP and WebDriver share the same browser defaults and access controls,
// but have different timeouts and listen addresses.
func automationFlags(addr string, nav, script time.Duration) []cli.Flag {
	viewport := viewportFlag
	viewport.Value = viewportSize{1920, 1080}
	return []cli.Flag{
		addrFlag(addr), viewport, darkFlag, logFlag("warn"), navTimeoutFlag(nav),
		cli.DurationFlag{Name: "script-timeout", Value: script, Usage: "maximum run time of one synchronous script task"},
		cli.BoolFlag{Name: "trace", Usage: "print every WebSocket message to stderr"},
		cli.StringSliceFlag{Name: "allow-origin", Usage: "accept this Origin header (repeatable, * for any)"},
		cli.StringSliceFlag{Name: "allow-host", Usage: "accept this Host header in addition to IPs and localhost (repeatable)"},
	}
}

// go-cli splits repeated and comma-separated flags. Ignore whitespace and
// empty entries as well, including an entirely empty allow list.
func listValues(cmd *cli.Command, name string) []string {
	var values []string
	for _, value := range cmd.StringSlice(name) {
		if value = strings.TrimSpace(value); value != "" {
			values = append(values, value)
		}
	}
	return values
}

func protocolTrace(cmd *cli.Command) func(string, []byte) {
	if !cmd.Bool("trace") {
		return nil
	}
	var mu sync.Mutex
	return func(dir string, msg []byte) {
		mu.Lock()
		defer mu.Unlock()
		if len(msg) > 2000 {
			msg = append(msg[:2000:2000], "…"...)
		}
		fmt.Fprintf(cmd.ErrWriter, "%s %s %s\n", time.Now().Format("15:04:05.000"), dir, msg)
	}
}

// warnPublic warns when a server listens beyond the loopback interface.
func warnPublic(logger *slog.Logger, addr string) {
	host, _, _ := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		logger.Warn("listening on a non-loopback address: anyone who can reach it can control the browser", "addr", addr)
	}
}
