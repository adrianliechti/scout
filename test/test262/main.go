// Command test262 runs the ECMAScript conformance suite (tc39/test262,
// BSD-3) against scout/js:
//
//	CGO_ENABLED=0 go run ./test/test262 -dir /path/to/test262 [-j 8] [-timeout 10s] \
//	    [-out results.json] [path prefixes, e.g. test/built-ins/Array]
//
// It reads each test's frontmatter (includes, flags, negative, features),
// runs it in a fresh runtime in sloppy and/or strict mode, or as a module,
// and reports both test files and individual runs. A file passes only if
// every required mode passes. Skipped files count toward the file total.
// The test262 checkout is only read; none of its tooling is run.
package main

import (
	"bufio"
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/internal/wire"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/js/parser"
)

type meta struct {
	includes []string
	flags    map[string]bool
	features []string
	negPhase string
	negType  string
}

type test struct {
	path string // relative to the test262 root
	abs  string
	src  string
	meta meta
}

// Result is one test run (one mode).
type Result struct {
	Path     string   `json:"path"`
	Mode     string   `json:"mode"` // sloppy, strict, module, raw
	Status   string   `json:"status"`
	Message  string   `json:"message,omitempty"`
	Features []string `json:"features,omitempty"`
}

var (
	root    string
	timeout time.Duration
)

func main() {
	flag.StringVar(&root, "dir", os.Getenv("TEST262_DIR"), "test262 checkout")
	jobs := flag.Int("j", runtime.GOMAXPROCS(0), "parallel tests")
	flag.DurationVar(&timeout, "timeout", 10*time.Second, "per-test timeout")
	out := flag.String("out", "", "write JSON results to this file")
	clusters := flag.Int("clusters", 40, "failure clusters to print")
	worker := flag.Bool("worker", false, "internal: run test paths read from stdin")
	proposals := flag.Bool("proposals", false, "include proposal tests listed in features.txt")
	flag.Parse()
	if root == "" {
		fmt.Fprintln(os.Stderr, "test262: -dir or TEST262_DIR required")
		os.Exit(2)
	}
	if !*proposals {
		loadProposals()
	}
	if *worker {
		runWorker()
		return
	}
	prefixes := flag.Args()
	if len(prefixes) == 0 {
		prefixes = []string{"test"}
	}
	var paths []string
	for _, p := range prefixes {
		filepath.WalkDir(filepath.Join(root, p), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.IsDir() && strings.HasSuffix(path, ".js") && !strings.Contains(path, "_FIXTURE") {
				paths = append(paths, path)
			}
			return nil
		})
	}
	sort.Strings(paths)
	paths = slices.Compact(paths)

	start := time.Now()
	results := make([][]Result, len(paths))
	var next, done atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < *jobs; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var wk *workerProc
			defer func() { wk.stop() }()
			for {
				i := int(next.Add(1) - 1)
				if i >= len(paths) {
					return
				}
				if wk == nil {
					wk = startWorker()
				}
				rs, err := wk.run(paths[i])
				if err != nil {
					rel, _ := filepath.Rel(root, paths[i])
					status := "crash"
					if errors.Is(err, errHung) {
						status = "timeout"
					}
					rs = []Result{{Path: rel, Status: status, Message: err.Error()}}
					wk.stop()
					wk = nil
				}
				results[i] = rs
				if n := done.Add(1); n%2000 == 0 {
					fmt.Fprintf(os.Stderr, "%d/%d files, %v\n", n, len(paths), time.Since(start).Round(time.Second))
				}
			}
		}()
	}
	wg.Wait()
	all := slices.Concat(results...)
	if *out != "" {
		b, _ := json.Marshal(all, wire.Encode, jsontext.WithIndent(" "))
		if err := os.WriteFile(*out, b, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	if len(results) > 0 {
		pass, fail, skip := fileTotals(results)
		fmt.Printf("%d/%d files passed (%s including skips), %d failed, %d skipped\n",
			pass, len(results), passRate(pass, len(results)), fail, skip)
	}
	report(all, *clusters, time.Since(start))
}

// fileTotals weights each file once, regardless of how many modes it
// needs. A crash, timeout or other error outweighs a skip or pass.
func fileTotals(files [][]Result) (pass, fail, skip int) {
	for _, modes := range files {
		failed, skipped := len(modes) == 0, false
		for _, r := range modes {
			switch r.Status {
			case "pass":
			case "skip":
				skipped = true
			default:
				failed = true
			}
		}
		switch {
		case failed:
			fail++
		case skipped:
			skip++
		default:
			pass++
		}
	}
	return
}

// ---------------------------------------------------------------------------
// worker processes: a Go fatal error (stack overflow) or a hang outside
// JavaScript only loses the worker, which is restarted

var errHung = errors.New("hung (not interruptible)")

type workerProc struct {
	cmd    *exec.Cmd
	in     *bufio.Writer
	out    *bufio.Reader
	stderr *bytes.Buffer
}

func startWorker() *workerProc {
	cmd := exec.Command(os.Args[0], "-worker", "-dir", root, "-timeout", timeout.String(), "-proposals="+fmt.Sprint(len(unsupported) == 1))
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	w := &workerProc{cmd: cmd, in: bufio.NewWriter(stdin), out: bufio.NewReaderSize(stdout, 1<<20), stderr: &bytes.Buffer{}}
	cmd.Stderr = w.stderr
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "test262: worker:", err)
		os.Exit(1)
	}
	return w
}

func (w *workerProc) stop() {
	if w == nil {
		return
	}
	w.cmd.Process.Kill()
	w.cmd.Wait()
}

func (w *workerProc) run(path string) ([]Result, error) {
	fmt.Fprintln(w.in, path)
	w.in.Flush()
	type reply struct {
		line []byte
		err  error
	}
	ch := make(chan reply, 1)
	go func() {
		line, err := w.out.ReadBytes('\n')
		ch <- reply{line, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			w.cmd.Wait()
			msg := w.stderr.String()
			if i := strings.Index(msg, "fatal error:"); i >= 0 {
				msg = msg[i:]
			}
			return nil, errors.New("worker died: " + firstLine(msg))
		}
		var rs []Result
		if err := json.Unmarshal(r.line, &rs, wire.Decode); err != nil {
			return nil, err
		}
		return rs, nil
	case <-time.After(2*timeout + 10*time.Second):
		return nil, errHung
	}
}

func runWorker() {
	in := bufio.NewScanner(os.Stdin)
	out := bufio.NewWriter(os.Stdout)
	for in.Scan() {
		b, _ := json.Marshal(runFile(in.Text()), wire.Encode)
		out.Write(b)
		out.WriteByte('\n')
		out.Flush()
	}
}

// ---------------------------------------------------------------------------
// frontmatter

func parseMeta(src string) meta {
	m := meta{flags: map[string]bool{}}
	i := strings.Index(src, "/*---")
	j := strings.Index(src, "---*/")
	if i < 0 || j < i+5 {
		return m
	}
	cur := ""
	list := func(key, v string) {
		switch key {
		case "includes":
			m.includes = append(m.includes, v)
		case "flags":
			m.flags[v] = true
		case "features":
			m.features = append(m.features, v)
		}
	}
	// Some tests deliberately use bare CR throughout the file. Leave
	// script source untouched so Function#toString sees the exact text.
	for line := range strings.SplitSeq(strings.ReplaceAll(src[i+5:j], "\r", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			k, v, _ := strings.Cut(t, ":")
			cur, v = strings.TrimSpace(k), strings.TrimSpace(v)
			if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
				for _, x := range strings.Split(v[1:len(v)-1], ",") {
					if x = strings.TrimSpace(x); x != "" {
						list(cur, x)
					}
				}
			}
			continue
		}
		if strings.HasPrefix(t, "- ") {
			list(cur, strings.TrimSpace(t[2:]))
			continue
		}
		if cur == "negative" {
			k, v, _ := strings.Cut(t, ":")
			switch strings.TrimSpace(k) {
			case "phase":
				m.negPhase = strings.TrimSpace(v)
			case "type":
				m.negType = strings.TrimSpace(v)
			}
		}
	}
	return m
}

// ---------------------------------------------------------------------------
// running

// unsupported features are reported as skipped: proper tail calls (not
// implemented by browsers other than Safari) and, unless -proposals is
// given, stage 3 proposals (features.txt), except the legacy RegExp
// features that web pages use.
var unsupported = map[string]bool{
	"tail-call-optimization": true,
}

func loadProposals() {
	b, err := os.ReadFile(filepath.Join(root, "features.txt"))
	if err != nil {
		return
	}
	in := false
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "## Proposed"):
			in = true
		case strings.HasPrefix(line, "## Standard"):
			in = false
		case in && line != "" && !strings.HasPrefix(line, "#") && line != "legacy-regexp":
			f, _, _ := strings.Cut(line, " ")
			unsupported[f] = true
		}
	}
}

func runFile(abs string) []Result {
	rel, _ := filepath.Rel(root, abs)
	b, err := os.ReadFile(abs)
	if err != nil {
		return []Result{{Path: rel, Status: "error", Message: err.Error()}}
	}
	t := &test{path: rel, abs: abs, src: string(b)}
	t.meta = parseMeta(t.src)
	res := func(mode, status, msg string) Result {
		return Result{Path: rel, Mode: mode, Status: status, Message: msg, Features: t.meta.features}
	}
	for _, f := range t.meta.features {
		if unsupported[f] {
			return []Result{res("", "skip", "feature "+f)}
		}
	}
	var modes []string
	switch {
	case t.meta.flags["module"]:
		modes = []string{"module"}
	case t.meta.flags["raw"]:
		modes = []string{"raw"}
	case t.meta.flags["onlyStrict"]:
		modes = []string{"strict"}
	case t.meta.flags["noStrict"]:
		modes = []string{"sloppy"}
	default:
		modes = []string{"sloppy", "strict"}
	}
	var out []Result
	for _, mode := range modes {
		status, msg := runWithWatchdog(t, mode)
		out = append(out, res(mode, status, msg))
	}
	return out
}

func runWithWatchdog(t *test, mode string) (status, msg string) {
	defer func() {
		if p := recover(); p != nil {
			buf := make([]byte, 2048)
			buf = buf[:runtime.Stack(buf, false)]
			status, msg = "crash", fmt.Sprintf("panic: %v %s", p, bytes.ReplaceAll(buf, []byte("\n"), []byte(" | ")))
		}
	}()
	return runTest(t, mode)
}

var harnessCache sync.Map // file name -> *js.Script

func harness(name string) (*js.Script, error) {
	if s, ok := harnessCache.Load(name); ok {
		return s.(*js.Script), nil
	}
	b, err := os.ReadFile(filepath.Join(root, "harness", name))
	if err != nil {
		return nil, err
	}
	s, err := js.Compile(name, string(b))
	if err != nil {
		return nil, err
	}
	harnessCache.Store(name, s)
	return s, nil
}

var htmlDDA = js.NewClass(js.ClassSpec{Name: "HTMLDDA", HTMLDDA: true, NoToStringTag: true,
	CallInstance: func(c *js.Call) (js.Value, error) { return js.Null, nil }})

const hidden = js.Writable | js.Configurable

// install262 defines print and $262 on a realm's global object.
func install262(rt *js.Runtime, re *js.Realm, printed *[]string) *js.Object {
	g := re.Global()
	g.DefineFunc("print", 1, func(c *js.Call) (js.Value, error) {
		*printed = append(*printed, c.String(0))
		return js.Undefined, nil
	}, hidden)
	o := re.NewObject()
	o.DefineFunc("createRealm", 0, func(c *js.Call) (js.Value, error) {
		return js.ObjectValue(install262(rt, rt.NewRealm(), printed)), nil
	}, hidden)
	o.DefineFunc("evalScript", 1, func(c *js.Call) (js.Value, error) {
		return re.RunScript("evalScript.js", c.String(0))
	}, hidden)
	o.DefineFunc("detachArrayBuffer", 1, func(c *js.Call) (js.Value, error) {
		ab := c.Object(0)
		if ab == nil {
			return js.Undefined, js.TypeError("not an ArrayBuffer")
		}
		return js.Undefined, ab.Detach()
	}, hidden)
	o.DefineFunc("gc", 0, func(c *js.Call) (js.Value, error) {
		runtime.GC()
		return js.Undefined, nil
	}, hidden)
	o.DefineValue(rt.Atom("global"), js.ObjectValue(g), hidden)
	re.Install(htmlDDA)
	o.DefineValue(rt.Atom("IsHTMLDDA"), re.NewInstance(htmlDDA, nil).Value(), hidden)
	g.DefineValue(rt.Atom("$262"), js.ObjectValue(o), hidden)
	return o
}

func runTest(t *test, mode string) (status, msg string) {
	m := t.meta
	src := t.src
	if mode == "strict" {
		src = "\"use strict\";\n" + src
	}
	// negative parse tests: the source must not compile
	if m.negPhase == "parse" && mode != "module" {
		_, err := js.Compile(t.path, src)
		var se *parser.SyntaxError
		switch {
		case err == nil:
			return "fail", "expected a parse-time " + m.negType
		case !errors.As(err, &se):
			return "fail", "expected SyntaxError, got " + err.Error()
		case m.negType != "SyntaxError":
			return "fail", "expected " + m.negType + ", got SyntaxError"
		}
		return "pass", ""
	}

	rt := js.New()
	// The standalone harness can block unless a test explicitly requires
	// a nonblocking agent. atomicsHelper.js probes wait on the host too.
	rt.SetCanBlock(!m.flags["CanBlockIsFalse"])
	re := rt.Realm()
	var printed []string
	host := install262(rt, re, &printed)
	var agents *agentGroup
	deadline := time.Now().Add(timeout)
	if strings.Contains(src, "$262.agent") || slices.Contains(m.includes, "atomicsHelper.js") {
		agents = newAgentGroup(rt, host, deadline)
		defer agents.close()
	}
	rt.SetDeadline(deadline)
	defer rt.SetDeadline(time.Time{})

	if mode != "raw" {
		inc := append([]string{"assert.js", "sta.js"}, m.includes...)
		if m.flags["async"] {
			inc = append(inc, "doneprintHandle.js")
		}
		for _, name := range inc {
			s, err := harness(name)
			if err != nil {
				return "error", "harness " + name + ": " + err.Error()
			}
			if _, err := re.Run(s); err != nil {
				return "fail", "harness " + name + ": " + firstLine(err.Error())
			}
		}
	}

	dir := filepath.Dir(t.abs)
	rt.SetModuleLoader(func(spec, referrer string) (string, string, error) {
		base := dir
		if referrer != "" && filepath.IsAbs(referrer) {
			base = filepath.Dir(referrer)
		}
		p := filepath.Clean(filepath.Join(base, spec))
		b, err := os.ReadFile(p)
		return p, string(b), err
	})
	var err error
	if mode == "module" {
		_, err = re.RunModule(t.abs, src)
	} else {
		_, err = re.RunScript(t.path, src)
	}
	if err == nil && m.flags["async"] {
		err = rt.RunJobs()
		if err == nil && agents != nil {
			err = agents.main.runUntil(func() bool {
				for _, p := range printed {
					if strings.HasPrefix(p, "Test262:AsyncTest") {
						return true
					}
				}
				return false
			})
		}
	}
	if agents != nil {
		if status, msg := agents.failure(); status != "" {
			return status, msg
		}
	}
	var ie *js.InterruptedError
	if errors.As(err, &ie) {
		return "timeout", "deadline exceeded"
	}
	if m.negType != "" {
		if err == nil {
			return "fail", "expected " + m.negPhase + " " + m.negType
		}
		if got := errorType(err); got != m.negType {
			return "fail", "expected " + m.negType + ", got " + firstLine(err.Error())
		}
		return "pass", ""
	}
	if err != nil {
		return "fail", firstLine(err.Error())
	}
	if m.flags["async"] {
		for _, p := range printed {
			if p == "Test262:AsyncTestComplete" {
				return "pass", ""
			}
			if strings.HasPrefix(p, "Test262:AsyncTestFailure:") {
				return "fail", strings.TrimPrefix(p, "Test262:AsyncTestFailure:")
			}
		}
		return "fail", "async test did not complete"
	}
	return "pass", ""
}

// errorType returns the constructor name of a thrown error ("" if none).
func errorType(err error) string {
	var exc *js.Exception
	if !errors.As(err, &exc) {
		var se *parser.SyntaxError
		if errors.As(err, &se) {
			return "SyntaxError"
		}
		return ""
	}
	o := exc.Value().Object()
	if o == nil {
		return ""
	}
	c, _ := o.Get("constructor")
	if c.Object() == nil {
		return ""
	}
	n, _ := c.Object().Get("name")
	return n.String()
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// ---------------------------------------------------------------------------
// report

var (
	quoted = regexp.MustCompile(`'[^']*'|"[^"]*"|«[^»]*»|\b[0-9a-fx.]+\b`)
	spaces = regexp.MustCompile(`\s+`)
)

// bucket groups a test path for the summary: test/built-ins/X,
// test/language/X/Y, test/annexB/X, test/intl402, test/staging.
func bucket(p string) string {
	parts := strings.Split(filepath.ToSlash(p), "/")
	switch {
	case len(parts) > 3 && parts[1] == "language":
		return strings.Join(parts[:4], "/")
	case len(parts) > 2 && (parts[1] == "built-ins" || parts[1] == "annexB"):
		return strings.Join(parts[:3], "/")
	case len(parts) > 1:
		return strings.Join(parts[:2], "/")
	}
	return p
}

// Report file and mode percentages with enough precision to see a
// handful of failures in a full run. Reserve 100% for a clean pass.
func passRate(passed, total int) string {
	switch {
	case total == 0:
		return "n/a"
	case passed == total:
		return "100%"
	case passed == 0:
		return "0%"
	}
	p := 100 * float64(passed) / float64(total)
	switch {
	case p > 99.999:
		return ">99.999%"
	case p < 0.001:
		return "<0.001%"
	default:
		return fmt.Sprintf("%.3f%%", p)
	}
}

func report(all []Result, nclusters int, elapsed time.Duration) {
	type count struct{ pass, fail, skip int }
	byBucket := map[string]*count{}
	top := map[string]*count{}
	var total count
	clusters := map[string][]Result{}
	for _, r := range all {
		for i, key := range []string{bucket(r.Path), topLevel(r.Path)} {
			m := byBucket
			if i == 1 {
				m = top
			}
			c := m[key]
			if c == nil {
				c = &count{}
				m[key] = c
			}
			switch r.Status {
			case "pass":
				c.pass++
			case "skip":
				c.skip++
			default:
				c.fail++
			}
		}
		switch r.Status {
		case "pass":
			total.pass++
		case "skip":
			total.skip++
		default:
			total.fail++
			msg := r.Status + ": " + spaces.ReplaceAllString(quoted.ReplaceAllString(r.Message, "…"), " ")
			if len(msg) > 120 {
				msg = msg[:120]
			}
			clusters[msg] = append(clusters[msg], r)
		}
	}
	pct := func(c *count) string { return passRate(c.pass, c.pass+c.fail) }
	fmt.Printf("test262: %d runs in %v: %d pass, %d fail, %d skipped (%s of executed runs)\n", len(all), elapsed.Round(time.Second), total.pass, total.fail, total.skip, pct(&total))
	var core count
	for _, r := range all {
		if strings.HasPrefix(r.Path, "test/intl402") || r.Status == "skip" {
			continue
		}
		if r.Status == "pass" {
			core.pass++
		} else {
			core.fail++
		}
	}
	if core.pass+core.fail > 0 && core.pass+core.fail < total.pass+total.fail {
		fmt.Printf("excluding intl402: %d/%d (%s)\n", core.pass, core.pass+core.fail, pct(&core))
	}
	fmt.Println()
	print := func(title string, m map[string]*count) {
		fmt.Println(title)
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			c := m[k]
			fmt.Printf("  %-60s %6d/%-6d %8s  (skip %d)\n", k, c.pass, c.pass+c.fail, pct(c), c.skip)
		}
		fmt.Println()
	}
	print("By area:", top)
	print("By directory:", byBucket)

	type cl struct {
		msg string
		rs  []Result
	}
	var cls []cl
	for k, v := range clusters {
		cls = append(cls, cl{k, v})
	}
	sort.Slice(cls, func(i, j int) bool { return len(cls[i].rs) > len(cls[j].rs) })
	fmt.Printf("Largest failure clusters:\n")
	for i, c := range cls {
		if i >= nclusters {
			break
		}
		fmt.Printf("  %5d  %s\n         e.g. %s (%s)\n", len(c.rs), c.msg, c.rs[0].Path, c.rs[0].Mode)
	}
	feat := map[string]int{}
	for _, r := range all {
		if r.Status != "pass" && r.Status != "skip" {
			for _, f := range r.Features {
				feat[f]++
			}
		}
	}
	type fc struct {
		f string
		n int
	}
	var fcs []fc
	for f, n := range feat {
		fcs = append(fcs, fc{f, n})
	}
	sort.Slice(fcs, func(i, j int) bool { return fcs[i].n > fcs[j].n })
	fmt.Printf("\nFailures by feature tag:\n")
	for i, f := range fcs {
		if i >= 30 {
			break
		}
		fmt.Printf("  %5d  %s\n", f.n, f.f)
	}
}

func topLevel(p string) string {
	parts := strings.Split(filepath.ToSlash(p), "/")
	if len(parts) > 1 {
		return parts[0] + "/" + parts[1]
	}
	return p
}
