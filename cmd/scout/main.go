// Command scout is scout's command line: it loads web pages from the shell
// and serves the browser to automation clients.
//
// Usage:
//
//	scout <command> [flags] <url|file|-> [args]
//	scout <server> [flags]
//
// Page commands:
//
//	markdown, md  page content as Markdown
//	text          page content as plain text
//	html          the DOM serialized as HTML, after scripts ran
//	state         what an AI agent sees: content plus interactive [id]s
//	eval          evaluate a JavaScript expression in the page: scout eval URL 'document.title'
//	screenshot    render the page to PNG or JPEG: scout screenshot URL -o page.png [-full] [-selector X] [-scale 2]
//
// Servers:
//
//	cdp     Chrome DevTools Protocol (Puppeteer, Playwright connectOverCDP, chromedp)
//	driver  WebDriver, classic and BiDi (Selenium, WebdriverIO, Puppeteer over BiDi)
//	mcp     Model Context Protocol tools for AI agents (stdio, or HTTP with -port)
//	proxy   HTTP proxy that isolates a person's browser: it shows the pages scout runs
//
// The page can be a URL (https:// is added when the scheme is missing), a
// local HTML, PDF or Office file, or - to read from stdin. Flags may come
// before or after the URL. "scout help <command>" lists those of a command.
package main

import (
	"fmt"
	"os"
	"runtime/pprof"
	"strconv"
	"strings"
)

const usage = `scout is a headless browser: it loads web pages from the shell and serves
the browser to automation clients.

usage: scout <command> [flags] <url|file|-> [args]
       scout <server> [flags]
       scout help <command|server>    what it does and its flags

page commands:
  markdown, md   page content as Markdown
  text           page content as plain text
  html           the DOM serialized as HTML, after scripts ran
  state          what an AI agent sees: content plus interactive [id]s
  eval           evaluate JavaScript in the page: scout eval URL 'document.title'
  screenshot     render the page to an image: scout screenshot URL -o page.png

servers:
  cdp            Chrome DevTools Protocol on 127.0.0.1:9222 (Puppeteer, Playwright, chromedp)
  driver         WebDriver classic and BiDi on 127.0.0.1:4444 (Selenium, WebdriverIO,
                 Puppeteer with protocol: 'webDriverBiDi')
  mcp            Model Context Protocol for AI agents (stdio, or HTTP with -port)
  proxy          HTTP proxy on 127.0.0.1:3128 that isolates a person's browser from the
                 web: scout runs the pages, the browser shows their picture

The page is a URL (https:// is added if missing), a local HTML, PDF
or Office file (docx, xlsx, pptx), or - for one on stdin. Reading commands
snapshot the page shortly after DOMContentLoaded and then stop its scripts. For pages that render late use
-until load, -until idle, -wait 2s or -wait-for SELECTOR.

examples:
  scout md example.com
  scout md -selector main -images https://go.dev/doc/
  scout state -wait-for '#results' https://duckduckgo.com/html/?q=scout
  scout eval https://example.com 'document.querySelectorAll("a").length'
  scout screenshot -full -scale 2 -o go.png https://go.dev
  curl -s https://example.com | scout text -
  scout driver -addr 127.0.0.1:4444
  scout cdp -addr 127.0.0.1:9222
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "help", "-h", "-help", "--help":
		if len(args) == 0 {
			fmt.Print(usage)
			return
		}
		cmd, args = args[0], []string{"-h"}
	}
	switch cmd {
	case "cdp":
		runCDP(args)
	case "driver", "webdriver":
		runDriver(args)
	case "mcp":
		runMCP(args)
	case "proxy":
		runProxy(args)
	case "md", "markdown", "text", "html", "state", "eval", "screenshot":
		runPage(cmd, args)
	default:
		fatalf("unknown command %q (run \"scout help\")", cmd)
	}
}

// listFlag is a repeatable, comma-separated string flag.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error {
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			*l = append(*l, s)
		}
	}
	return nil
}

func parseSize(s string) (int, int, error) {
	ws, hs, ok := strings.Cut(strings.ToLower(s), "x")
	if !ok {
		return 0, 0, fmt.Errorf("want WxH, got %q", s)
	}
	w, err1 := strconv.Atoi(ws)
	h, err2 := strconv.Atoi(hs)
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("want WxH, got %q", s)
	}
	return w, h, nil
}

func fatalf(format string, args ...any) {
	fmt.Fprintln(os.Stderr, "scout: "+fmt.Sprintf(format, args...))
	pprof.StopCPUProfile()
	os.Exit(1)
}
