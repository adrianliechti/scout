// Command wpttest runs web-platform-tests (https://web-platform-tests.org)
// testharness.js tests or visual reference tests against scout.
//
// The tests are not vendored. It needs a WPT checkout (-dir or WPT_DIR) with
// a MANIFEST.json (./wpt manifest) and a running WPT server for it:
//
//	./wpt serve --config test/wpttest/serve-config.json --no-websocket-h3
//
// That config binds to 127.0.0.1 and skips the server's subdomain check, so
// no hosts file is needed. This runner dials the valid WPT hosts on
// 127.0.0.1 itself and trusts WPT's test CA for HTTPS.
//
// Results are collected the way wptrunner does it: the runner serves its own
// /resources/testharnessreport.js, which turns off testharness's output and
// timeout and stores the completion results in the page. The runner applies
// WPT's timeouts (10s, or 60s for timeout=long) and then calls testharness's
// timeout() so that a slow test still reports its subtests.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/wire"
	"github.com/adrianliechti/scout/webdriver"
)

// defaultDirs is the "basic" set: the parts of the platform scout implements
// (DOM, HTML, networking, storage, workers, events, CSSOM and selectors).
var defaultDirs = []string{
	"dom", "html", "url", "encoding", "webidl", "console", "FileAPI", "xhr",
	"fetch", "cors", "beacon", "streams", "compression", "websockets",
	"eventsource", "webstorage", "storage", "IndexedDB", "WebCryptoAPI",
	"workers", "webmessaging", "uievents", "shadow-dom", "custom-elements",
	"domparsing", "domxpath", "hr-time", "user-timing", "performance-timeline",
	"intersection-observer", "resize-observer", "navigation-api", "cookies",
	"selection", "mimesniff", "css/selectors", "css/cssom", "css/cssom-view",
	"js", "urlpattern", "xml", "infrastructure",
}

// outOfScope are parts of the default directories that are not "basic":
// process-isolation and embedding policies, and media playback (scout has
// no audio or video decoding).
var outOfScope = []string{
	"html/cross-origin-opener-policy/",
	"html/cross-origin-embedder-policy/",
	"html/document-isolation-policy/",
	"html/anonymous-iframe/",
	"html/semantics/embedded-content/media-elements/",
	"infrastructure/reftest/",
	"infrastructure/crashtests/",
	"infrastructure/print/",
}

// intlRE matches internationalization and right-to-left tests: text
// direction and bidi, vertical writing modes, lang, ruby, IDNA, legacy CJK
// encodings and non-UTF-8 query encoding. ("bidi" under
// infrastructure/testdriver is WebDriver BiDi; see isIntl.)
var intlRE = regexp.MustCompile(`(?i)((^|[^a-z])rtl([^a-z]|$)|unicode-bidi|(^|[^a-z])bidi([^a-z]|$)|(^|[^a-z])bd[io]([^a-z]|$)|(^|[^a-z])dir([^a-z]|name|$)|(text|state|measure|slot|rtl)[.-]direction|i18n|intl|idna|toascii|punycode|writing-mode|vertical-(rl|lr)|[^a-z]v[lr]l[^a-z]|sideways|(^|[^a-z])lang([^a-z]|$)|ruby|legacy-mb|gb18030|gbk|big5|euc-|shift_?jis|iso-?2022|query-encoding)`)

func isIntl(url string) bool {
	return !strings.HasPrefix(url, "/infrastructure/testdriver/") && intlRE.MatchString(url)
}

// testharnessreport replaces WPT's /resources/testharnessreport.js.
const testharnessreport = `(function () {
  try {
    if (window.opener && "testharness_properties" in window.opener) {
      setup(JSON.parse(JSON.stringify(window.opener.testharness_properties)));
    }
  } catch (e) {}
  setup({output: false, explicit_timeout: true});
  var S = ["PASS", "FAIL", "TIMEOUT", "NOTRUN", "PRECONDITION_FAILED"];
  var H = ["OK", "ERROR", "TIMEOUT", "PRECONDITION_FAILED"];
  add_completion_callback(function (tests, status) {
    window.__wptResults = JSON.stringify({
      status: H[status.status] || String(status.status),
      message: status.message || null,
      stack: status.stack || null,
      subtests: tests.map(function (t) {
        return {name: String(t.name), status: S[t.status] || String(t.status), message: t.message || null};
      })
    });
  });
})();
`

type subtest struct {
	Name    string  `json:"name"`
	Status  string  `json:"status"`
	Message *string `json:"message"`
}

type testResult struct {
	Test     string    `json:"test"`
	Status   string    `json:"status"`
	Message  *string   `json:"message"`
	Subtests []subtest `json:"subtests"`
	Duration int64     `json:"duration"`
}

type testCase struct {
	path      string // file in the checkout
	url       string // path + query, as in the manifest
	long      bool
	testdrive bool
	refs      *referenceSet
}

func main() {
	dir := flag.String("dir", os.Getenv("WPT_DIR"), "WPT checkout with MANIFEST.json (or set WPT_DIR)")
	dirs := flag.String("dirs", strings.Join(defaultDirs, ","), "comma-separated test directories to run")
	reftest := flag.Bool("reftest", false, "compare rendered pages with the visual references in the WPT manifest")
	all := flag.Bool("all", false, "run all tests of the selected kind including intl (overrides -dirs)")
	filter := flag.String("run", "", "only run tests whose URL matches this regexp")
	skip := flag.String("skip", "", "skip tests whose URL matches this regexp")
	withIntl := flag.Bool("intl", false, "include internationalization and RTL tests")
	jobs := flag.Int("j", runtime.NumCPU()*2, "tests to run in parallel")
	mult := flag.Float64("timeout-multiplier", 1, "multiplier for WPT's 10s/60s test timeouts")
	jsonOut := flag.String("json", "", "write a wptreport.json to this file")
	list := flag.Bool("list", false, "list the selected tests and exit")
	verbose := flag.Bool("v", false, "print every test and failing subtest")
	offset := flag.Int("offset", 0, "skip this many selected URLs before applying -n")
	limit := flag.Int("n", 0, "run at most this many tests (0: all)")
	host := flag.String("host", "web-platform.test", "the WPT server's browser_host")
	summary := flag.Bool("summary", false, "print the summary of the wptreport.json files given as arguments and exit")
	extra := flag.String("url", "", "debug: also run these comma-separated test URLs (paths on the WPT server) even if the manifest lacks them")
	cpuProfile := flag.String("cpuprofile", "", "debug: write a CPU profile of the run to this file")
	memProfile := flag.String("memprofile", "", "debug: write a heap profile (after a GC) at the end of the run to this file")
	useWebDriver := flag.Bool("webdriver", true, "run tests that use testdriver.js in WebDriver sessions, which perform its commands")
	flag.Parse()
	if *offset < 0 || *limit < 0 || *jobs < 1 {
		fmt.Fprintln(os.Stderr, "wpttest: -offset and -n must be non-negative and -j must be positive")
		os.Exit(2)
	}
	// Sixteen browsers make a lot of garbage between collections: a soft
	// limit keeps the runner's heap from growing to twice its live size.
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(4 << 30)
	}
	if *dir == "" {
		fmt.Fprintln(os.Stderr, "wpttest: set -dir or WPT_DIR to a WPT checkout")
		os.Exit(2)
	}
	root, err := filepath.Abs(*dir)
	if err != nil {
		fatal(err)
	}

	if *reftest && *extra != "" {
		fatal(fmt.Errorf("-reftest needs manifest references, use -run instead of -url"))
	}
	tests, err := loadManifest(filepath.Join(root, "MANIFEST.json"), *all || *summary, *reftest)
	if err != nil {
		fatal(err)
	}
	if *summary {
		if err := summarizeReports(os.Stdout, tests, flag.Args()); err != nil {
			fatal(err)
		}
		return
	}
	var inc []string
	for _, d := range strings.Split(*dirs, ",") {
		if d = strings.Trim(strings.TrimSpace(d), "/"); d != "" {
			inc = append(inc, d+"/")
		}
	}
	var runRE, skipRE *regexp.Regexp
	if *filter != "" {
		runRE = regexp.MustCompile(*filter)
	}
	if *skip != "" {
		skipRE = regexp.MustCompile(*skip)
	}
	var selected []testCase
	nIntl, nScope := 0, 0
	for _, t := range tests {
		if !*all {
			if !hasAnyPrefix(t.path, inc) {
				continue
			}
			if hasAnyPrefix(t.path, outOfScope) {
				nScope++
				continue
			}
			if !*withIntl && isIntl(t.url) {
				nIntl++
				continue
			}
		}
		if runRE != nil && !runRE.MatchString(t.url) || skipRE != nil && skipRE.MatchString(t.url) {
			continue
		}
		selected = append(selected, t)
	}
	for _, u := range strings.Split(*extra, ",") {
		if u = strings.TrimSpace(u); u != "" {
			if !strings.HasPrefix(u, "/") {
				u = "/" + u
			}
			p, _, _ := strings.Cut(u, "?")
			p = strings.TrimPrefix(p, "/")
			// testdriver.js use, as the manifest would record it
			src, _ := os.ReadFile(filepath.Join(*dir, filepath.FromSlash(p)))
			selected = append(selected, testCase{path: p, url: u, testdrive: bytes.Contains(src, []byte("/resources/testdriver.js"))})
		}
	}
	selected = selected[min(*offset, len(selected)):]
	if *limit > 0 && len(selected) > *limit {
		selected = selected[:*limit]
	}
	if *list {
		for _, t := range selected {
			fmt.Println(t.url)
		}
		fmt.Fprintf(os.Stderr, "%d tests (%d intl/rtl and %d out-of-scope excluded)\n", len(selected), nIntl, nScope)
		return
	}
	fmt.Fprintf(os.Stderr, "wpttest: %d tests (%d intl/rtl and %d out-of-scope excluded), %d jobs\n", len(selected), nIntl, nScope, *jobs)
	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			fatal(err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			fatal(err)
		}
		defer pprof.StopCPUProfile()
	}

	transport, err := newTransport(root, *host)
	if err != nil {
		fatal(err)
	}
	if err := checkServer(transport, *host); err != nil {
		fatal(fmt.Errorf("WPT server not reachable (run ./wpt serve --config test/wpttest/serve-config.json --no-websocket-h3): %w", err))
	}

	wd := webdriver.NewServer(webdriver.Options{Browser: browser.Options{
		UserAgent:         scout.ChromeUserAgent, // (the tests of client hints need them)
		NavigationTimeout: time.Duration(float64(65*time.Second) * *mult),
		ScriptTimeout:     time.Duration(float64(60*time.Second) * *mult),
		Transport:         transport,
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		ViewportWidth:     800,
		ViewportHeight:    600,
		LoadImages:        true,
		LoadFonts:         true,
	}})
	defer wd.Close()

	if *memProfile != "" {
		defer func() {
			runtime.GC()
			f, err := os.Create(*memProfile)
			if err != nil {
				fatal(err)
			}
			defer f.Close()
			_ = pprof.WriteHeapProfile(f)
		}()
	}

	results := make([]testResult, len(selected))
	var next, done atomic.Int64
	var wg sync.WaitGroup
	start := time.Now()
	var outMu sync.Mutex
	for w := 0; w < max(1, *jobs); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1) - 1)
				if i >= len(selected) {
					return
				}
				t := selected[i]
				timeout := 10 * time.Second
				if t.long {
					timeout = 60 * time.Second
				}
				timeout = time.Duration(float64(timeout) * *mult)
				var r testResult
				if t.refs != nil {
					r = runReference(t, testURL(t, *host), timeout, transport)
				} else if t.testdrive && *useWebDriver {
					r = runOneWebDriver(t, testURL(t, *host), timeout, wd)
				} else {
					r = runOne(t, testURL(t, *host), timeout, transport, *verbose)
				}
				results[i] = r
				n := done.Add(1)
				outMu.Lock()
				if *verbose {
					printResult(r)
				} else if n%100 == 0 || int(n) == len(selected) {
					fmt.Fprintf(os.Stderr, "\r%d/%d tests (%s)", n, len(selected), time.Since(start).Round(time.Second))
				}
				outMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if !*verbose {
		fmt.Fprintln(os.Stderr)
	}
	summarize(os.Stdout, selected, results, time.Since(start))
	if *jsonOut != "" {
		b, _ := json.Marshal(map[string]any{
			"run_info":   map[string]any{"product": "scout", "os": runtime.GOOS},
			"time_start": start.UnixMilli(),
			"time_end":   time.Now().UnixMilli(),
			"results":    results,
		}, wire.Encode)
		if err := os.WriteFile(*jsonOut, b, 0o644); err != nil {
			fatal(err)
		}
	}
}

// loadManifest returns browser or reference tests from a version 9 MANIFEST.json,
// minus the jsshell and ShadowRealm scopes, which browsers do not run, and
// the WebSocket-over-HTTP/3 variants, which need wpt serve's optional QUIC
// server.
func loadManifest(path string, includeTest262, reftest bool) ([]testCase, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w (generate it with ./wpt manifest)", err)
	}
	var m struct {
		Version int                       `json:"version"`
		Items   map[string]jsontext.Value `json:"items"`
	}
	if err := json.Unmarshal(b, &m, wire.Decode); err != nil {
		return nil, err
	}
	if m.Version != 9 {
		return nil, fmt.Errorf("manifest version %d, want 9", m.Version)
	}
	var out []testCase
	var walk func(prefix string, raw jsontext.Value) error
	walk = func(prefix string, raw jsontext.Value) error {
		var node map[string]jsontext.Value
		if err := json.Unmarshal(raw, &node, wire.Decode); err != nil {
			return err
		}
		for name, v := range node {
			p := prefix + name
			if len(v) > 0 && v[0] == '{' {
				if err := walk(p+"/", v); err != nil {
					return err
				}
				continue
			}
			var entries []jsontext.Value
			if err := json.Unmarshal(v, &entries, wire.Decode); err != nil {
				return err
			}
			if len(entries) < 1 {
				return fmt.Errorf("%s: missing file hash", p)
			}
			for _, e := range entries[1:] { // entries[0] is the file hash
				var item []jsontext.Value
				if err := json.Unmarshal(e, &item, wire.Decode); err != nil || len(item) < 2 {
					return fmt.Errorf("%s: bad item", p)
				}
				var u *string
				_ = json.Unmarshal(item[0], &u, wire.Decode)
				var extras struct {
					Timeout    string `json:"timeout"`
					Testdriver bool   `json:"testdriver"`
					JSShell    bool   `json:"jsshell"`
				}
				if err := json.Unmarshal(item[len(item)-1], &extras, wire.Decode); err != nil {
					return fmt.Errorf("%s: bad metadata: %w", p, err)
				}
				tc := testCase{path: p, url: "/" + p, long: extras.Timeout == "long", testdrive: extras.Testdriver}
				if u != nil {
					tc.url = "/" + strings.TrimPrefix(*u, "/")
				}
				if reftest {
					var err error
					tc.refs, err = parseReferences(item)
					if err != nil {
						return fmt.Errorf("%s: %w", p, err)
					}
				}
				if extras.JSShell || strings.Contains(tc.url, ".shadowrealm") || strings.Contains(tc.url, "wpt_flags=websocket-h3") {
					continue
				}
				out = append(out, tc)
			}
		}
		return nil
	}
	// WPT serves Test262 as generated testharness pages. Use the manifest
	// URL for each one, not the path of its JavaScript source.
	kinds := []string{"testharness"}
	if reftest {
		kinds = []string{"reftest"}
	} else if includeTest262 {
		kinds = append(kinds, "test262")
	}
	for _, kind := range kinds {
		if raw, ok := m.Items[kind]; ok {
			if err := walk("", raw); err != nil {
				return nil, err
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].url < out[j].url })
	return out, nil
}

// testURL picks the origin wptrunner would use: https for .https. and
// service-worker tests, the h2 server for .h2., and www. for .www..
func testURL(t testCase, host string) string {
	u, _ := url.Parse(t.url)
	base := u.Path[strings.LastIndexByte(u.Path, '/')+1:]
	flags := map[string]bool{}
	if parts := strings.Split(base, "."); len(parts) > 2 {
		for _, f := range parts[1 : len(parts)-1] {
			flags[f] = true
		}
	}
	for _, f := range u.Query()["wpt_flags"] {
		flags[f] = true
	}
	scheme, port := "http", 8000
	switch {
	case flags["h2"]:
		scheme, port = "https", 9000
	case flags["https"] || flags["serviceworker"] || flags["serviceworker-module"]:
		scheme, port = "https", 8443
	}
	if flags["www"] {
		host = "www." + host
	}
	// Variants can hold spaces ("?timeout hit before load"): encode them
	// as a browser's address bar would.
	enc := strings.NewReplacer(" ", "%20", `"`, "%22", "<", "%3C", ">", "%3E").Replace(t.url)
	return fmt.Sprintf("%s://%s:%d%s", scheme, host, port, enc)
}

func runOne(t testCase, rawURL string, timeout time.Duration, transport http.RoundTripper, verbose bool) (res testResult) {
	start := time.Now()
	res.Test = t.url
	defer func() {
		res.Duration = time.Since(start).Milliseconds()
		if r := recover(); r != nil {
			res.Status = "CRASH"
			res.Message = ptr(fmt.Sprintf("panic: %v", r))
		}
	}()
	logger := slog.New(slog.DiscardHandler)
	if verbose {
		logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	b := browser.New(browser.Options{
		UserAgent: scout.ChromeUserAgent,
		// Each test gets a fresh private cache, including its workers and
		// frames. Cache modes and resource reuse need the HTTP cache.
		Cache:             browser.MemoryCache(),
		NavigationTimeout: timeout + 5*time.Second,
		ScriptTimeout:     timeout,
		Transport:         transport,
		Logger:            logger,
		ViewportWidth:     800,
		ViewportHeight:    600,
		LoadImages:        true,
		LoadFonts:         true,
	})
	defer b.Close()
	p := b.NewPage()
	p.SetDialogBehavior(true, "")
	var logMu sync.Mutex
	var logs []string
	if verbose {
		unsub := p.Subscribe(func(ev browser.Event) {
			logMu.Lock()
			defer logMu.Unlock()
			switch e := ev.(type) {
			case browser.ConsoleEvent:
				logs = append(logs, "console."+e.Level+": "+firstLine(e.Text))
			case browser.ExceptionEvent:
				logs = append(logs, "exception: "+firstLine(e.Message))
			}
		})
		defer unsub()
		defer func() {
			logMu.Lock()
			defer logMu.Unlock()
			if len(logs) > 0 && res.Status != "OK" {
				if len(logs) > 20 {
					logs = append(logs[:20], fmt.Sprintf("... %d more", len(logs)-20))
				}
				m := ""
				if res.Message != nil {
					m = *res.Message
				}
				res.Message = ptr(m + "\n    " + strings.Join(logs, "\n    "))
			}
		}()
	}

	committed := make(chan error, 1)
	p.StartNavigation(rawURL, "", func(_ string, err error) { committed <- err })

	// do runs fn on the page's event loop, giving up after wait: a page
	// whose scripts keep the loop busy must not block the runner.
	do := func(wait time.Duration, fn func(c *browser.Context)) bool {
		done := make(chan error, 1)
		go func() { done <- p.Do(fn) }()
		select {
		case err := <-done:
			return err == nil
		case <-time.After(wait):
			return false
		}
	}
	collect := func() string {
		var s string
		if !do(time.Second, func(c *browser.Context) {
			if v, err := c.Evaluate("typeof window.__wptResults === 'string' ? window.__wptResults : ''"); err == nil {
				s = v.String()
			}
		}) {
			// The page task may still run after the deadline. Only read
			// its result after Do confirms the task has finished.
			return ""
		}
		return s
	}
	deadline := time.Now().Add(timeout)
	timedOut := false
	for {
		select {
		case <-p.Done():
			// A closed page will never run another collection task.
			res.Status, res.Message = "ERROR", ptr("page closed before reporting results")
			if p.Crashed() {
				res.Status, res.Message = "CRASH", ptr("page event loop failed before reporting results")
			}
			res.Subtests = []subtest{}
			return
		case err := <-committed:
			if err != nil && !p.Closed() {
				res.Status = "ERROR"
				res.Message = ptr("navigate: " + err.Error())
				return
			}
		default:
		}
		if s := collect(); s != "" {
			var r struct {
				Status   string    `json:"status"`
				Message  *string   `json:"message"`
				Subtests []subtest `json:"subtests"`
			}
			if err := json.Unmarshal([]byte(s), &r, wire.Decode); err != nil {
				res.Status = "ERROR"
				res.Message = ptr("bad results: " + err.Error())
				return
			}
			res.Status, res.Message, res.Subtests = r.Status, r.Message, r.Subtests
			if timedOut {
				res.Status = "TIMEOUT"
			}
			if res.Subtests == nil {
				res.Subtests = []subtest{}
			}
			return
		}
		now := time.Now()
		if !timedOut && now.After(deadline) {
			// Like wptrunner: end the test, keeping the subtests that ran.
			timedOut = true
			go do(15*time.Second, func(c *browser.Context) {
				_, _ = c.Evaluate("typeof timeout === 'function' && timeout()")
			})
			deadline = now.Add(15 * time.Second)
			continue
		}
		if timedOut && now.After(deadline) {
			// The page never reported: stop its scripts so that the
			// browser can close.
			for _, pg := range b.Pages() {
				pg.Freeze()
			}
			res.Status = "TIMEOUT"
			why := "harness never completed"
			if !do(time.Second, func(*browser.Context) {}) {
				why = "event loop busy"
			}
			res.Message = ptr("runner: no results after testharness timeout (" + why + ")")
			res.Subtests = []subtest{}
			fmt.Fprintf(os.Stderr, "\nwpttest: unresponsive: %s\n", t.url)
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// newTransport dials valid WPT hosts on 127.0.0.1, trusts WPT's CA and
// serves the runner's testharnessreport.js. Other hosts do not resolve, so
// tests cannot reach the internet.
func newTransport(root, host string) (http.RoundTripper, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	ca, err := os.ReadFile(filepath.Join(root, "tools", "certs", "cacert.pem"))
	if err != nil {
		return nil, err
	}
	pool.AppendCertsFromPEM(ca)
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	base := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			h, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			h = strings.ToLower(strings.TrimSuffix(h, "."))
			if !isWPTHost(h, host) {
				return nil, &net.DNSError{Err: "no such host", Name: h, IsNotFound: true}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
		},
		TLSClientConfig:   &tls.Config{RootCAs: pool},
		ForceAttemptHTTP2: true,
		// This transport is shared across tests. Bound simultaneous sockets
		// as well as idle ones so pages issuing hundreds of fetches at once
		// do not overflow the local server's listen queue.
		MaxConnsPerHost:     64,
		MaxIdleConnsPerHost: 64,
		IdleConnTimeout:     30 * time.Second,
	}
	return &reportTransport{base: base, host: host}, nil
}

func isWPTHost(h, host string) bool {
	// WPT's serve.py explicitly puts these subdomains in not_subdomains.
	// Tests rely on a DNS failure even when the parent domain is valid.
	if strings.HasPrefix(h, "nonexistent.") || strings.Contains(h, ".nonexistent.") {
		return false
	}
	return h == "localhost" || h == "127.0.0.1" || h == host || strings.HasSuffix(h, "."+host) ||
		h == "not-"+host || strings.HasSuffix(h, ".not-"+host)
}

type reportTransport struct {
	base http.RoundTripper
	host string
}

func (t *reportTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body string
	switch req.URL.Path {
	case "/resources/testharnessreport.js":
		body = testharnessreport
	case "/resources/testdriver-vendor.js":
		body = testdriverVendor
	}
	if body != "" && isWPTHost(strings.ToLower(req.URL.Hostname()), t.host) {
		if req.Body != nil {
			req.Body.Close()
		}
		return &http.Response{
			Status:        "200 OK",
			StatusCode:    200,
			Proto:         "HTTP/1.1",
			ProtoMajor:    1,
			ProtoMinor:    1,
			Header:        http.Header{"Content-Type": {"text/javascript; charset=utf-8"}, "Cache-Control": {"no-cache"}},
			Body:          io.NopCloser(strings.NewReader(body)),
			ContentLength: int64(len(body)),
			Request:       req,
		}, nil
	}
	return t.base.RoundTrip(req)
}

func checkServer(rt http.RoundTripper, host string) error {
	c := &http.Client{Transport: rt, Timeout: 5 * time.Second}
	for _, u := range []string{"http://" + host + ":8000/resources/testharness.js", "https://" + host + ":8443/resources/testharness.js"} {
		resp, err := c.Get(u)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("%s: %s", u, resp.Status)
		}
	}
	return nil
}

func printResult(r testResult) {
	pass, total := 0, len(r.Subtests)
	for _, s := range r.Subtests {
		if s.Status == "PASS" {
			pass++
		}
	}
	line := fmt.Sprintf("%-7s %s %d/%d (%dms)", r.Status, r.Test, pass, total, r.Duration)
	if r.Message != nil && r.Status != "OK" {
		line += ": " + firstLine(*r.Message)
	}
	fmt.Println(line)
	for _, s := range r.Subtests {
		if s.Status != "PASS" {
			msg := ""
			if s.Message != nil {
				msg = ": " + firstLine(*s.Message)
			}
			fmt.Printf("    %s %s%s\n", s.Status, s.Name, msg)
		}
	}
}

// summarize prints, per directory, how many test files ran to completion
// and how many subtests passed. A test file with no subtests (a single-test
// file) counts its harness status as one subtest, as wpt.fyi does.
func summarize(w io.Writer, tests []testCase, results []testResult, elapsed time.Duration) {
	type agg struct {
		tests, ok, timeout, errs, crash, td int
		pass, total                         int
		allPass                             int
	}
	groups := map[string]*agg{}
	var all agg
	key := func(p string) string {
		parts := strings.Split(p, "/")
		if (parts[0] == "html" || parts[0] == "css") && len(parts) > 2 {
			return parts[0] + "/" + parts[1]
		}
		return parts[0]
	}
	for i, r := range results {
		k := key(tests[i].path)
		g := groups[k]
		if g == nil {
			g = &agg{}
			groups[k] = g
		}
		for _, a := range []*agg{g, &all} {
			a.tests++
			switch r.Status {
			case "OK", "PASS", "FAIL":
				a.ok++
			case "TIMEOUT":
				a.timeout++
			case "CRASH":
				a.crash++
			default:
				a.errs++
			}
			if tests[i].testdrive {
				a.td++
			}
			p, n := 0, len(r.Subtests)
			for _, s := range r.Subtests {
				if s.Status == "PASS" {
					p++
				}
			}
			if n == 0 {
				n = 1
				if r.Status == "OK" || r.Status == "PASS" {
					p = 1
				}
			}
			a.pass += p
			a.total += n
			if p == n && (r.Status == "OK" || r.Status == "PASS") {
				a.allPass++
			}
		}
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprintf(w, "\n%-34s %6s %6s %6s %6s %6s %9s %9s %7s\n", "directory", "tests", "ok", "t/o", "err", "crash", "all-pass", "subtests", "pass%")
	row := func(name string, a *agg) {
		fmt.Fprintf(w, "%-34s %6d %6d %6d %6d %6d %9d %9s %6.1f%%\n", name, a.tests, a.ok, a.timeout, a.errs, a.crash, a.allPass,
			fmt.Sprintf("%d/%d", a.pass, a.total), 100*float64(a.pass)/float64(max(1, a.total)))
	}
	for _, k := range keys {
		row(k, groups[k])
	}
	row("TOTAL", &all)
	fmt.Fprintf(w, "\n%d tests in %s; %d of them need testdriver (user input automation)\n", all.tests, elapsed.Round(time.Second), all.td)
}

// summarizeReports merges wptreport.json files (from runs of separate
// directories) into one summary.
func summarizeReports(w io.Writer, manifest []testCase, files []string) error {
	byURL := make(map[string]testCase, len(manifest))
	for _, t := range manifest {
		byURL[t.url] = t
	}
	var tests []testCase
	var results []testResult
	var elapsed time.Duration
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		var rep struct {
			Start   int64        `json:"time_start"`
			End     int64        `json:"time_end"`
			Results []testResult `json:"results"`
		}
		if err := json.Unmarshal(b, &rep, wire.Decode); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		elapsed += time.Duration(rep.End-rep.Start) * time.Millisecond
		for _, r := range rep.Results {
			t, ok := byURL[r.Test]
			if !ok {
				t = testCase{path: strings.TrimPrefix(r.Test, "/"), url: r.Test}
			}
			tests = append(tests, t)
			results = append(results, r)
		}
	}
	summarize(w, tests, results, elapsed)
	return nil
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 && !strings.Contains(s, "\n    ") {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

func ptr(s string) *string { return &s }

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "wpttest:", err)
	os.Exit(1)
}
