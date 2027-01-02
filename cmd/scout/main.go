// Command scout reads web pages from the shell and serves a headless
// browser to automation clients.
package main

import (
	"context"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/adrianliechti/go-cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := command().Run(ctx, os.Args); err != nil {
		cli.Fatal(err)
	}
}

func command() cli.Command {
	var version string
	if info, ok := debug.ReadBuildInfo(); ok {
		version = info.Main.Version
	}
	return cli.Command{
		Name:    "scout",
		Version: version,
		Usage:   "Read web pages and serve a headless browser",
		Description: `PAGE can be a URL, a local HTML, PDF or Office file, or - for stdin. Scout adds https:// to URLs without a scheme.

  scout md example.com
  scout eval https://example.com 'document.title'
  scout screenshot --full -o page.png example.com
  curl -s https://example.com | scout text -`,
		Suggest:               true,
		EnableShellCompletion: true,
		Flags: []cli.Flag{
			cli.StringFlag{Name: "config", Usage: "load content blocking from a Scout settings `FILE`"},
			cli.StringFlag{Name: "user-agent", Usage: "override Scout's user agent"},
			cli.StringFlag{Name: "timezone", Usage: "set the IANA time `ZONE`, e.g. Europe/Zurich"},
		},
		Commands: append(pageCommands(), cdpCommand(), driverCommand(), mcpCommand(), proxyCommand()),
	}
}
