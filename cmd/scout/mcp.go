package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/adrianliechti/go-cli"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/mcp"
)

func mcpCommand() *cli.Command {
	return &cli.Command{
		Name:         "mcp",
		Category:     "Servers",
		Usage:        "Serve Model Context Protocol tools for AI agents over stdio or HTTP",
		Description:  "By default Scout speaks MCP over stdin and stdout. With --port it serves streamable HTTP at /mcp and gives each client session its own tabs.",
		ValidateArgs: cli.ExactArgs(0),
		Flags: []cli.Flag{
			cli.IntFlag{Name: "port", Usage: "serve streamable HTTP at http://HOST:PORT/mcp instead of stdio"},
			cli.StringFlag{Name: "host", Value: "127.0.0.1", Usage: "address to bind with --port"},
			viewportFlag, darkFlag, mediaFlag, navTimeoutFlag(30 * time.Second), logFlag("warn"),
			cli.IntFlag{Name: "state-max", Value: 6000, Usage: "default character budget of browser_state"},
			cli.BoolFlag{Name: "no-eval", Usage: "disable the browser_eval (JavaScript) tool"},
			cli.StringSliceFlag{Name: "allow-domain", Usage: "only let pages request these domains and their subdomains (repeatable, comma-separated)"},
			cli.StringSliceFlag{Name: "block-domain", Usage: "never let pages request these domains (repeatable, comma-separated)"},
		},
		Action: runMCP,
	}
}

func runMCP(ctx context.Context, cmd *cli.Command) error {
	opts, err := browserOptions(ctx, cmd)
	if err != nil {
		return err
	}
	b := browser.New(opts)
	defer b.Close()
	aopts := agent.Options{
		StateMax:       cmd.Int("state-max"),
		NavigationWait: opts.NavigationTimeout,
		AllowedDomains: listValues(cmd, "allow-domain"),
		BlockedDomains: listValues(cmd, "block-domain"),
	}
	mopts := mcp.Options{DisableEval: cmd.Bool("no-eval"), Logger: opts.Logger}

	port := cmd.Int("port")
	if port == 0 {
		sess := agent.New(b, aopts)
		defer sess.Close()
		// Like sdk.StdioTransport, let cancellation close stdin to unblock
		// reads, but leave stdout open.
		in, ok := cmd.Reader.(io.ReadCloser)
		if !ok {
			in = io.NopCloser(cmd.Reader)
		}
		transport := &sdk.IOTransport{Reader: in, Writer: nopWriteCloser{cmd.Writer}}
		if err := mcp.New(sess, mopts).Run(ctx, transport); !errors.Is(err, context.Canceled) {
			return err
		}
		return nil
	}

	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp.Handler(b, aopts, mopts))
	addr := net.JoinHostPort(cmd.String("host"), strconv.Itoa(port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	warnPublic(opts.Logger, addr)
	fmt.Fprintf(cmd.ErrWriter, "scout MCP server on http://%s/mcp\n", ln.Addr())
	hs := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	stop := context.AfterFunc(ctx, func() {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	})
	defer stop()
	if err := hs.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
