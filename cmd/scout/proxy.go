package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/adrianliechti/go-cli"

	"github.com/adrianliechti/scout/internal/engine"
	"github.com/adrianliechti/scout/proxy"
)

func proxyCommand() *cli.Command {
	return &cli.Command{
		Name:         "proxy",
		Category:     "Servers",
		Usage:        "Isolate a browser from the web with an HTTP proxy on 127.0.0.1:3128",
		Description:  "Scout loads and runs the pages. The browser only shows their picture. It must trust the proxy's CA, which Scout creates on the first run.",
		ValidateArgs: cli.ExactArgs(0),
		Flags: []cli.Flag{
			addrFlag("127.0.0.1:3128"), systemFontsFlag, navTimeoutFlag(30 * time.Second), logFlag("warn"),
			cli.StringFlag{Name: "dir", Usage: "directory for the CA and user profiles", DefaultText: "Scout/Proxy in the user's configuration directory"},
			cli.BoolFlag{Name: "allow-copy", Usage: "copy text from pages to the user's clipboard"},
			cli.BoolFlag{Name: "allow-paste", Usage: "let users paste text from their clipboard into pages"},
			cli.BoolFlag{Name: "allow-local", Usage: "let pages connect to loopback and link-local addresses"},
			cli.DurationFlag{Name: "idle", Value: 24 * time.Hour, Usage: "end a session and its session cookies after this time without a page"},
			cli.DurationFlag{Name: "expire", Value: 30 * 24 * time.Hour, Usage: "remove a profile after this time without use"},
		},
		Action: runProxy,
	}
}

func runProxy(ctx context.Context, cmd *cli.Command) error {
	opts, err := browserOptions(ctx, cmd)
	if err != nil {
		return err
	}
	dir := cmd.String("dir")
	if dir == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return fmt.Errorf("%w (set --dir)", err)
		}
		dir = filepath.Join(config, "Scout", "Proxy")
	}

	s, err := proxy.New(proxy.Options{
		Dir:     dir,
		Browser: opts,
		Copy:    cmd.Bool("allow-copy"),
		Paste:   cmd.Bool("allow-paste"),
		Local:   cmd.Bool("allow-local"),
		Idle:    cmd.Duration("idle"),
		Expire:  cmd.Duration("expire"),
		Logger:  opts.Logger,
	})
	if err != nil {
		return err
	}
	defer s.Close() // writes the profiles
	addr := cmd.String("addr")
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	if host, _, _ := net.SplitHostPort(addr); host != "localhost" && !net.ParseIP(host).IsLoopback() {
		opts.Logger.Warn("listening on a non-loopback address: anyone who can reach it can browse from here", "addr", addr)
	}
	fmt.Fprintf(cmd.ErrWriter, "scout proxy on http://%s\nCA to trust: %s\nSHA-256: %s\n", ln.Addr(), filepath.Join(dir, "ca.pem"), s.Fingerprint())

	engine.ManageMemory()
	return s.Serve(ctx, ln)
}
