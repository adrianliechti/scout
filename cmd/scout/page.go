package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/js"
)

type options struct {
	selector, waitFor, until, userAgent, timeZone, viewport, logLevel, cpuProfile string
	config, traceProbes                                                           string
	out                                                                           string
	links, images, meta, verbose, noJS, full, media, dark, systemFonts            bool
	wait, timeout                                                                 time.Duration
	max, quality                                                                  int
	scale                                                                         float64
}

// runPage runs a page command (markdown, text, html, state, eval,
// screenshot) with its arguments.
func runPage(cmd string, args []string) {
	if cmd == "md" {
		cmd = "markdown"
	}
	var o options
	pos, err := parseInterleaved(newFlags(cmd, &o), args)
	if errors.Is(err, flag.ErrHelp) {
		pageHelp(os.Stdout, cmd)
		return
	}
	if err != nil { // (the flag package told what)
		fmt.Fprintf(os.Stderr, "run \"scout help %s\" for its flags\n", cmd)
		os.Exit(2)
	}
	want := 1
	if cmd == "eval" {
		want = 2
	}
	if len(pos) != want {
		if cmd == "eval" {
			fatalf("eval needs a page and an expression: scout eval URL 'document.title'")
		}
		fatalf("%s needs exactly one page (URL, file or -)", cmd)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if o.cpuProfile != "" {
		f, err := os.Create(o.cpuProfile)
		if err != nil {
			fatalf("%v", err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			fatalf("%v", err)
		}
		defer pprof.StopCPUProfile()
	}
	closeTrace := func() {}
	if o.traceProbes != "" {
		f, err := os.Create(o.traceProbes)
		if err != nil {
			fatalf("%v", err)
		}
		tw := bufio.NewWriter(f)
		var mu sync.Mutex
		js.Trace = func(line string) {
			mu.Lock()
			tw.WriteString(line)
			tw.WriteByte('\n')
			mu.Unlock()
		}
		closeTrace = func() {
			mu.Lock()
			js.Trace = nil
			tw.Flush()
			f.Close()
			mu.Unlock()
		}
	}
	out, err := run(ctx, cmd, pos, o)
	closeTrace() // before fatalf exits: a failed navigation is what one traces
	if errors.Is(err, context.Canceled) {
		fatalf("interrupted")
	}
	if err != nil {
		fatalf("%v", err)
	}
	fmt.Print(out)
	if out != "" && !strings.HasSuffix(out, "\n") {
		fmt.Println()
	}
}

// pageCommands are the commands that read a page, with what they print and
// the flags that only some of them use. They accept the others too.
var pageCommands = map[string]struct{ args, about, flags string }{
	"markdown":   {"<url|file|->", "Prints the page's content as Markdown. scout md is short for it.", "selector links images meta no-js"},
	"text":       {"<url|file|->", "Prints the page's content as plain text.", "selector no-js"},
	"html":       {"<url|file|->", "Prints the DOM serialized as HTML, after scripts ran.", "selector no-js"},
	"state":      {"<url|file|->", "Prints what an AI agent sees: content plus interactive [id]s.", "max no-js"},
	"eval":       {"<url|file|-> <expression>", "Prints the value of a JavaScript expression evaluated in the page.", ""},
	"screenshot": {"<url|file|->", "Renders the page to a PNG or JPEG.", "o full selector scale quality no-js"},
}

// pageHelp prints the help of a page command: the flags that it uses, its
// own ones first.
func pageHelp(w io.Writer, cmd string) {
	c := pageCommands[cmd]
	fmt.Fprintf(w, "usage: scout %s [flags] %s\n\n%s\n", cmd, c.args, c.about)
	some := map[string]bool{}
	for _, c := range pageCommands {
		for _, name := range strings.Fields(c.flags) {
			some[name] = true
		}
	}
	var own, common flag.FlagSet
	own.SetOutput(w)
	common.SetOutput(w)
	newFlags(cmd, &options{}).VisitAll(func(f *flag.Flag) {
		switch {
		case slices.Contains(strings.Fields(c.flags), f.Name):
			own.Var(f.Value, f.Name, f.Usage)
		case !some[f.Name]:
			common.Var(f.Value, f.Name, f.Usage)
		}
	})
	if c.flags != "" {
		fmt.Fprintln(w, "\nflags:")
		own.PrintDefaults()
	}
	fmt.Fprintln(w, "\nflags of all page commands:")
	common.PrintDefaults()
}

// newFlags returns the flags of the page command cmd.
func newFlags(cmd string, o *options) *flag.FlagSet {
	until := "dcl"
	if cmd == "screenshot" {
		until = "load" // (images, late layout)
	}
	fs := flag.NewFlagSet("scout "+cmd, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {} // (runPage prints the help)
	fs.StringVar(&o.config, "config", "", configHelp)
	fs.StringVar(&o.selector, "selector", "", "only this element (CSS selector)")
	fs.StringVar(&o.out, "o", "screenshot.png", "output file (.png, .jpg or .jpeg; - for stdout)")
	fs.BoolVar(&o.full, "full", false, "the whole page, not just the viewport")
	fs.Float64Var(&o.scale, "scale", 1, "device scale factor, e.g. 2 for retina")
	fs.IntVar(&o.quality, "quality", 85, "JPEG quality (1-100)")
	fs.BoolVar(&o.links, "links", true, "include link URLs")
	fs.BoolVar(&o.images, "images", false, "include images")
	fs.BoolVar(&o.meta, "meta", true, "start with the page's metadata (title, author, date, description) as front matter")
	fs.IntVar(&o.max, "max", 0, "character budget (default 6000)")
	fs.StringVar(&o.waitFor, "wait-for", "", "wait until an element matching this CSS selector exists")
	fs.StringVar(&o.until, "until", until, "when the page counts as loaded: dcl (DOMContentLoaded), load, or idle (network quiet too); then up to 500ms for scripts to render, unless idle")
	fs.DurationVar(&o.wait, "wait", 0, "extra time to let the page run after loading, e.g. 2s")
	fs.BoolVar(&o.noJS, "no-js", false, "do not run the page's JavaScript (fastest for server-rendered pages)")
	fs.DurationVar(&o.timeout, "timeout", 30*time.Second, "navigation and wait timeout")
	fs.StringVar(&o.userAgent, "user-agent", "", "user agent (default: scout.UserAgent, Chrome on macOS)")
	fs.StringVar(&o.timeZone, "timezone", "", "time zone, an IANA name such as Europe/Zurich (default: the system's)")
	fs.BoolVar(&o.systemFonts, "system-fonts", false, "set text in the fonts installed on this computer that pages name (default: the embedded fonts only)")
	fs.BoolVar(&o.media, "media", false, "play audio and video, of the types Chrome plays: media load, and canPlayType and MediaSource answer as Chrome's (default: no media)")
	fs.StringVar(&o.viewport, "viewport", "1440x900", "viewport size WxH")
	fs.BoolVar(&o.dark, "dark", false, "prefer the dark color scheme (prefers-color-scheme: dark): pages that support it render dark")
	fs.BoolVar(&o.verbose, "v", false, "print what happened (navigation, dialogs, page errors) to stderr")
	fs.StringVar(&o.logLevel, "log", "error", "browser log level (stderr): debug, info, warn, error")
	fs.StringVar(&o.cpuProfile, "cpuprofile", "", "write a CPU profile to this file (go tool pprof)")
	fs.StringVar(&o.traceProbes, "trace-probes", "", "write what the page's scripts probe (native calls, computed property reads and 'in' tests on browser objects) to this file, to see what a bot check looks at")
	return fs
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

func run(ctx context.Context, cmd string, pos []string, o options) (string, error) {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(o.logLevel)); err != nil {
		return "", fmt.Errorf("bad -log: %v", err)
	}
	w, h, err := parseSize(o.viewport)
	if err != nil {
		return "", fmt.Errorf("bad -viewport: %v", err)
	}
	if err := browser.CheckTimeZone(o.timeZone); err != nil {
		return "", fmt.Errorf("bad -timezone: %v", err)
	}
	page, allowFiles, err := pageURL(pos[0])
	if err != nil {
		return "", err
	}
	blocker, err := loadBlocker(ctx, o.config)
	if err != nil {
		return "", fmt.Errorf("-config: %w", err)
	}
	b := browser.New(browser.Options{
		ContentBlocker:    blocker,
		UserAgent:         o.userAgent,
		AllowFileURLs:     allowFiles,
		TimeZone:          o.timeZone,
		NavigationTimeout: o.timeout,
		ViewportWidth:     w,
		ViewportHeight:    h,
		PrefersDark:       o.dark,
		SystemFonts:       o.systemFonts,
		Logger:            slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl})),
	}.WithMedia(o.media))
	defer b.Close()
	until := map[string]string{"dcl": "domcontentloaded", "domcontentloaded": "domcontentloaded", "load": "load", "idle": "idle"}[o.until]
	if until == "" {
		return "", fmt.Errorf("bad -until %q: want dcl, load or idle", o.until)
	}
	s := agent.New(b, agent.Options{
		StateMax:       o.max,
		NavigationWait: o.timeout,
		WaitUntil:      until,
		AllowFileURLs:  allowFiles,
		// Reading commands take one snapshot of the page: stop the page's
		// scripts once it has loaded (unless -wait/-wait-for give them
		// more time), so ads and trackers don't delay the result.
		StopScriptsAfterLoad: cmd != "eval" && until != "idle" && o.wait == 0 && o.waitFor == "",
	})
	if o.noJS {
		if cmd == "eval" {
			return "", errors.New("eval needs JavaScript: drop -no-js")
		}
		s.NewTab().Page.SetScriptsEnabled(false)
	}
	defer s.Close()

	if err := open(ctx, s, page, o); err != nil {
		return "", err
	}
	t := s.Active()
	if o.verbose {
		defer func() { fmt.Fprintf(os.Stderr, "scout: %s done (%.2fs)\n", cmd, time.Since(start).Seconds()) }()
	}

	switch cmd {
	case "markdown":
		md, _, _, err := s.Markdown(ctx, agent.MarkdownOptions{Max: math.MaxInt32, Links: o.links, Images: o.images, Selector: o.selector, Meta: o.meta})
		return md, err
	case "text":
		return t.Text(o.selector)
	case "html":
		return t.HTML(o.selector)
	case "state":
		return s.State(ctx, agent.StateOptions{Max: o.max})
	case "eval":
		v, res, err := s.Eval(ctx, pos[1], o.timeout)
		report(o, res)
		return v, err
	case "screenshot":
		return screenshot(ctx, t.Page, o)
	}
	return "", nil
}

// screenshot renders the page into o.out.
func screenshot(ctx context.Context, p *browser.Page, o options) (string, error) {
	format := "png"
	if ext := strings.ToLower(filepath.Ext(o.out)); ext == ".jpg" || ext == ".jpeg" {
		format = "jpeg"
	}
	t0 := time.Now()
	data, err := p.Screenshot(ctx, browser.ScreenshotOptions{Format: format, Quality: o.quality, FullPage: o.full,
		Selector: o.selector, Scale: o.scale})
	if err != nil {
		return "", err
	}
	if o.out == "-" {
		_, err := os.Stdout.Write(data)
		return "", err
	}
	if err := os.WriteFile(o.out, data, 0o644); err != nil {
		return "", err
	}
	if o.verbose {
		fmt.Fprintf(os.Stderr, "scout: rendered in %.0fms\n", time.Since(t0).Seconds()*1000)
	}
	return fmt.Sprintf("wrote %s (%d bytes)", o.out, len(data)), nil
}

type stdinReader struct {
	io.Reader
	n int64
}

func (r *stdinReader) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	r.n += int64(n)
	return n, err
}

// open loads the page and waits as the flags ask.
func open(ctx context.Context, s *agent.Session, page string, o options) error {
	var res agent.Result
	var err error
	if page == "-" {
		src := bufio.NewReader(os.Stdin)
		prefix, peekErr := src.Peek(1024)
		if peekErr != nil && peekErr != io.EOF {
			return peekErr
		}
		if res, err = s.Navigate(ctx, "about:blank", false); err != nil {
			return err
		}
		cctx, cancel := context.WithTimeout(ctx, o.timeout)
		defer cancel()
		if bytes.HasPrefix(bytes.TrimSpace(prefix), []byte("%PDF-")) {
			input := &stdinReader{Reader: src}
			err = s.Active().Page.SetPDFReader(cctx, input)
			res.Summary = fmt.Sprintf("loaded %d bytes of PDF from stdin", input.n)
		} else if bytes.HasPrefix(prefix, []byte("PK\x03\x04")) || bytes.HasPrefix(prefix, []byte("\xd0\xcf\x11\xe0")) {
			input := &stdinReader{Reader: src}
			err = s.Active().Page.SetOfficeReader(cctx, input)
			res.Summary = fmt.Sprintf("loaded %d bytes of an Office document from stdin", input.n)
		} else {
			data, errRead := io.ReadAll(src)
			if errRead != nil {
				return errRead
			}
			err = s.Active().Page.SetContent(cctx, string(data))
			res.Summary = fmt.Sprintf("loaded %d bytes of HTML from stdin", len(data))
		}
		if err != nil {
			return err
		}
	} else {
		res, err = s.Navigate(ctx, page, false)
		if err != nil {
			return err
		}
	}
	report(o, res)
	if o.wait > 0 {
		select {
		case <-time.After(o.wait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if o.waitFor != "" {
		res, err := s.Wait(ctx, o.waitFor, "", o.timeout)
		report(o, res)
		if err != nil {
			return err
		}
	}
	return nil
}

// pageURL resolves the page argument and reports whether the user explicitly
// chose a local file. URLs from the web and stdin get no file access.
func pageURL(arg string) (string, bool, error) {
	if arg == "-" {
		return arg, false, nil
	}
	if u, err := url.Parse(arg); err == nil && !filepath.IsAbs(arg) && u.Scheme != "" && (u.Host != "" || u.Opaque != "" || u.Scheme == "file") {
		return arg, u.Scheme == "file", nil
	}
	// A literal filename containing '#' wins over the page fragment of a document.
	path, fragment := arg, ""
	st, err := os.Stat(path)
	if err != nil {
		if file, page, ok := strings.Cut(arg, "#page="); ok && browser.IsDocumentFile(file) {
			path, fragment = file, "page="+page
			st, err = os.Stat(path)
		}
	}
	if err == nil && !st.IsDir() {
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", false, err
		}
		// A Windows drive belongs in the URL path, e.g. file:///C:/a.pdf.
		path = "/" + strings.TrimPrefix(filepath.ToSlash(abs), "/")
		return (&url.URL{Scheme: "file", Path: path, Fragment: fragment}).String(), true, nil
	}
	if strings.ContainsAny(arg, " \t") || !strings.Contains(arg, ".") && !strings.HasPrefix(arg, "localhost") {
		return "", false, fmt.Errorf("%q is neither a URL nor a file", arg)
	}
	return "https://" + arg, false, nil
}

var start = time.Now()

func report(o options, res agent.Result) {
	if !o.verbose {
		return
	}
	if res.Summary != "" {
		fmt.Fprintf(os.Stderr, "scout: %s (%.2fs)\n", res.Summary, time.Since(start).Seconds())
	}
	for _, n := range res.Notes {
		fmt.Fprintln(os.Stderr, "scout: note:", n)
	}
}
