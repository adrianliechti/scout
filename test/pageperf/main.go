// Command pageperf measures what loading, painting and scrolling pages costs
// scout: time, CPU and memory, as the desktop app runs them (internal/engine).
// Pages load from recorded responses, so that runs compare. See README.md.
package main

import (
	"bufio"
	"cmp"
	"encoding/json/v2"
	"flag"
	"fmt"
	"image"
	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/adrianliechti/scout/internal/engine"
	"github.com/adrianliechti/scout/test/internal/replay"
	"github.com/adrianliechti/scout/test/internal/stability"
)

type options struct {
	shifts, reload bool
	watch, via     string
	frames         string
	frameInterval  time.Duration

	dir            string
	record         bool
	w, h           int
	scale          float64
	settle, idle   time.Duration
	timeout        time.Duration
	scroll, resize int
	seed           int
	cpu, mem, heap string
	scrollProfile  bool
	images, fonts  bool
	systemFonts    bool
	delay          replay.Delay
}

// result is one run of a page.
type result struct {
	URL    string  `json:"url"`
	Shifts []phase `json:"shifts,omitempty"`
	Frames string  `json:"frames,omitempty"`
	// ms from the navigation to its first frame with content, DOMContentLoaded and load
	Frame float64 `json:"frame"`
	DCL   float64 `json:"dcl"`
	Load  float64 `json:"load"`
	// CPU ms used till the page settled, and by the scrolling after
	CPU       float64 `json:"cpu"`
	ScrollCPU float64 `json:"scrollCpu"`
	// how long the frames took that the scrolling waited for, ms
	ScrollP50 float64 `json:"scrollP50"`
	ScrollMax float64 `json:"scrollMax"`
	// the same of the resizing
	ResizeCPU float64 `json:"resizeCpu"`
	ResizeP50 float64 `json:"resizeP50"`
	ResizeMax float64 `json:"resizeMax"`
	// the CPU the page takes at rest, in percent of a core
	Idle float64 `json:"idle"`
	// MB: allocated in all, live after a collection, the most resident
	Alloc float64 `json:"alloc"`
	Live  float64 `json:"live"`
	RSS   float64 `json:"rss"`
	// MB resident once the page rests, and its memory is trimmed
	Rest float64 `json:"rest"`
	GCs  uint32  `json:"gcs"`
	// requests answered from the recording, and not
	Hits   int64 `json:"hits"`
	Misses int64 `json:"misses"`
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("pageperf: ")
	var o options
	flag.StringVar(&o.dir, "dir", "pageperf-recording", "directory of the recorded responses")
	flag.BoolVar(&o.record, "record", false, "fetch what the recording lacks, and keep it")
	flag.IntVar(&o.w, "w", 1440, "viewport width")
	flag.IntVar(&o.h, "h", 900, "viewport height")
	flag.Float64Var(&o.scale, "scale", 1, "device pixels per CSS pixel")
	flag.DurationVar(&o.settle, "settle", 2*time.Second, "how long the page runs on after its load event")
	flag.DurationVar(&o.idle, "idle", 0, "how long to measure what the page takes at rest, once it settled (0: not)")
	flag.DurationVar(&o.timeout, "timeout", 30*time.Second, "how long to wait for the load event")
	flag.IntVar(&o.scroll, "scroll", 20, "steps to scroll the page by, of 0.8 viewports (0: none)")
	flag.IntVar(&o.resize, "resize", 0, "steps to resize the viewport by, as someone who drags the window's edge does (0: none)")
	flag.IntVar(&o.seed, "seed", 1, "seed of the page's Math.random, for runs that take the same path (0: random)")
	flag.StringVar(&o.cpu, "cpuprofile", "", "write a CPU profile of the page (one URL)")
	flag.StringVar(&o.mem, "memprofile", "", "write a profile of the page's allocations (one URL)")
	flag.StringVar(&o.heap, "heapprofile", "", "write a profile of the page's live heap (one URL)")
	flag.BoolVar(&o.scrollProfile, "scrollprofile", false, "-cpuprofile is of the rest, the scrolling and the resizing alone")
	flag.BoolVar(&o.images, "images", true, "load images for their elements, as the desktop app does")
	flag.BoolVar(&o.fonts, "fonts", true, "load fonts for layout, as the desktop app does")
	flag.BoolVar(&o.systemFonts, "systemfonts", false, "set text in the installed fonts, as the desktop app does (results then depend on the computer)")
	o.delay.Flags(flag.CommandLine)
	flag.BoolVar(&o.shifts, "shifts", false, "sample visible element positions during loading and scrolling")
	flag.StringVar(&o.watch, "watch", "", "CSS selector to track instead of the default landmarks (implies -shifts)")
	flag.BoolVar(&o.reload, "reload", false, "also sample a reload with a warm HTTP cache")
	flag.StringVar(&o.via, "via", "", "also navigate to this URL, back and forward and sample each load")
	flag.StringVar(&o.frames, "frames", "", "save the first composited frames of the initial navigation to this directory")
	flag.DurationVar(&o.frameInterval, "frame-interval", 0, "minimum time between saved frames, except for the final update")
	list := flag.String("list", "", "file with a page per line (# comments)")
	n := flag.Int("n", 3, "runs of each page; the medians count")
	out := flag.String("json", "", "write the medians to this file, as JSON lines")
	base := flag.String("base", "", "compare with the results of an earlier -json")
	child := flag.Bool("child", false, "measure one page in this process (internal)")
	flag.Parse()
	o.shifts = o.shifts || o.watch != "" || o.reload || o.via != ""
	if o.w <= 0 || o.h <= 0 || o.scale <= 0 || o.timeout <= 0 || o.settle < 0 || o.frameInterval < 0 || !o.delay.Valid() {
		log.Fatal("invalid timing or viewport size")
	}
	if o.record && o.delay != (replay.Delay{}) {
		log.Fatal("response delays require replay without -record")
	}
	if *n < 1 {
		log.Fatal("-n must be positive")
	}
	urls := flag.Args()
	if *list != "" {
		data, err := os.ReadFile(*list)
		if err != nil {
			log.Fatal(err)
		}
		for l := range strings.Lines(string(data)) {
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
				urls = append(urls, l)
			}
		}
	}
	if len(urls) == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := os.MkdirAll(o.dir, 0o700); err != nil {
		log.Fatal(err)
	}
	if *child || o.cpu != "" || o.mem != "" || o.heap != "" {
		r, err := measure(o, urls[0])
		if err != nil {
			log.Fatal(err)
		}
		_ = json.MarshalWrite(os.Stdout, r)
		fmt.Println()
		return
	}
	before := map[string]result{}
	if *base != "" {
		for _, r := range readResults(*base) {
			before[r.URL] = r
		}
	}
	fmt.Printf("%-44s %7s %7s %7s %7s %7s %7s %7s %7s %7s %7s %7s %4s %5s\n", "page", "frame", "dcl", "load", "cpu", "scr50", "scrmax", "scrcpu", "alloc", "live", "rss", "rest", "gcs", "miss")
	var results []result
	failed := 0
	for _, u := range urls {
		var runs []result
		for range *n {
			r, err := runChild(u)
			if err != nil {
				failed++
				log.Printf("%s: %v", u, err)
				continue
			}
			runs = append(runs, r)
		}
		if len(runs) == 0 {
			continue
		}
		r := medians(runs)
		results = append(results, r)
		show(r, before)
		if r.Frames != "" {
			fmt.Printf("  frames: %s\n", r.Frames)
		}
		for i, phase := range r.Shifts {
			fmt.Printf("  %s: %s", phase.Name, phase)
			if old := before[r.URL].Shifts; i < len(old) && phase.Name == old[i].Name {
				fmt.Printf(" (was %s)", old[i])
			}
			fmt.Println()
		}
	}
	if len(results) > 1 {
		t, bt := result{URL: "TOTAL"}, result{URL: "TOTAL"}
		for _, r := range results {
			t = add(t, r)
			bt = add(bt, before[r.URL])
		}
		before["TOTAL"] = bt
		show(t, before)
	}
	if *out != "" {
		f, err := os.Create(*out)
		if err != nil {
			log.Fatal(err)
		}
		for _, r := range results {
			if err := json.MarshalWrite(f, r); err != nil {
				log.Fatal(err)
			}
			if _, err := fmt.Fprintln(f); err != nil {
				log.Fatal(err)
			}
		}
		if err := f.Close(); err != nil {
			log.Fatal(err)
		}
	}
	if failed > 0 {
		log.Fatalf("%d runs failed", failed)
	}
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

// runChild measures a page in a process of its own, whose memory and CPU are
// the page's alone.
func runChild(u string) (result, error) {
	self, err := os.Executable()
	if err != nil {
		return result{}, err
	}
	args := []string{"-child"}
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "n", "list", "json", "base", "child":
		default:
			args = append(args, "-"+f.Name+"="+f.Value.String())
		}
	})
	cmd := exec.Command(self, append(args, u)...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return result{}, err
	}
	var r result
	return r, json.Unmarshal(out, &r)
}

// fields are the numbers of a result, to take medians and sums of.
func (r *result) fields() []*float64 {
	return []*float64{&r.Frame, &r.DCL, &r.Load, &r.CPU, &r.ScrollCPU, &r.ScrollP50, &r.ScrollMax, &r.ResizeCPU, &r.ResizeP50, &r.ResizeMax, &r.Idle, &r.Alloc, &r.Live, &r.RSS, &r.Rest}
}

func medians(runs []result) result {
	out := runs[0]
	out.Shifts = slices.Clone(out.Shifts)
	for i := range out.Shifts {
		// Keep the example responsible for the median peak displacement.
		phases := make([]phase, 0, len(runs))
		for _, r := range runs {
			phases = append(phases, r.Shifts[i])
		}
		slices.SortStableFunc(phases, func(a, b phase) int { return cmp.Compare(a.Move.Pixels, b.Move.Pixels) })
		out.Shifts[i] = phases[len(phases)/2]
	}
	for i, p := range out.fields() {
		var vs []float64
		for j := range runs {
			vs = append(vs, *runs[j].fields()[i])
		}
		slices.Sort(vs)
		*p = vs[len(vs)/2]
	}
	return out
}

func add(a, b result) result {
	bf := b.fields()
	for i, p := range a.fields() {
		*p += *bf[i]
	}
	a.GCs += b.GCs
	a.Misses += b.Misses
	return a
}

func show(r result, before map[string]result) {
	name := strings.TrimPrefix(strings.TrimPrefix(r.URL, "https://"), "www.")
	if len(name) > 44 {
		name = name[:41] + "..."
	}
	line := func(name string, r result) {
		fmt.Printf("%-44s %7.0f %7.0f %7.0f %7.0f %7.1f %7.1f %7.0f %7.0f %7.1f %7.0f %7.0f %4d %5d\n", name, r.Frame, r.DCL, r.Load, r.CPU, r.ScrollP50, r.ScrollMax, r.ScrollCPU, r.Alloc, r.Live, r.RSS, r.Rest, r.GCs, r.Misses)
	}
	line(name, r)
	if r.Idle > 0 {
		fmt.Printf("%-44s at rest: %.1f%% of a core", "", r.Idle)
		if b := before[r.URL]; b.Idle > 0 {
			fmt.Printf(" (was %.1f)", b.Idle)
		}
		fmt.Println()
	}
	if r.ResizeP50 > 0 {
		fmt.Printf("%-44s resize: p50 %.1f ms, max %.1f ms, cpu %.0f ms", "", r.ResizeP50, r.ResizeMax, r.ResizeCPU)
		if b := before[r.URL]; b.ResizeP50 > 0 {
			fmt.Printf(" (was %.1f, %.1f, %.0f)", b.ResizeP50, b.ResizeMax, b.ResizeCPU)
		}
		fmt.Println()
	}
	if b, ok := before[r.URL]; ok && b.CPU > 0 {
		pct := func(now, was float64) string {
			if was == 0 {
				return "-"
			}
			return fmt.Sprintf("%+.0f%%", 100*(now-was)/was)
		}
		fmt.Printf("%-44s %7s %7s %7s %7s %7s %7s %7s %7s %7s %7s %7s\n", "", pct(r.Frame, b.Frame), pct(r.DCL, b.DCL), pct(r.Load, b.Load), pct(r.CPU, b.CPU),
			pct(r.ScrollP50, b.ScrollP50), pct(r.ScrollMax, b.ScrollMax), pct(r.ScrollCPU, b.ScrollCPU), pct(r.Alloc, b.Alloc), pct(r.Live, b.Live), pct(r.RSS, b.RSS), pct(r.Rest, b.Rest))
	}
}

// view is a window that shows nothing: it notes when frames come.
type view struct {
	mu      sync.Mutex
	frames  int
	first   time.Time // the first frame that shows something of the page
	h       float64
	vw      float64 // the viewport's width
	shift   float64 // engine.ScrollState.Shift
	more    bool
	tick    chan struct{}
	capture *capture
}

// shows reports whether a frame has anything but the page's background.
func shows(f browser.CompositorFrame) bool {
	drawn := func(img *image.RGBA) bool {
		if img == nil {
			return false
		}
		bg := f.Background
		for i := 0; i+3 < len(img.Pix); i += 4 * 7 {
			p := img.Pix[i : i+4]
			if p[3] > 40 && max(p[0], bg.R)-min(p[0], bg.R)+max(p[2], bg.B)-min(p[2], bg.B) > 12 {
				return true
			}
		}
		return false
	}
	for _, t := range f.Tiles {
		if drawn(t.Image) {
			return true
		}
	}
	return slices.ContainsFunc(f.Contents, func(c browser.LayerContent) bool { return drawn(c.Image) })
}

func (v *view) ShowFrame(f browser.CompositorFrame, s engine.ScrollState) {
	v.mu.Lock()
	v.frames++
	v.h, v.vw, v.more, v.shift = f.Height, f.ViewportWidth, f.More, s.Shift
	if v.first.IsZero() && shows(f) {
		v.first = time.Now()
	}
	if v.capture != nil {
		v.capture.apply(f)
	}
	v.mu.Unlock()
	select {
	case v.tick <- struct{}{}:
	default:
	}
}
func (v *view) ShowLocation(engine.Location)             {}
func (v *view) ShowHover(string, string)                 {}
func (v *view) OpenTab(browser.WindowOpenEvent)          {}
func (v *view) ShowContextMenu(engine.ContextMenu)       {}
func (v *view) SetClipboard(browser.ClipboardItem) error { return nil }
func (v *view) DevToolsMessages([]byte)                  {}
func (v *view) ShowHighlight(*devtools.Highlight)        {}
func (v *view) ShowInspectMode(bool)                     {}

// seeded makes Math.random a generator with a seed (mulberry32).
const seeded = `{
	let a = %d | 0
	Math.random = { random() {
		a = a + 0x6D2B79F5 | 0
		let t = Math.imul(a ^ a >>> 15, 1 | a)
		t = t + Math.imul(t ^ t >>> 7, 61 | t) ^ t
		return ((t ^ t >>> 14) >>> 0) / 4294967296
	} }.random
}`

func measure(o options, url string) (result, error) {
	r := result{URL: url}
	tr := &replay.Transport{Dir: o.dir, Record: o.record, Next: http.DefaultTransport, Delay: o.delay}
	profile := func() error {
		f, err := os.Create(o.cpu)
		if err != nil {
			return err
		}
		return pprof.StartCPUProfile(f)
	}
	if o.cpu != "" {
		defer pprof.StopCPUProfile()
		if !o.scrollProfile {
			if err := profile(); err != nil {
				return r, err
			}
		}
	}
	if o.mem != "" {
		runtime.MemProfileRate = 64 << 10
	}
	engine.ManageMemory()
	opts := browser.Options{Transport: tr, LoadImages: o.images, LoadFonts: o.fonts, SystemFonts: o.systemFonts}
	if o.reload || o.via != "" {
		opts.Cache = browser.MemoryCache()
	}
	b := browser.New(opts)
	defer b.Close()
	v := &view{tick: make(chan struct{}, 1)}
	tab := engine.NewTab(b, v, browser.Window{}, float64(o.w), float64(o.h), o.scale, false, "about:blank")
	defer tab.Close()
	pages := b.Pages()
	if len(pages) != 1 {
		return r, fmt.Errorf("%d pages", len(pages))
	}
	if o.seed != 0 {
		// (what ads and experiments a page shows is up to chance)
		pages[0].AddInitScript(fmt.Sprintf(seeded, o.seed))
	}
	if o.shifts {
		pages[0].AddInitScript(stability.Init(o.watch))
	}
	time.Sleep(100 * time.Millisecond) // (the blank page)
	v.mu.Lock()
	v.first = time.Time{}
	if o.frames != "" {
		v.capture = &capture{start: time.Now(), interval: o.frameInterval}
	}
	v.mu.Unlock()
	start, cpu0 := time.Now(), cpuTime()
	timing, err := awaitLoad(pages[0], start, o.timeout, func() { tab.Navigate(url) })
	if err != nil {
		return r, err
	}
	r.DCL, r.Load = timing.dcl, timing.load
	time.Sleep(o.settle)
	r.CPU = ms(cpuTime() - cpu0)
	v.mu.Lock()
	film := v.capture
	v.capture = nil
	if !v.first.IsZero() {
		r.Frame = ms(v.first.Sub(start))
	}
	v.mu.Unlock()

	if o.shifts {
		if err := r.sample(pages[0], "load", o.scroll > 0); err != nil {
			return r, err
		}
	}
	if o.cpu != "" && o.scrollProfile {
		if err := profile(); err != nil {
			return r, err
		}
	}
	if o.idle > 0 {
		cpu, at := cpuTime(), time.Now()
		time.Sleep(o.idle)
		r.Idle = 100 * float64(cpuTime()-cpu) / float64(time.Since(at))
	}
	cpu1 := cpuTime()
	var waits []float64
	var scrolled float64
steps:
	for i := range o.scroll {
		at := time.Now()
		y := float64(i+1) * 0.8 * float64(o.h)
		v.mu.Lock()
		end, shift := v.h-float64(o.h), v.shift
		v.mu.Unlock()
		if o.shifts {
			// Include a final short step on a page shorter than a viewport
			// of scrolling. There may be no room to scroll at all.
			y = min(y, end)
			if y <= scrolled {
				break
			}
		} else if y > end {
			break
		}
		// A step is done once the page is there and no tile near it waits
		// for a later frame. (The tab shows no frame where none changed.)
		tab.ScrollTo(0, y, shift, uint64(i+1))
		for time.Since(at) < 5*time.Second {
			var now float64
			_ = pages[0].DoFirst(func(c *browser.Context) {
				if c != nil {
					// (less what scroll anchoring moved it since)
					moved := c.ScrollShift() - shift
					_, now = c.ViewportScroll()
					now -= moved
				}
			})
			v.mu.Lock()
			more := v.more
			end := v.h - float64(o.h)
			v.mu.Unlock()
			if y > end+0.5 {
				break steps // (a dialog of the page's locks the scrolling)
			}
			if o.shifts && now > scrolled {
				scrolled = now
			}
			if math.Abs(now-y) < 1 && !more {
				break
			}
			select {
			case <-v.tick:
			case <-time.After(2 * time.Millisecond):
			}
		}
		waits = append(waits, ms(time.Since(at)))
		if d := 100*time.Millisecond - time.Since(at); d > 0 {
			time.Sleep(d)
		}
	}
	if len(waits) > 0 {
		slices.Sort(waits)
		r.ScrollP50, r.ScrollMax = waits[len(waits)/2], waits[len(waits)-1]
	}
	r.ScrollCPU = ms(cpuTime() - cpu1)
	if o.shifts && o.scroll > 0 {
		if scrolled > 0 {
			time.Sleep(o.settle)
		}
		if err := r.sample(pages[0], "scroll", false); err != nil {
			return r, err
		}
		phase := &r.Shifts[len(r.Shifts)-1]
		phase.Steps = len(waits)
		if scrolled == 0 {
			phase.Skipped = "page did not scroll"
			phase.Trace = stability.Trace{}
		}
	}

	cpu1 = cpuTime()
	waits = waits[:0]
	for i := range o.resize {
		at := time.Now()
		w := float64(o.w - 8*(i+1))
		tab.Resize(w, float64(o.h), o.scale)
		for time.Since(at) < 5*time.Second {
			v.mu.Lock()
			done := v.vw == w
			v.mu.Unlock()
			if done {
				break
			}
			select {
			case <-v.tick:
			case <-time.After(2 * time.Millisecond):
			}
		}
		waits = append(waits, ms(time.Since(at)))
	}
	if len(waits) > 0 {
		slices.Sort(waits)
		r.ResizeP50, r.ResizeMax = waits[len(waits)/2], waits[len(waits)-1]
	}
	r.ResizeCPU = ms(cpuTime() - cpu1)

	if o.mem != "" {
		if err := writeProfile("allocs", o.mem); err != nil {
			return r, err
		}
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	r.Alloc, r.GCs = float64(m.TotalAlloc)/1e6, m.NumGC
	r.RSS = peakRSS()
	runtime.GC()
	debug.FreeOSMemory()
	r.Rest = rss()
	runtime.ReadMemStats(&m)
	r.Live = float64(m.HeapAlloc) / 1e6
	if o.heap != "" {
		if err := writeProfile("heap", o.heap); err != nil {
			return r, err
		}
	}
	if film != nil {
		dir, err := film.save(o.frames)
		if err != nil {
			return r, err
		}
		r.Frames = dir
	}
	if err := r.journey(o, tab, pages[0]); err != nil {
		return r, err
	}
	r.Hits, r.Misses = tr.Hits.Load(), tr.Misses.Load()
	return r, nil
}

func writeProfile(kind, name string) error {
	f, err := os.Create(name)
	if err != nil {
		return err
	}
	defer f.Close()
	return pprof.Lookup(kind).WriteTo(f, 0)
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
