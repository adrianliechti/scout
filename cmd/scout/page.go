package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/js"
)

func markdownCommand(fs *flag.FlagSet, o *options) runFunc {
	selector := selectorFlag(fs)
	images := fs.Bool("images", false, "include images")
	noLinks := fs.Bool("no-links", false, "leave out the addresses of links")
	noMeta := fs.Bool("no-meta", false, "leave out the front matter (title, author, date, description)")
	return o.read(func(ctx context.Context, s *agent.Session) (string, error) {
		md, _, _, err := s.Markdown(ctx, agent.MarkdownOptions{Max: math.MaxInt32, Links: !*noLinks, Images: *images, Selector: *selector, Meta: !*noMeta})
		return md, err
	})
}

func textCommand(fs *flag.FlagSet, o *options) runFunc {
	selector := selectorFlag(fs)
	return o.read(func(_ context.Context, s *agent.Session) (string, error) { return s.Active().Text(*selector) })
}

func htmlCommand(fs *flag.FlagSet, o *options) runFunc {
	selector := selectorFlag(fs)
	return o.read(func(_ context.Context, s *agent.Session) (string, error) { return s.Active().HTML(*selector) })
}

func stateCommand(fs *flag.FlagSet, o *options) runFunc {
	limit := fs.Int("max", 6000, "cut the text to about this many `characters`")
	return o.read(func(ctx context.Context, s *agent.Session) (string, error) {
		return s.State(ctx, agent.StateOptions{Max: *limit})
	})
}

func selectorFlag(fs *flag.FlagSet) *string {
	return fs.String("selector", "", "only this `element` (CSS selector)")
}

func evalCommand(_ *flag.FlagSet, o *options) runFunc {
	return func(ctx context.Context, args []string, out io.Writer) error {
		if o.noJS {
			return usageError("eval needs JavaScript: drop -no-js")
		}
		return o.open(ctx, args[0], false, func(s *agent.Session) error {
			v, res, err := s.Eval(ctx, args[1], o.timeout)
			o.report(res)
			if err != nil {
				return err
			}
			return printText(out, v)
		})
	}
}

func screenshotCommand(fs *flag.FlagSet, o *options) runFunc {
	o.wait.until = "load" // (images, late layout)
	selector := selectorFlag(fs)
	full := fs.Bool("full", false, "the whole page, not just the window")
	scale := fs.Float64("scale", 1, "draw a CSS pixel with this `number` of pixels, such as 2 for retina")
	quality := fs.Int("quality", 85, "JPEG quality, a `number` from 1 to 100")
	return func(ctx context.Context, args []string, out io.Writer) error {
		file, format := "screenshot.png", "png"
		if len(args) > 1 {
			file = args[1]
		}
		switch ext := strings.ToLower(filepath.Ext(file)); {
		case ext == ".jpg" || ext == ".jpeg":
			format = "jpeg"
		case ext != ".png" && file != "-":
			return usageError(fmt.Sprintf("cannot write a screenshot to %q: want a .png, .jpg or .jpeg file, or -", file))
		}
		return o.open(ctx, args[0], o.once(), func(s *agent.Session) error {
			data, err := s.Active().Page.Screenshot(ctx, browser.ScreenshotOptions{Format: format, Quality: *quality, FullPage: *full,
				Selector: *selector, Scale: *scale})
			if err != nil {
				return err
			}
			if file == "-" {
				_, err := out.Write(data)
				return err
			}
			if err := os.WriteFile(file, data, 0o644); err != nil {
				return err
			}
			return printText(out, fmt.Sprintf("wrote %s (%d bytes)", file, len(data)))
		})
	}
}

func probesCommand(_ *flag.FlagSet, o *options) runFunc {
	o.wait.until = "load"
	return func(ctx context.Context, args []string, out io.Writer) error {
		w := bufio.NewWriter(out)
		var mu sync.Mutex
		js.Trace = func(line string) {
			mu.Lock()
			defer mu.Unlock()
			w.WriteString(line)
			w.WriteByte('\n')
		}
		err := o.open(ctx, args[0], false, func(*agent.Session) error { return nil })
		mu.Lock()
		defer mu.Unlock()
		js.Trace = nil
		// (also when the page failed to load: that is what one traces)
		return errors.Join(err, w.Flush())
	}
}

// read returns the run function of a command that prints what show returns
// of the loaded page.
func (o *options) read(show func(context.Context, *agent.Session) (string, error)) runFunc {
	return func(ctx context.Context, args []string, out io.Writer) error {
		return o.open(ctx, args[0], o.once(), func(s *agent.Session) error {
			text, err := show(ctx, s)
			if err != nil {
				return err
			}
			return printText(out, text)
		})
	}
}

func printText(w io.Writer, s string) error {
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	_, err := io.WriteString(w, s)
	return err
}

// once reports whether the page's scripts can stop once it has loaded: a
// command that takes one snapshot does not wait for ads and trackers,
// unless -wait gives the page more time.
func (o *options) once() bool {
	return o.wait.until != "idle" && o.wait.time == 0 && o.wait.selector == ""
}

// open opens the page that arg names in a new browser, waits as -wait says
// and calls use. With stop, the page's scripts stop once it has loaded.
func (o *options) open(ctx context.Context, arg string, stop bool, use func(*agent.Session) error) error {
	start := time.Now()
	page, files, err := pageURL(arg)
	if err != nil {
		return err
	}
	bo, err := o.browser(ctx)
	if err != nil {
		return err
	}
	bo.AllowFileURLs = files
	b := browser.New(bo)
	defer b.Close()
	until := o.wait.until
	if until == "dcl" {
		until = "domcontentloaded"
	}
	s := agent.New(b, agent.Options{NavigationWait: o.timeout, WaitUntil: until, AllowFileURLs: files, StopScriptsAfterLoad: stop})
	defer s.Close()
	if o.noJS {
		s.NewTab().Page.SetScriptsEnabled(false)
	}
	if err := o.load(ctx, s, page); err != nil {
		return err
	}
	err = use(s)
	if o.note && err == nil {
		fmt.Fprintf(os.Stderr, "scout: done in %.2fs\n", time.Since(start).Seconds())
	}
	return err
}

func (o *options) load(ctx context.Context, s *agent.Session, page string) error {
	target := page
	var src []byte
	if page == "-" {
		var err error
		if src, err = io.ReadAll(os.Stdin); err != nil {
			return err
		}
		target = "about:blank"
	}
	res, err := s.Navigate(ctx, target, false)
	if err != nil {
		return err
	}
	if page == "-" {
		cctx, cancel := context.WithTimeout(ctx, o.timeout)
		defer cancel()
		if err := s.Active().Page.SetContent(cctx, string(src)); err != nil {
			return err
		}
		res.Summary = fmt.Sprintf("loaded %d bytes of HTML from stdin", len(src))
	}
	o.report(res)
	if o.wait.time > 0 {
		select {
		case <-time.After(o.wait.time):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if o.wait.selector != "" {
		res, err := s.Wait(ctx, o.wait.selector, "", o.timeout)
		o.report(res)
		return err
	}
	return nil
}

// report tells what happened, with -v.
func (o *options) report(res agent.Result) {
	if !o.note {
		return
	}
	if res.Summary != "" {
		fmt.Fprintln(os.Stderr, "scout:", res.Summary)
	}
	for _, n := range res.Notes {
		fmt.Fprintln(os.Stderr, "scout: note:", n)
	}
}

// pageURL resolves the page argument and reports whether the user explicitly
// chose a local file. URLs from the web and HTML on stdin get no file access.
func pageURL(arg string) (string, bool, error) {
	if arg == "-" {
		return arg, false, nil
	}
	if u, err := url.Parse(arg); err == nil && u.Scheme != "" && (u.Host != "" || u.Opaque != "" || u.Scheme == "file") {
		return arg, u.Scheme == "file", nil
	}
	if st, err := os.Stat(arg); err == nil && !st.IsDir() {
		abs, err := filepath.Abs(arg)
		if err != nil {
			return "", false, err
		}
		return (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}).String(), true, nil
	}
	if strings.ContainsAny(arg, " \t") || !strings.Contains(arg, ".") && !strings.HasPrefix(arg, "localhost") {
		return "", false, usageError(fmt.Sprintf("%q is neither a URL nor a file", arg))
	}
	return "https://" + arg, false, nil
}
