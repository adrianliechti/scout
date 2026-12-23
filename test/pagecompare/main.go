// Command pagecompare renders pages in scout and in a local Chrome and shows
// where they differ: a side-by-side image with the differing pixels, and the
// elements whose boxes differ, with the computed styles that differ on them.
//
//	go run ./test/pagecompare [flags] URL|FILE...
//
// See README.md.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/layout/font"
)

//go:embed dump.js
var dumpJS string

var errOut io.Writer = os.Stderr

type options struct {
	w, h      int
	full      bool
	maxHeight float64
	noJS      bool
	snapshot  bool
	font      string
	wait      time.Duration
	timeout   time.Duration
	out       string
	top       int
	tol       float64
	pixTol    int
	chrome    string
	list      string // a file of pages, one per line (# comments)
	jobs      int    // pages compared at once, each with its own Chrome
	jsonOut   string // a JSON Lines file of results, one per page
	cssAudit  bool   // with -snapshot: compare the rules both browsers keep
	report    string // summarize a -json file instead of comparing
	quiet     bool   // no per-page element lists on stdout
	resume    bool   // skip the pages -json already has results for
	freeze    bool   // finish CSS animations and transitions at once in both
	dark      bool   // both prefer the dark color scheme
}

// pageResult is one page's comparison, as -json writes it.
type pageResult struct {
	Page        string     `json:"page"`
	Name        string     `json:"name"`
	Category    string     `json:"category,omitempty"`
	Error       string     `json:"error,omitempty"`
	Pixels      float64    `json:"pixels"` // share of differing pixels
	ScoutElems  int        `json:"scoutElems"`
	ChromeElems int        `json:"chromeElems"`
	BoxDiffs    int        `json:"boxDiffs"`
	Mismatched  int        `json:"mismatched"`
	Missing     int        `json:"missing"`
	Diffs       []diffJSON `json:"diffs,omitempty"`
	ScoutErrors []string   `json:"scoutErrors,omitempty"`
	Sheets      []sheetSrc `json:"sheets,omitempty"`
	CSS         *cssAudit  `json:"css,omitempty"`
	Seconds     float64    `json:"seconds"`
}

type diffJSON struct {
	Path   string     `json:"path"`
	Sel    string     `json:"sel"`
	Depth  int        `json:"depth"`
	Score  float64    `json:"score"`
	Scout  [4]float64 `json:"scout"`
	Chrome [4]float64 `json:"chrome"`
	Styles []string   `json:"styles,omitempty"`
}

func main() {
	var o options
	var viewport string
	flag.StringVar(&viewport, "viewport", "1440x900", "viewport size WxH")
	flag.BoolVar(&o.full, "full", false, "compare the whole page, not just the viewport")
	flag.Float64Var(&o.maxHeight, "max-height", 6000, "with -full: compare at most this many CSS px")
	flag.BoolVar(&o.noJS, "no-js", false, "disable the page's JavaScript in both browsers")
	flag.BoolVar(&o.dark, "dark", false, "both browsers prefer the dark color scheme (prefers-color-scheme: dark)")
	flag.BoolVar(&o.snapshot, "snapshot", false, "load the page in scout once, then show both browsers that DOM as static HTML\n(scripts removed): same input, so only rendering differs; for live sites")
	flag.StringVar(&o.font, "font", "", "force this font family on every element in both browsers (e.g. Arial), to\nfactor out differences in fonts and text shaping")
	flag.DurationVar(&o.wait, "wait", time.Second, "time to let the page run after the load event")
	flag.DurationVar(&o.timeout, "timeout", 30*time.Second, "load timeout")
	flag.StringVar(&o.out, "o", "pagecompare-out", "output directory")
	flag.IntVar(&o.top, "top", 40, "element differences to print (all go to NAME-boxes.txt)")
	flag.Float64Var(&o.tol, "tol", 2, "box differences up to this many CSS px are ignored")
	flag.IntVar(&o.pixTol, "pixel-tol", 24, "per-channel color difference up to which pixels count as equal")
	flag.StringVar(&o.chrome, "chrome", "", "Chrome, Chromium or Edge binary (default: $CHROME_BIN, then the usual places)")
	flag.StringVar(&o.list, "list", "", "also compare the pages listed in this file, one per line; a line\n\"# name\" starts a category")
	flag.IntVar(&o.jobs, "j", 1, "pages compared at once, each with its own Chrome")
	flag.StringVar(&o.jsonOut, "json", "", "append each page's results to this JSON Lines file")
	flag.BoolVar(&o.cssAudit, "css-audit", false, "with -snapshot: parse every style sheet in both browsers and list the rules\nand declarations Chrome keeps and scout drops")
	flag.StringVar(&o.report, "report", "", "summarize a -json results file: pages ranked by difference, the computed\nstyles that differ most, what the CSS audit found, scout's page errors")
	flag.BoolVar(&o.quiet, "q", false, "print one summary line per page")
	flag.BoolVar(&o.resume, "resume", false, "skip the pages the -json file already has results for (not failures)")
	flag.BoolVar(&o.freeze, "freeze", false, "run CSS animations and transitions to their end at once in both browsers,\nso that the two screenshots do not catch them at different moments")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: pagecompare [flags] URL|FILE...")
		flag.PrintDefaults()
	}
	flag.Parse()
	font.FreeTypeSizes = runtime.GOOS == "linux" // (as the Chrome compared with)
	if o.report != "" {
		if err := report(os.Stdout, o.report, o.top); err != nil {
			fatal(err)
		}
		return
	}
	pages := pageList(flag.Args(), "")
	if o.list != "" {
		b, err := os.ReadFile(o.list)
		if err != nil {
			fatal(err)
		}
		cat := ""
		for _, l := range strings.Split(string(b), "\n") {
			l = strings.TrimSpace(l)
			switch {
			case strings.HasPrefix(l, "#"):
				cat = strings.TrimSpace(strings.TrimLeft(l, "#"))
			case l != "":
				pages = append(pages, pageList([]string{strings.Fields(l)[0]}, cat)...)
			}
		}
	}
	if o.resume && o.jsonOut != "" {
		pages = skipDone(pages, o.jsonOut)
	}
	if len(pages) == 0 {
		if o.resume {
			return
		}
		flag.Usage()
		os.Exit(2)
	}
	if _, err := fmt.Sscanf(viewport, "%dx%d", &o.w, &o.h); err != nil || o.w <= 0 || o.h <= 0 {
		fatal(fmt.Errorf("bad -viewport %q", viewport))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, o, pages); err != nil {
		fatal(err)
	}
}

// skipDone drops the pages that results file has a result for.
func skipDone(pages []listedPage, file string) []listedPage {
	b, err := os.ReadFile(file)
	if err != nil {
		return pages
	}
	done := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		var r struct{ Page, Error string }
		if json.Unmarshal([]byte(l), &r) == nil && r.Error == "" {
			done[r.Page] = true
		}
	}
	var out []listedPage
	for _, p := range pages {
		if !done[p.page] {
			out = append(out, p)
		}
	}
	return out
}

// listedPage is a page to compare and its category (-list).
type listedPage struct{ page, category string }

func pageList(pages []string, cat string) []listedPage {
	out := make([]listedPage, len(pages))
	for i, p := range pages {
		out[i] = listedPage{p, cat}
	}
	return out
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "pagecompare:", err)
	os.Exit(1)
}

func run(ctx context.Context, o options, pages []listedPage) error {
	bin, err := findChrome(o.chrome)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(o.out, 0o755); err != nil {
		return err
	}
	srv, err := newServer()
	if err != nil {
		return err
	}
	defer srv.close()
	var jsonFile *os.File
	if o.jsonOut != "" {
		if jsonFile, err = os.OpenFile(o.jsonOut, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err != nil {
			return err
		}
		defer jsonFile.Close()
	}
	fmt.Fprintf(errOut, "pagecompare: comparing with %s\n", bin)
	var mu sync.Mutex
	failed, done := 0, 0
	queue := make(chan listedPage)
	go func() {
		defer close(queue)
		for _, p := range pages {
			select {
			case queue <- p:
			case <-ctx.Done():
				return
			}
		}
	}()
	var wg sync.WaitGroup
	for w := 0; w < max(1, o.jobs); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var ch *chrome
			defer func() {
				if ch != nil {
					ch.close()
				}
			}()
			for lp := range queue {
				if ch == nil {
					if ch, err = startChrome(ctx, bin, o); err != nil {
						fmt.Fprintf(errOut, "pagecompare: starting %s: %v\n", bin, err)
						ch = nil
						return
					}
				}
				start := time.Now()
				res, err := compareOne(ctx, o, ch, srv, lp.page)
				res.Category, res.Seconds = lp.category, time.Since(start).Seconds()
				if err != nil {
					res.Error = err.Error()
					fmt.Fprintf(errOut, "pagecompare: %s: %v\n", lp.page, err)
					// a Chrome that failed may be wedged: start a new one
					ch.close()
					ch = nil
				}
				mu.Lock()
				done++
				if err != nil {
					failed++
				}
				if o.quiet {
					status := fmt.Sprintf("%5.1f%% pixels, %d boxes", res.Pixels*100, res.BoxDiffs)
					if err != nil {
						status = "failed"
					}
					fmt.Printf("[%d/%d] %s: %s\n", done, len(pages), lp.page, status)
				}
				if jsonFile != nil {
					if b, err := json.Marshal(res); err == nil {
						jsonFile.Write(append(b, '\n'))
					}
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if failed > 0 {
		return fmt.Errorf("%d of %d pages failed", failed, len(pages))
	}
	return nil
}

// compareOne compares one page, with a timeout for the whole of it.
func compareOne(ctx context.Context, o options, ch *chrome, srv *server, page string) (res pageResult, err error) {
	res.Page = page
	ctx, cancel := context.WithTimeout(ctx, 3*o.timeout+time.Minute)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return compare(ctx, o, ch, srv, page)
}

// compare renders one page in both browsers and writes the results.
func compare(ctx context.Context, o options, ch *chrome, srv *server, page string) (pageResult, error) {
	res := pageResult{Page: page}
	u, name, err := srv.pageURL(page)
	if err != nil {
		return res, err
	}
	res.Name = name
	var sn snap
	if o.snapshot {
		sn, err = snapshot(ctx, o, u)
		if err != nil {
			return res, fmt.Errorf("snapshot: %v", err)
		}
		if o.freeze {
			sn.html = freezeHTML(sn.html)
		}
		os.WriteFile(filepath.Join(o.out, name+"-snapshot.html"), []byte(sn.html), 0o644)
		u = srv.add("/"+name+".html", sn.html)
		o.noJS = true // nothing left to run, and both must stay as loaded
		res.Sheets = sn.sheets
		for _, e := range sn.errors {
			res.ScoutErrors = append(res.ScoutErrors, e.msg)
		}
	}

	type side struct {
		shot   []byte
		dump   string
		errors []pageError
		err    error
	}
	var pd, cd side
	var wg sync.WaitGroup
	wg.Add(1)
	pp := newScout(o)
	defer pp.close()
	go func() { // scout
		defer wg.Done()
		if pd.err = pp.load(ctx, o, u); pd.err != nil {
			return
		}
		if o.font != "" {
			pp.eval(fontJS(o.font))
		}
		if o.freeze && !o.snapshot {
			pp.eval(freezeJS)
		}
		if pd.shot, pd.err = pp.screenshot(ctx, o); pd.err != nil {
			return
		}
		pd.dump, pd.err = pp.eval(dumpJS)
		pd.errors = pp.pageErrors()
	}()
	func() { // Chrome
		if cd.err = ch.load(ctx, o, u); cd.err != nil {
			return
		}
		if o.font != "" {
			ch.eval(ctx, fontJS(o.font))
		}
		if o.freeze && !o.snapshot {
			ch.eval(ctx, freezeJS)
		}
		if cd.shot, cd.err = ch.screenshot(ctx, o); cd.err != nil {
			return
		}
		cd.dump, cd.err = ch.eval(ctx, dumpJS)
		cd.errors = ch.pageErrors()
	}()
	wg.Wait()
	if pd.err != nil {
		return res, fmt.Errorf("scout: %v", pd.err)
	}
	if cd.err != nil {
		return res, fmt.Errorf("chrome: %v", cd.err)
	}
	if o.cssAudit && o.snapshot {
		res.CSS = auditSheets(ctx, ch, pp, sn.sheets)
	}

	base := filepath.Join(o.out, name)
	os.WriteFile(base+"-scout.png", pd.shot, 0o644)
	os.WriteFile(base+"-chrome.png", cd.shot, 0o644)
	share, img, err := pixelDiff(pd.shot, cd.shot, o.pixTol)
	if err != nil {
		return res, err
	}
	f, err := os.Create(base + ".png")
	if err != nil {
		return res, err
	}
	err = png.Encode(f, img)
	f.Close()
	if err != nil {
		return res, err
	}

	pe, err := parseDump(pd.dump)
	if err != nil {
		return res, fmt.Errorf("scout element dump: %v", err)
	}
	ce, err := parseDump(cd.dump)
	if err != nil {
		return res, fmt.Errorf("chrome element dump: %v", err)
	}
	diffs, mismatched, missing := diffBoxes(pe, ce, o.tol)
	res.Pixels, res.ScoutElems, res.ChromeElems = share, len(pe), len(ce)
	res.BoxDiffs, res.Mismatched, res.Missing = len(diffs), mismatched, missing
	for i, d := range diffs {
		if i == 300 {
			break
		}
		res.Diffs = append(res.Diffs, diffJSON{Path: d.e.Path, Sel: d.e.Sel, Depth: d.depth, Score: d.score,
			Scout: d.e.Rect, Chrome: d.c.Rect, Styles: d.styles})
	}
	if !o.snapshot {
		for _, e := range pd.errors {
			res.ScoutErrors = append(res.ScoutErrors, e.msg)
		}
	}

	var sb strings.Builder
	mode := []string{}
	if o.snapshot {
		mode = append(mode, "snapshot")
	} else if o.noJS {
		mode = append(mode, "no-js")
	}
	if o.font != "" {
		mode = append(mode, "font "+o.font)
	}
	fmt.Fprintf(&sb, "%s", page)
	if len(mode) > 0 {
		fmt.Fprintf(&sb, " (%s)", strings.Join(mode, ", "))
	}
	fmt.Fprintf(&sb, "\n  pixels: %.1f%% differ\n", share*100)
	fmt.Fprintf(&sb, "  elements: scout %d, chrome %d; %d boxes differ by more than %gpx", len(pe), len(ce), len(diffs), o.tol)
	if mismatched > 0 || missing > 0 {
		fmt.Fprintf(&sb, "; DOMs differ (%d tag mismatches, %d elements only in scout)", mismatched, missing)
	}
	sb.WriteString("\n")
	if len(pd.errors)+len(cd.errors) > 0 {
		fmt.Fprintf(&sb, "  page errors: scout %d, chrome %d\n", len(pd.errors), len(cd.errors))
		inChrome := map[string]bool{}
		for _, e := range cd.errors {
			inChrome[e.msg] = true
		}
		for _, e := range pd.errors {
			if inChrome[e.msg] {
				continue
			}
			fmt.Fprintf(&sb, "    scout only: %s\n", e.msg)
			for i, l := range strings.Split(strings.TrimSpace(e.stack), "\n") {
				if i == 3 || l == "" {
					break
				}
				fmt.Fprintf(&sb, "      %s\n", strings.TrimSpace(l))
			}
		}
	}
	var full strings.Builder
	full.WriteString(sb.String())
	for i, d := range diffs {
		line := d.String() + "\n"
		full.WriteString(line)
		if i < o.top {
			sb.WriteString(line)
		}
	}
	if len(diffs) > o.top {
		fmt.Fprintf(&sb, "  … %d more in %s-boxes.txt\n", len(diffs)-o.top, base)
	}
	fmt.Fprintf(&sb, "  wrote %s.png (scout | Chrome | differences)\n", base)
	if a := res.CSS; a != nil {
		fmt.Fprintf(&sb, "  css audit: %d sheets; rules chrome %d, scout %d (%d dropped); declarations chrome %d, scout %d (%d dropped)\n",
			a.Sheets, a.ChromeRules, a.ScoutRules, len(a.Dropped), a.ChromeDecls, a.ScoutDecls, len(a.DroppedDecl))
		for i, d := range a.DroppedDecl {
			if i == 10 {
				fmt.Fprintf(&sb, "    … %d more dropped declarations\n", len(a.DroppedDecl)-10)
				break
			}
			fmt.Fprintf(&sb, "    dropped %s: %s  (in %s)\n", d.Prop, d.Chrome, d.Rule)
		}
	}
	os.WriteFile(base+"-boxes.txt", []byte(full.String()), 0o644)
	if !o.quiet {
		fmt.Print(sb.String())
	}
	return res, nil
}

// freezeCSS runs animations and transitions to their end at once.
const freezeCSS = "*, *::before, *::after { animation-duration: 0s !important; animation-delay: 0s !important; " +
	"animation-iteration-count: 1 !important; transition-duration: 0s !important; transition-delay: 0s !important }"

var freezeJS = `(() => { const s = document.createElement('style'); s.textContent = ` + strconv.Quote(freezeCSS) +
	`; (document.head || document.documentElement).append(s); return '' })()`

// freezeHTML puts freezeCSS at the start of a snapshot's <head>.
func freezeHTML(html string) string {
	style := "<style>" + freezeCSS + "</style>"
	if m := headRE.FindStringIndex(html); m != nil {
		return html[:m[1]] + style + html[m[1]:]
	}
	if m := htmlRE.FindStringIndex(html); m != nil { // after the doctype, not before (quirks)
		return html[:m[1]] + style + html[m[1]:]
	}
	return html
}

var (
	headRE = regexp.MustCompile(`(?i)<head(\s[^>]*)?>`)
	htmlRE = regexp.MustCompile(`(?i)<html(\s[^>]*)?>`)
)

func fontJS(family string) string {
	css := "*, *::before, *::after { font-family: " + strconv.Quote(family) + ", sans-serif !important }"
	return `(() => { const s = document.createElement('style'); s.textContent = ` + strconv.Quote(css) +
		`; (document.head || document.documentElement).append(s); return '' })()`
}

// ---------------------------------------------------------------------------
// Local server: snapshots, and local files (served over http so both
// browsers see the same origin rules).

type server struct {
	ln    net.Listener
	mu    sync.Mutex
	pages map[string]string
	files map[string]string // URL path prefix -> directory
}

func newServer() (*server, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &server{ln: ln, pages: map[string]string{}, files: map[string]string{}}
	go http.Serve(ln, s)
	return s, nil
}

func (s *server) close() { s.ln.Close() }

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	html, ok := s.pages[r.URL.Path]
	var dir, prefix string
	for p, d := range s.files {
		if strings.HasPrefix(r.URL.Path, p) {
			dir, prefix = d, p
		}
	}
	s.mu.Unlock()
	if ok {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, html)
		return
	}
	if dir != "" {
		http.StripPrefix(prefix, http.FileServer(http.Dir(dir))).ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
}

func (s *server) add(path, html string) string {
	s.mu.Lock()
	s.pages[path] = html
	s.mu.Unlock()
	return "http://" + s.ln.Addr().String() + path
}

var nameRE = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// pageURL returns the URL both browsers load for a command-line page, and
// a file name for its results.
func (s *server) pageURL(page string) (string, string, error) {
	if st, err := os.Stat(page); err == nil && !st.IsDir() {
		abs, err := filepath.Abs(page)
		if err != nil {
			return "", "", err
		}
		s.mu.Lock()
		prefix := fmt.Sprintf("/f%d/", len(s.files))
		s.files[prefix] = filepath.Dir(abs)
		s.mu.Unlock()
		name := strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))
		return "http://" + s.ln.Addr().String() + prefix + url.PathEscape(filepath.Base(abs)), name, nil
	}
	if !strings.Contains(page, "://") {
		page = "https://" + page
	}
	u, err := url.Parse(page)
	if err != nil {
		return "", "", err
	}
	name := strings.Trim(nameRE.ReplaceAllString(u.Host+u.Path, "_"), "_.")
	if name == "" {
		name = "page"
	}
	return u.String(), name, nil
}
