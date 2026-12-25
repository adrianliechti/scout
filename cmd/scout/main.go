// Command scout is scout's command line: it reads web pages from the shell
// and serves the browser to automation clients.
//
//	scout markdown example.com              the page as Markdown (also: text, html, state)
//	scout eval example.com document.title   a JavaScript expression's value
//	scout screenshot example.com page.png   an image of the page
//	scout mcp                               a browser for an AI agent (also: cdp, driver)
//
// "scout help" lists the commands, "scout help COMMAND" a command's flags.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

// command is a subcommand.
type command struct {
	name, alias string
	args        string // of the usage line
	min, max    int    // how many there may be
	about       string // in one line
	more        string // what else its help says
	serves      bool   // it is a server, and does not take the page flags
	// setup defines the command's own flags, and may change the defaults of
	// those it shares with others. What it returns runs once they are parsed.
	setup func(fs *flag.FlagSet, o *options) runFunc
}

type runFunc func(ctx context.Context, args []string, out io.Writer) error

var commands = []*command{
	{name: "markdown", alias: "md", args: "PAGE", min: 1, max: 1, about: "the page's content as Markdown", setup: markdownCommand},
	{name: "text", args: "PAGE", min: 1, max: 1, about: "the page's content as plain text", setup: textCommand},
	{name: "html", args: "PAGE", min: 1, max: 1, about: "the page's HTML, after its scripts ran", setup: htmlCommand},
	{name: "state", args: "PAGE", min: 1, max: 1, about: "what an AI agent sees: content and interactive [id]s", setup: stateCommand},
	{name: "eval", args: "PAGE EXPRESSION", min: 2, max: 2, about: "the value of a JavaScript expression in the page", setup: evalCommand},
	{name: "screenshot", args: "PAGE [FILE]", min: 1, max: 2, about: "an image of the page", setup: screenshotCommand,
		more: "FILE is a .png, .jpg or .jpeg (default screenshot.png), or - for a PNG on stdout."},
	{name: "probes", args: "PAGE", min: 1, max: 1, about: "what the page's scripts look at, as bot checks do", setup: probesCommand,
		more: "Prints every native call, and every computed property read or 'in' test on a\nbrowser object, with the value scout returned."},

	{name: "mcp", args: "[ADDRESS]", max: 1, serves: true, about: "Model Context Protocol, for AI agents", setup: mcpCommand,
		more: "Speaks MCP on stdin and stdout. With an ADDRESS (8931 or HOST:PORT) it serves\nstreamable HTTP at http://ADDRESS/mcp, and every client gets its own tabs."},
	{name: "cdp", args: "[ADDRESS]", max: 1, serves: true, about: "Chrome DevTools Protocol, for Puppeteer, Playwright, chromedp", setup: cdpCommand,
		more: "ADDRESS is a port or HOST:PORT (default " + cdpAddress + ")."},
	{name: "driver", alias: "webdriver", args: "[ADDRESS]", max: 1, serves: true, about: "WebDriver classic and BiDi, for Selenium, WebdriverIO", setup: driverCommand,
		more: `ADDRESS is a port or HOST:PORT (default ` + driverAddress + `). Every session gets its
own browser.

  Selenium (Python):  webdriver.Remote("http://127.0.0.1:4444", options=ChromeOptions())
  WebdriverIO:        remote({hostname: "127.0.0.1", port: 4444, capabilities: {browserName: "chrome"}})
  Puppeteer:          puppeteer.connect({browserWSEndpoint: "ws://127.0.0.1:4444/session",
                                         protocol: "webDriverBiDi"})`},
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, os.Args[1:], os.Stdout)
	var usage usageError
	switch {
	case err == nil:
		return
	case errors.As(err, &usage):
		fmt.Fprintln(os.Stderr, "scout:", err)
		os.Exit(2)
	case errors.Is(err, context.Canceled):
		err = errors.New("interrupted")
	}
	fmt.Fprintln(os.Stderr, "scout:", err)
	os.Exit(1)
}

// usageError is a mistake in the command line.
type usageError string

func (e usageError) Error() string { return string(e) }

// run runs the command line args and writes the result to out.
func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"help"}
	}
	switch args[0] {
	case "help", "-h", "-help", "--help":
		if len(args) == 1 {
			overview(out)
			return nil
		}
		c, err := find(args[1])
		if err == nil {
			c.help(out)
		}
		return err
	}
	c, err := find(args[0])
	if err != nil {
		return err
	}
	o, groups, start := c.flags()
	fs := flag.NewFlagSet(c.name, flag.ContinueOnError)
	fs.SetOutput(io.Discard) // (main prints the error)
	for _, g := range groups {
		g.fs.VisitAll(func(f *flag.Flag) { fs.Var(f.Value, f.Name, f.Usage) })
	}
	pos, err := parseInterleaved(fs, args[1:])
	switch {
	case errors.Is(err, flag.ErrHelp):
		c.help(out)
		return nil
	case err != nil:
		if name, ok := strings.CutPrefix(err.Error(), "flag provided but not defined: -"); ok && renamed[name] != "" {
			return usageError(fmt.Sprintf("-%s is gone: %s", name, renamed[name]))
		}
		return usageError(fmt.Sprintf("%v (see scout help %s)", err, c.name))
	case len(pos) < c.min || len(pos) > c.max:
		return usageError(fmt.Sprintf("usage: scout %s %s (see scout help %s)", c.name, c.args, c.name))
	}
	if err := o.check(); err != nil {
		return err
	}
	return start(ctx, pos, out)
}

func find(name string) (*command, error) {
	for _, c := range commands {
		if name == c.name || name == c.alias {
			return c, nil
		}
	}
	return nil, usageError(fmt.Sprintf("unknown command %q (see scout help)", name))
}

// renamed says what to write instead of a flag that scout had before.
var renamed = map[string]string{
	"addr":         "give the address as an argument, as in scout cdp 127.0.0.1:9222",
	"port":         "give the port as an argument, as in scout mcp 8931",
	"host":         "give the address as an argument, as in scout mcp 127.0.0.1:8931",
	"o":            "name the file after the page, as in scout screenshot PAGE page.png",
	"until":        "use -wait dcl, -wait load or -wait idle",
	"wait-for":     "use -wait SELECTOR",
	"links":        "use -no-links to leave them out",
	"meta":         "use -no-meta to leave it out",
	"nav-timeout":  "use -timeout",
	"state-max":    "use -max",
	"trace-probes": "use scout probes PAGE",
	"cpuprofile":   "use go run ./test/pageperf -cpuprofile FILE URL",
}

// parseInterleaved parses flags that may come before, between or after the
// positional arguments. Everything after "--" is positional.
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if n := len(args) - len(rest); n > 0 && args[n-1] == "--" {
			return append(pos, rest...), nil
		}
		if len(rest) == 0 {
			return pos, nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}
