// Command browserbench runs Speedometer 3.1, JetStream 3 and MotionMark 1.3.2
// through Scout's desktop engine, from a local copy of the benchmarks, and
// compares results. See README.md.
package main

import (
	"bufio"
	"encoding/json/v2"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/adrianliechti/scout/internal/engine"
)

const host = "browserbench.org"

// result is one test (JetStream, MotionMark) or suite (Speedometer).
type result struct {
	Name  string  `json:"name"`
	Score float64 `json:"score"`
	// JetStream: the scores of the first, the worst and the average
	// iteration, or whatever else the test reports. Speedometer: the ms
	// that each test took. MotionMark: the score bounds and target frame rate.
	Parts map[string]float64 `json:"parts,omitempty"`
	Order []string           `json:"order,omitempty"`
	// Wall is how long all of it took, in seconds.
	Wall  float64 `json:"wall"`
	Error string  `json:"error,omitempty"`
}

type options struct {
	dir           string
	width, height int
	scale         float64
	together      bool
	record        bool
	iterations    int
	timeout       time.Duration
	cpu, mem      string
	verbose       bool
	params        string
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("browserbench: ")
	var o options
	flag.StringVar(&o.dir, "dir", "browserbench-mirror", "directory with the copy of the benchmarks")
	flag.IntVar(&o.width, "width", 1440, "viewport width in CSS pixels")
	flag.IntVar(&o.height, "height", 900, "viewport height in CSS pixels")
	flag.Float64Var(&o.scale, "scale", 1, "device pixels per CSS pixel")
	flag.BoolVar(&o.together, "together", false, "run the selected MotionMark tests in one page, in benchmark order")
	flag.BoolVar(&o.record, "record", false, "fetch what the copy lacks, and keep it")
	flag.IntVar(&o.iterations, "iterations", 0, "iterations of each test (0: as many as the benchmark says)")
	flag.DurationVar(&o.timeout, "timeout", 5*time.Minute, "how long a test may take")
	flag.StringVar(&o.cpu, "cpuprofile", "", "write a CPU profile (one test)")
	flag.StringVar(&o.mem, "memprofile", "", "write a profile of the allocations (one test)")
	flag.BoolVar(&o.verbose, "v", false, "print what the page logs")
	flag.StringVar(&o.params, "params", "", "further parameters for the benchmark's address")
	n := flag.Int("n", 1, "runs of each test; the medians count")
	jobs := flag.Int("j", 1, "tests to run at once (for a quick look: they slow each other down)")
	out := flag.String("json", "", "write the results to this file, as JSON lines")
	base := flag.String("base", "", "compare with the results of an earlier -json")
	child := flag.Bool("child", false, "run one test in this process (internal)")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: browserbench [flags] speedometer|jetstream|motionmark [test ...]\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if o.width <= 0 || o.height <= 0 || !(o.scale > 0) || math.IsInf(o.scale, 0) {
		log.Fatal("the viewport dimensions and device scale must be positive and finite")
	}
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	bench, tests := flag.Arg(0), flag.Args()[1:]
	b, ok := benchmarks[bench]
	if !ok {
		log.Fatalf("no benchmark %q: speedometer, jetstream or motionmark", bench)
	}
	if o.together && bench != "motionmark" {
		log.Fatal("-together applies only to MotionMark")
	}
	if *child {
		_ = json.MarshalWrite(os.Stdout, b.run(o, tests[0]))
		fmt.Println()
		return
	}
	if len(tests) == 0 {
		var err error
		if tests, err = b.list(o); err != nil {
			log.Fatal(err)
		}
	}
	if o.together {
		// MotionMark names have no commas (see listMotionMark).
		tests = []string{strings.Join(tests, ", ")}
	}
	if (o.cpu != "" || o.mem != "") && len(tests) != 1 {
		log.Fatal("-cpuprofile and -memprofile want one test")
	}
	before := map[string]result{}
	if *base != "" {
		for _, r := range readResults(*base) {
			before[r.Name] = r
		}
	}
	fmt.Printf("%-34s %9s %9s %7s  %s\n", "test", "score", "before", "wall", "parts")
	results := make([]result, len(tests))
	done := make([]chan struct{}, len(tests))
	slots := make(chan struct{}, *jobs)
	for i, t := range tests {
		done[i] = make(chan struct{})
		go func() {
			slots <- struct{}{}
			defer func() { <-slots; close(done[i]) }()
			var runs []result
			for range *n {
				runs = append(runs, runChild(bench, t, o.timeout))
			}
			results[i] = median(runs)
		}()
	}
	var f *os.File
	if *out != "" {
		var err error
		if f, err = os.Create(*out); err != nil {
			log.Fatal(err)
		}
	}
	for i := range tests {
		<-done[i]
		show(results[i], before)
		if f != nil {
			_ = json.MarshalWrite(f, results[i])
			fmt.Fprintln(f)
		}
	}
	if f != nil {
		if err := f.Close(); err != nil {
			log.Fatal(err)
		}
	}
	total(results, before)
}

func readResults(name string) []result {
	f, err := os.Open(name)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	var out []result
	for s := bufio.NewScanner(f); s.Scan(); {
		var r result
		if json.Unmarshal(s.Bytes(), &r) == nil {
			out = append(out, r)
		}
	}
	return out
}

// runChild runs a test in a process of its own: what one leaves behind does
// not slow the next.
func runChild(bench, test string, timeout time.Duration) result {
	self, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	args := []string{"-child"}
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "n", "j", "json", "base", "child":
		default:
			args = append(args, "-"+f.Name+"="+f.Value.String())
		}
	})
	cmd := exec.Command(self, append(args, bench, test)...)
	cmd.Stderr = os.Stderr
	// (a script that never yields does not see the timeout in the process)
	kill := time.AfterFunc(timeout+time.Minute, func() { _ = cmd.Process.Kill() })
	defer kill.Stop()
	out, err := cmd.Output()
	r := result{Name: test}
	if err == nil {
		err = json.Unmarshal(out, &r)
	}
	if err != nil {
		r.Error = err.Error()
	}
	return r
}

// median returns the run with the median score; one that failed counts.
func median(runs []result) result {
	for _, r := range runs {
		if r.Error != "" {
			return r
		}
	}
	slices.SortFunc(runs, func(a, b result) int {
		if a.Score < b.Score {
			return -1
		}
		return 1
	})
	return runs[len(runs)/2]
}

func show(r result, before map[string]result) {
	if r.Error != "" {
		fmt.Printf("%-34s %9s %9s %6.1fs  %s\n", r.Name, "FAILED", "", r.Wall, r.Error)
		return
	}
	was := ""
	if b := before[r.Name]; b.Score > 0 {
		was = fmt.Sprintf("%.2fx", r.Score/b.Score)
	}
	var parts strings.Builder
	for _, k := range r.Order {
		fmt.Fprintf(&parts, " %s %.4g", k, r.Parts[k])
	}
	fmt.Printf("%-34s %9.3f %9s %6.1fs %s\n", r.Name, r.Score, was, r.Wall, parts.String())
}

// total shows the geometric mean, which the benchmarks use for a score,
// and that of the tests which also have a result before.
func total(results []result, before map[string]result) {
	var logs, change float64
	var n, both, failed int
	var wall float64
	for _, r := range results {
		wall += r.Wall
		if r.Error != "" || r.Score <= 0 {
			failed++
			continue
		}
		n++
		logs += math.Log(r.Score)
		if b := before[r.Name]; b.Score > 0 {
			both++
			change += math.Log(r.Score / b.Score)
		}
	}
	if n == 0 || len(results) == 1 {
		return
	}
	was := ""
	if both > 0 {
		was = fmt.Sprintf("%.2fx", math.Exp(change/float64(both)))
	}
	fmt.Printf("%-34s %9.3f %9s %6.1fs  geometric mean of %d", "TOTAL", math.Exp(logs/float64(n)), was, wall, n)
	if failed > 0 {
		fmt.Printf(", %d FAILED", failed)
	}
	fmt.Println()
}

// view is a window that shows nothing.
type view struct{}

func (view) ShowFrame(browser.CompositorFrame, engine.ScrollState) {}
func (view) ShowLocation(engine.Location)                          {}
func (view) ShowHover(string, string)                              {}
func (view) OpenTab(browser.WindowOpenEvent)                       {}
func (view) ShowContextMenu(engine.ContextMenu)                    {}
func (view) SetClipboard(browser.ClipboardItem) error              { return nil }
func (view) DevToolsMessages([]byte)                               {}
func (view) ShowHighlight(*devtools.Highlight)                     {}
func (view) ShowInspectMode(bool)                                  {}

// page opens a benchmark in a tab.
func page(o options, address string) (*browser.Page, func()) {
	engine.ManageMemory()
	level := slog.LevelError
	if o.verbose {
		level = slog.LevelInfo
	}
	b := browser.New(browser.Options{
		Transport:  &mirror{dir: o.dir, record: o.record, next: http.DefaultTransport},
		LoadImages: true, LoadFonts: true, ScriptTimeout: o.timeout, NavigationTimeout: o.timeout,
		Logger: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})),
	})
	tab := engine.NewTab(b, view{}, browser.Window{}, float64(o.width), float64(o.height), o.scale, false, "about:blank")
	p := b.Pages()[0]
	if o.verbose {
		p.Subscribe(func(ev browser.Event) {
			switch ev := ev.(type) {
			case browser.ConsoleEvent:
				log.Printf("console: %s", ev.Text)
			case browser.ExceptionEvent:
				log.Printf("error: %s", ev.Stack)
			}
		})
	}
	tab.Navigate(address)
	return p, func() { tab.Close(); b.Close() }
}

// eval returns the string that a script gives, and "" where it throws or
// gives nothing.
func eval(p *browser.Page, src string) string {
	var out string
	_ = p.Do(func(c *browser.Context) {
		if c == nil {
			return
		}
		v, err := c.Evaluate(`(() => { try { return String((` + src + `) ?? "") } catch { return "" } })()`)
		if err == nil {
			out = v.String()
		}
	})
	return out
}

// wait evaluates a script until it gives something.
func wait(p *browser.Page, timeout time.Duration, src string) (string, error) {
	for end := time.Now().Add(timeout); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if s := eval(p, src); s != "" {
			return s, nil
		}
	}
	return "", fmt.Errorf("no result within %v", timeout)
}

// profile starts the profiles that o asks for, and returns what ends them.
func profile(o options) func() {
	if o.mem != "" {
		runtime.MemProfileRate = 64 << 10
	}
	if o.cpu != "" {
		f, err := os.Create(o.cpu)
		if err != nil {
			log.Fatal(err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			log.Fatal(err)
		}
	}
	return func() {
		if o.cpu != "" {
			pprof.StopCPUProfile()
		}
		if o.mem != "" {
			f, err := os.Create(o.mem)
			if err != nil {
				log.Fatal(err)
			}
			defer f.Close()
			_ = pprof.Lookup("allocs").WriteTo(f, 0)
		}
	}
}

type benchmark struct {
	list func(options) ([]string, error)
	run  func(options, string) result
}

var benchmarks = map[string]benchmark{
	"jetstream":   {listJetStream, runJetStream},
	"motionmark":  {listMotionMark, runMotionMark},
	"speedometer": {listSpeedometer, runSpeedometer},
}

func address(dir string, o options, params url.Values) string {
	s := "https://" + host + "/" + dir + "/?" + params.Encode()
	if o.params != "" {
		s += "&" + o.params
	}
	return s
}

// named are numbers in the order of the page's object.
type named []struct {
	Name  string
	Value float64
}

func (r *result) take(parts named) {
	r.Parts = map[string]float64{}
	for _, p := range parts {
		r.Parts[p.Name] = p.Value
		r.Order = append(r.Order, p.Name)
	}
}

// run opens a benchmark, starts it once it is ready and returns what done
// gives, a JSON object {error, score, parts}.
func run(o options, test, address, ready, start, done string) result {
	r := result{Name: test}
	p, closePage := page(o, address)
	defer closePage()
	if _, err := wait(p, o.timeout, ready); err != nil {
		r.Error = "not ready: " + err.Error()
		return r
	}
	end := profile(o)
	begin := time.Now()
	eval(p, start)
	s, err := wait(p, o.timeout, done)
	r.Wall = time.Since(begin).Seconds()
	end()
	if err != nil {
		r.Error = err.Error()
		return r
	}
	var got struct {
		Error string  `json:"error"`
		Score float64 `json:"score"`
		Parts named   `json:"parts"`
	}
	if err := json.Unmarshal([]byte(s), &got, json.MatchCaseInsensitiveNames(true)); err != nil {
		r.Error = err.Error()
		return r
	}
	r.Error, r.Score = got.Error, got.Score
	r.take(got.Parts)
	return r
}

func listJetStream(o options) ([]string, error) {
	p, closePage := page(o, address("JetStream3.0", o, nil))
	defer closePage()
	s, err := wait(p, o.timeout, `JetStream.benchmarks.map(b => b.name).reverse().join()`)
	return strings.Split(s, ","), err
}

func runJetStream(o options, test string) result {
	params := url.Values{"test": {test}}
	if o.iterations > 0 {
		params.Set("iterationCount", strconv.Itoa(o.iterations))
	}
	return run(o, test, address("JetStream3.0", o, params), `JetStream.isReady || ""`,
		`void JetStream.start().catch(e => { globalThis.failed = String(e?.stack ?? e) })`,
		`globalThis.failed || JetStream.errors.length ? JSON.stringify({error: globalThis.failed || JetStream.errors[0].stack || JetStream.errors[0].error}) :
		JetStream.isDone ? (b => JSON.stringify({score: b.score, parts: Object.entries(b.subScores()).map(([name, value]) => ({name, value}))}))(JetStream.benchmarks[0]) : ""`)
}

func listSpeedometer(o options) ([]string, error) {
	p, closePage := page(o, address("Speedometer3.1", o, url.Values{"developerMode": {""}}))
	defer closePage()
	s, err := wait(p, o.timeout, `[...document.querySelectorAll(".suites label")].filter(l => l.querySelector("input").checked).map(l => l.textContent.trim()).join()`)
	return strings.Split(s, ","), err
}

func runSpeedometer(o options, suite string) result {
	params := url.Values{"suite": {suite}}
	if o.iterations > 0 {
		params.Set("iterationCount", strconv.Itoa(o.iterations))
	}
	return run(o, suite, address("Speedometer3.1", o, params), `document.querySelector(".start-tests-button")?.onclick ? "yes" : ""`,
		`document.querySelector(".start-tests-button").click()`,
		`!benchmarkClient._hasResults ? "" : !benchmarkClient.metrics.Score ? JSON.stringify({error: "failed"}) : (m => JSON.stringify({score: m.Score.mean,
			parts: Object.values(m).filter(x => x.parent && !x.children.length).map(x => ({name: x.name.replace(/^.*?\//, ""), value: x.mean}))}))(benchmarkClient.metrics)`)
}
