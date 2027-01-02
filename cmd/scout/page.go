package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/go-cli"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/js"
)

func pageCommands() []*cli.Command {
	selector := cli.StringFlag{Name: "selector", Usage: "limit output to the element matching a CSS `SELECTOR`"}
	noJS := cli.BoolFlag{Name: "no-js", Usage: "disable the page's JavaScript"}
	return []*cli.Command{
		{
			Name:         "markdown",
			Aliases:      []string{"md"},
			Category:     "Page Commands",
			Usage:        "Print the page's content as Markdown",
			ArgsUsage:    "PAGE",
			ValidateArgs: cli.ExactArgs(1),
			Flags: pageFlags("dcl", noJS, selector,
				cli.BoolFlag{Name: "links", Value: true, Usage: "include link URLs"},
				cli.BoolFlag{Name: "images", Usage: "include images"},
				cli.BoolFlag{Name: "meta", Value: true, Usage: "include page metadata as front matter"},
			),
			Action: withPage(markdown),
		},
		{
			Name:         "text",
			Category:     "Page Commands",
			Usage:        "Print the page's content as plain text",
			ArgsUsage:    "PAGE",
			ValidateArgs: cli.ExactArgs(1),
			Flags:        pageFlags("dcl", noJS, selector),
			Action: withPage(func(_ context.Context, cmd *cli.Command, s *agent.Session) (string, error) {
				return s.Active().Text(cmd.String("selector"))
			}),
		},
		{
			Name:         "html",
			Category:     "Page Commands",
			Usage:        "Print the DOM as HTML after scripts have run",
			ArgsUsage:    "PAGE",
			ValidateArgs: cli.ExactArgs(1),
			Flags:        pageFlags("dcl", noJS, selector),
			Action: withPage(func(_ context.Context, cmd *cli.Command, s *agent.Session) (string, error) {
				return s.Active().HTML(cmd.String("selector"))
			}),
		},
		{
			Name:         "state",
			Category:     "Page Commands",
			Usage:        "Show what an agent sees, including interactive [id]s",
			ArgsUsage:    "PAGE",
			ValidateArgs: cli.ExactArgs(1),
			Flags: pageFlags("dcl", noJS,
				cli.IntFlag{Name: "max", Value: 6000, Usage: "character budget"},
			),
			Action: withPage(func(ctx context.Context, cmd *cli.Command, s *agent.Session) (string, error) {
				return s.State(ctx, agent.StateOptions{Max: cmd.Int("max")})
			}),
		},
		{
			Name:         "eval",
			Category:     "Page Commands",
			Usage:        "Evaluate JavaScript in the page and print the result",
			ArgsUsage:    "PAGE EXPRESSION",
			ValidateArgs: cli.ExactArgs(2),
			Flags:        pageFlags("dcl"),
			Action: withPage(func(ctx context.Context, cmd *cli.Command, s *agent.Session) (string, error) {
				value, res, err := s.Eval(ctx, cmd.Args().Get(1), cmd.Duration("timeout"))
				report(cmd, res)
				return value, err
			}),
		},
		{
			Name:         "screenshot",
			Category:     "Page Commands",
			Usage:        "Render the page to a PNG or JPEG",
			ArgsUsage:    "PAGE",
			ValidateArgs: cli.ExactArgs(1),
			Flags: pageFlags("load", noJS, selector,
				cli.StringFlag{Name: "output", Aliases: []string{"o"}, Value: "screenshot.png", Usage: "write to `FILE` (.png, .jpg or .jpeg) or - for stdout"},
				cli.BoolFlag{Name: "full", Usage: "capture the whole page beyond the viewport"},
				cli.FloatFlag{Name: "scale", Value: 1, Usage: "device scale factor, e.g. 2 for retina"},
				cli.IntFlag{Name: "quality", Value: 85, Usage: "JPEG quality (1-100)"},
			),
			Action: withPage(screenshot),
		},
	}
}

func pageFlags(until string, extra ...cli.Flag) []cli.Flag {
	return append([]cli.Flag{
		viewportFlag, darkFlag, systemFontsFlag, mediaFlag, logFlag("error"),
		cli.StringFlag{Name: "until", Value: until, Usage: "wait for dcl (DOMContentLoaded), load, or idle (network quiet)"},
		cli.DurationFlag{Name: "wait", Usage: "let the page run longer after loading, e.g. 2s"},
		cli.StringFlag{Name: "wait-for", Usage: "wait for an element matching a CSS `SELECTOR`"},
		cli.DurationFlag{Name: "timeout", Value: 30 * time.Second, Usage: "navigation and wait timeout"},
		cli.BoolFlag{Name: "verbose", Aliases: []string{"v"}, Usage: "print navigation, dialogs and page errors to stderr"},
		cli.StringFlag{Name: "cpuprofile", Usage: "write a CPU profile to `FILE` for go tool pprof"},
		cli.StringFlag{Name: "trace-probes", Usage: "trace native calls, computed property reads and 'in' tests on browser objects to `FILE`"},
	}, extra...)
}

type pageAction func(context.Context, *cli.Command, *agent.Session) (string, error)

// withPage opens a single page for an action and prints its text result.
// Commands writing binary data to stdout return an empty string.
func withPage(action pageAction) cli.ActionFunc {
	return func(ctx context.Context, cmd *cli.Command) error {
		out, err := runPage(ctx, cmd, action)
		if err != nil || out == "" {
			return err
		}
		if strings.HasSuffix(out, "\n") {
			_, err = io.WriteString(cmd.Writer, out)
		} else {
			_, err = fmt.Fprintln(cmd.Writer, out)
		}
		return err
	}
}

func runPage(ctx context.Context, cmd *cli.Command, action pageAction) (string, error) {
	until := cmd.String("until")
	switch until {
	case "dcl":
		until = "domcontentloaded"
	case "domcontentloaded", "load", "idle":
	default:
		return "", fmt.Errorf("bad --until %q: want dcl, load or idle", until)
	}
	page, allowFiles, err := pageURL(cmd.Args().First())
	if err != nil {
		return "", err
	}
	opts, err := browserOptions(ctx, cmd)
	if err != nil {
		return "", err
	}
	timeout := cmd.Duration("timeout")
	opts.AllowFileURLs = allowFiles
	opts.NavigationTimeout = timeout

	if path := cmd.String("cpuprofile"); path != "" {
		f, err := os.Create(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		if err := pprof.StartCPUProfile(f); err != nil {
			return "", err
		}
		defer pprof.StopCPUProfile()
	}
	if path := cmd.String("trace-probes"); path != "" {
		f, err := os.Create(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		tw := bufio.NewWriter(f)
		var mu sync.Mutex
		js.Trace = func(line string) {
			mu.Lock()
			tw.WriteString(line)
			tw.WriteByte('\n')
			mu.Unlock()
		}
		defer func() {
			mu.Lock()
			js.Trace = nil
			tw.Flush() // A failed navigation is what one traces.
			mu.Unlock()
		}()
	}

	b := browser.New(opts)
	defer b.Close()
	s := agent.New(b, agent.Options{
		NavigationWait: timeout,
		WaitUntil:      until,
		AllowFileURLs:  allowFiles,
		// Reading commands take one snapshot of the page: stop the page's
		// scripts once it has loaded (unless --wait/--wait-for give them
		// more time), so ads and trackers don't delay the result.
		StopScriptsAfterLoad: cmd.Name != "eval" && until != "idle" && cmd.Duration("wait") == 0 && cmd.String("wait-for") == "",
	})
	defer s.Close()
	if cmd.Bool("no-js") {
		s.NewTab().Page.SetScriptsEnabled(false)
	}

	if err := open(ctx, cmd, s, page); err != nil {
		return "", err
	}
	if cmd.Bool("verbose") {
		defer func() { fmt.Fprintf(cmd.ErrWriter, "scout: %s done (%.2fs)\n", cmd.Name, time.Since(start).Seconds()) }()
	}

	return action(ctx, cmd, s)
}

func markdown(ctx context.Context, cmd *cli.Command, s *agent.Session) (string, error) {
	md, _, _, err := s.Markdown(ctx, agent.MarkdownOptions{
		Max:      math.MaxInt32,
		Links:    cmd.Bool("links"),
		Images:   cmd.Bool("images"),
		Selector: cmd.String("selector"),
		Meta:     cmd.Bool("meta"),
	})
	return md, err
}

// screenshot renders the page to a file or writes the image to stdout.
func screenshot(ctx context.Context, cmd *cli.Command, s *agent.Session) (string, error) {
	out := cmd.String("output")
	format := "png"
	if ext := strings.ToLower(filepath.Ext(out)); ext == ".jpg" || ext == ".jpeg" {
		format = "jpeg"
	}
	t0 := time.Now()
	data, err := s.Active().Page.Screenshot(ctx, browser.ScreenshotOptions{
		Format:   format,
		Quality:  cmd.Int("quality"),
		FullPage: cmd.Bool("full"),
		Selector: cmd.String("selector"),
		Scale:    cmd.Float("scale"),
	})
	if err != nil {
		return "", err
	}
	if out == "-" {
		_, err := cmd.Writer.Write(data)
		return "", err
	}
	if err := os.WriteFile(out, data, 0o644); err != nil {
		return "", err
	}
	if cmd.Bool("verbose") {
		fmt.Fprintf(cmd.ErrWriter, "scout: rendered in %.0fms\n", time.Since(t0).Seconds()*1000)
	}
	return fmt.Sprintf("wrote %s (%d bytes)", out, len(data)), nil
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
func open(ctx context.Context, cmd *cli.Command, s *agent.Session, page string) error {
	timeout := cmd.Duration("timeout")
	var res agent.Result
	var err error
	if page == "-" {
		src := bufio.NewReader(cmd.Reader)
		prefix, peekErr := src.Peek(1024)
		if peekErr != nil && peekErr != io.EOF {
			return peekErr
		}
		if res, err = s.Navigate(ctx, "about:blank", false); err != nil {
			return err
		}
		cctx, cancel := context.WithTimeout(ctx, timeout)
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
	report(cmd, res)
	if wait := cmd.Duration("wait"); wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if selector := cmd.String("wait-for"); selector != "" {
		res, err := s.Wait(ctx, selector, "", timeout)
		report(cmd, res)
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

func report(cmd *cli.Command, res agent.Result) {
	if !cmd.Bool("verbose") {
		return
	}
	if res.Summary != "" {
		fmt.Fprintf(cmd.ErrWriter, "scout: %s (%.2fs)\n", res.Summary, time.Since(start).Seconds())
	}
	for _, n := range res.Notes {
		fmt.Fprintln(cmd.ErrWriter, "scout: note:", n)
	}
}
