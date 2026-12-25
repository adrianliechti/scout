package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/mcp"
)

// mcpCommand serves scout as a Model Context Protocol server, giving AI
// agents a headless browser through tools (browser_navigate, browser_state,
// browser_click, browser_type, …).
//
// Without an address it speaks MCP over stdin and stdout, for clients that
// launch it:
//
//	{"mcpServers": {"scout": {"command": "/path/to/scout", "args": ["mcp"]}}}
//
// With one it serves streamable HTTP at http://ADDRESS/mcp instead; every
// client session then gets its own tabs.
func mcpCommand(fs *flag.FlagSet, o *options) runFunc {
	var allow, block listFlag
	fs.Var(&allow, "allow-domain", "let pages request only this `domain` and its subdomains; repeatable")
	fs.Var(&block, "block-domain", "never let pages request this `domain`; repeatable")
	limit := fs.Int("max", 6000, "cut browser_state to about this many `characters`")
	noEval := fs.Bool("no-eval", false, "do not offer the browser_eval (JavaScript) tool")
	return func(ctx context.Context, args []string, _ io.Writer) error {
		bo, err := o.browser(ctx)
		if err != nil {
			return err
		}
		b := browser.New(bo)
		defer b.Close()
		aopts := agent.Options{StateMax: *limit, NavigationWait: o.timeout, AllowedDomains: allow, BlockedDomains: block}
		mopts := mcp.Options{DisableEval: *noEval, Logger: bo.Logger}

		if len(args) == 0 {
			sess := agent.New(b, aopts)
			defer sess.Close()
			if err := mcp.New(sess, mopts).Run(ctx, &sdk.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
				return err
			}
			return nil
		}

		ln, err := listen(bo.Logger, args, "")
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "scout MCP server on http://%s/mcp\n", ln.Addr())
		mux := http.NewServeMux()
		mux.Handle("/mcp", mcp.Handler(b, aopts, mopts))
		hs := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		go func() {
			<-ctx.Done()
			sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = hs.Shutdown(sctx)
		}()
		if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}
