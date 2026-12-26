package browser

import (
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPageTransitionEvents(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<script>window.seen = []</script><iframe srcdoc="<script>
		window.onpageshow = window.onpagehide = e => {
			parent.seen.push([e.type, e instanceof PageTransitionEvent, e.target === document,
				e.currentTarget === window, e.bubbles, e.cancelable, e.persisted].join());
			e.preventDefault();
		};
	</script>"></iframe>`)
	got := eval(t, p, `document.querySelector('iframe').remove(); seen.join(' ')`)
	want := "pageshow,true,true,true,true,true,false pagehide,true,true,true,true,true,false"
	if got != want {
		t.Errorf("page transitions = %s, want %s", got, want)
	}
}

func TestLoopFailureClosesOnlyOnePage(t *testing.T) {
	b, p := newTestPage(t)
	other := b.NewPage()
	defer other.Close()
	if err := p.Do(func(c *Context) {
		c.addTask(time.Now(), func() { panic("broken internal timer") })
	}); err != nil && err != ErrPageClosed {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("broken page did not close")
	}
	p.Close()
	if !p.Crashed() || other.Crashed() {
		t.Error("only the failed page should report a crash")
	}
	if got := p.DoFirst(func(*Context) { t.Error("ran after failure") }); got != ErrPageClosed {
		t.Errorf("task returned %v", got)
	}
	if pages := b.Pages(); len(pages) != 1 || pages[0] != other {
		t.Fatal("wrong pages left open")
	}
	loadHTML(t, other, "<title>still here</title>")
	other.Close()
	if other.Crashed() {
		t.Error("normal close recorded as crash")
	}
}

// waitQueued waits until n DoFirst tasks are queued.
func waitQueued(t *testing.T, p *Page, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(p.first) < n {
		if time.Now().After(deadline) {
			t.Fatal("DoFirst task not queued")
		}
		time.Sleep(time.Millisecond)
	}
}

// block keeps the event loop busy until the channel it returns is closed.
func block(p *Page) (release chan struct{}) {
	started := make(chan struct{})
	release = make(chan struct{})
	p.post(func() {
		close(started)
		<-release
	})
	<-started
	return release
}

// A DoFirst task runs before the tasks the page queued: a window's frames
// and input get through while the page is busy.
func TestDoFirstBeforeQueuedTasks(t *testing.T) {
	_, p := newTestPage(t)
	var order []string // (on the loop)
	release := block(p)
	for range 3 {
		p.post(func() { order = append(order, "task") })
	}
	done := make(chan error)
	go func() { done <- p.DoFirst(func(*Context) { order = append(order, "first") }) }()
	waitQueued(t, p, 1)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	_ = p.Do(func(*Context) {}) // (after the tasks)
	if got := strings.Join(order, " "); got != "first task task task" {
		t.Errorf("order = %q, want the DoFirst task first", got)
	}
}

// Each timer is a task: a DoFirst task goes between two timers that are
// due together.
func TestDoFirstBetweenTimers(t *testing.T) {
	_, p := newTestPage(t)
	eval(t, p, `window.log = [];
setTimeout(() => { log.push('1'); const end = Date.now() + 300; while (Date.now() < end); });
setTimeout(() => log.push('2'))`)
	time.Sleep(50 * time.Millisecond) // (the first timer runs)
	if err := p.DoFirst(func(c *Context) { _, _ = c.Evaluate(`log.push('first')`) }); err != nil {
		t.Fatal(err)
	}
	waitFor(t, p, `log.join(' ')`, "1 first 2")
}

// Queue input synchronously from the first script. Its microtask runs
// first, then the input, then the next script, ahead of an ordinary task.
func TestDoFirstBetweenScripts(t *testing.T) {
	for _, typ := range []string{"", "type=module"} {
		t.Run(typ, func(t *testing.T) {
			_, p := newTestPage(t)
			p.AddBinding("queueInput")
			p.Subscribe(func(e Event) {
				if _, ok := e.(BindingCalledEvent); !ok {
					return
				}
				p.post(func() { _, _ = p.ctx.Evaluate(`log.push('task')`) })
				p.queueFirst(func(c *Context) {
					_, _ = c.Evaluate(`log.push('input')`)
				}, func(any) {})
			})
			loadHTML(t, p, fmt.Sprintf(`<!doctype html>
				<script %s>
				window.log = ['one']
				queueInput('')
				Promise.resolve().then(() => log.push('microtask'))
				log.push('end')
				</script>
				<script %s>log.push('two')</script>`, typ, typ))
			waitFor(t, p, `log.join(' ')`, "one end microtask input two task")
		})
	}
}

// After a DoFirst task, the page's queued tasks have their turn before the
// next DoFirst task goes ahead of them; with nothing queued, it runs at
// once.
func TestDoFirstPageTurn(t *testing.T) {
	_, p := newTestPage(t)
	if err := p.DoFirst(func(*Context) { time.Sleep(50 * time.Millisecond) }); err != nil {
		t.Fatal(err)
	}
	var turn time.Duration
	_ = p.Do(func(*Context) { turn = time.Until(p.firstNext) })
	if turn <= 0 || turn > firstTurn {
		t.Errorf("page's turn after a DoFirst task of 50ms = %v, want (0, %v]", turn, firstTurn)
	}

	var order []string                                                   // (on the loop)
	_ = p.Do(func(*Context) { p.firstNext = time.Now().Add(time.Hour) }) // the page's turn
	release := block(p)
	for range 3 {
		p.post(func() { order = append(order, "task") })
	}
	done := make(chan error)
	go func() { done <- p.DoFirst(func(*Context) { order = append(order, "first") }) }()
	waitQueued(t, p, 1)
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the DoFirst task waits although the page has nothing queued")
	}
	if got := strings.Join(order, " "); got != "task task task first" {
		t.Errorf("order = %q, want the page's tasks first", got)
	}
}

// A page that had no pause since the DoFirst task before has a shorter turn
// (busyShare).
func TestBusyPageTurn(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `shown`)
	if _, err := p.NewCompositor(nil).Frame(CompositeOptions{Live: true}); err != nil {
		t.Fatal(err)
	}
	var first, second float64
	for range 10 { // (the threads can pause, too)
		_ = p.Do(func(*Context) { p.firstNext = time.Time{} })
		release := block(p)
		done := make(chan struct{})
		var start, end time.Time
		work := func(*Context) {
			start = time.Now()
			time.Sleep(5 * time.Millisecond)
			end = time.Now()
		}
		// turn returns how many times as long as the task the page's turn is,
		// and ends it
		turn := func() float64 {
			n := float64(p.firstNext.Sub(end)) / float64(end.Sub(start))
			p.firstNext = time.Time{}
			return n
		}
		p.queueFirst(work, func(any) {})
		p.queueFirst(work, func(any) {})
		p.post(func() { first = turn() })
		p.post(func() { second = turn(); close(done) })
		close(release)
		<-done
		if math.Round(first) == firstShare && math.Round(second) == busyShare {
			return
		}
	}
	t.Errorf("the page's turns are %.2f and %.2f times as long as the tasks, want %d and %d", first, second, firstShare, busyShare)
}

// A frame that shows nothing new in the viewport gives the page a longer
// turn than one that does (unseenTurn).
func TestPageTurnAfterUnseenFrame(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(400, 300)
	loadHTML(t, p, `<body style="margin:0"><p id=top>top</p>
		<main style="background:#eee"><nav id=nav style="position:sticky;top:0">nav</nav>
		<div style="height:1500px"></div><table style="border-collapse:collapse"><tr><td style="border:1px solid">cell</table>
		<div id=gap style="height:3000px"></div><p id=end>end</p></main>`)
	cp := p.NewCompositor(nil)
	frame := func() (unseen bool) {
		t.Helper()
		for more := true; more; {
			f, err := cp.Frame(CompositeOptions{Live: true})
			if err != nil {
				t.Fatal(err)
			}
			_ = p.Do(func(*Context) { unseen = p.unseen })
			more = f.More
		}
		return unseen
	}
	frame()
	for _, step := range []struct {
		change string
		unseen bool
	}{
		{`end.textContent = "changed"`, true},
		{`document.getElementById("top").textContent = "changed"`, false},
		{`document.body.append("more")`, true},
		{`document.querySelector("main").append("more")`, true}, // (its background grows, and how far nav sticks)
		{`gap.before("more")`, true},
		{`document.querySelector("table").before("more")`, true}, // (its borders move)
		{`document.querySelector("main").style.background = "#ddd"`, false},
		{`nav.style.position = "static"`, false},
		{`scrollTo(0, 20)`, false},
	} {
		eval(t, p, step.change)
		if got := frame(); got != step.unseen {
			t.Errorf("after %s: unseen = %v, want %v", step.change, got, step.unseen)
		}
	}
}

// A window can paint what a click changed before the page's next task,
// after the click handler's microtasks. A script cannot claim that turn
// for itself with element.click().
func TestDoFirstAfterClick(t *testing.T) {
	for _, trusted := range []bool{true, false} {
		_, p := newTestPage(t)
		loadHTML(t, p, `<button id=b>go</button><script>
			window.log = []
			b.onclick = () => queueMicrotask(() => log.push("clicked"))
		</script>`)
		release := block(p)
		p.post(func() { p.ctx.Evaluate(`log.push("task")`) })
		done := func(r any) {
			if r != nil {
				t.Errorf("DoFirst panic: %v", r)
			}
		}
		p.queueFirst(func(c *Context) {
			if trusted {
				c.Click(findByID(c.doc, "b"))
			} else {
				c.Evaluate("b.click()")
			}
		}, done)
		p.queueFirst(func(c *Context) { c.Evaluate(`log.push("frame")`) }, done)
		close(release)
		want := "clicked task frame"
		if trusted {
			want = "clicked frame task"
		}
		waitFor(t, p, `log.join(" ")`, want)
	}
}

// While the user scrolls, a DoFirst task gives the page a shorter turn
// (scrollShare): the window's frames come at the display's rate.
func TestDoFirstPageTurnWhileScrolling(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<p style="height:3000px">tall</p>`)
	if err := p.DoFirst(func(c *Context) {
		c.ScrollViewportTo(0, 10) // (the user scrolls)
		time.Sleep(50 * time.Millisecond)
	}); err != nil {
		t.Fatal(err)
	}
	var turn time.Duration
	_ = p.Do(func(*Context) { turn = time.Until(p.firstNext) })
	if turn > scrollTurn {
		t.Errorf("page's turn after a DoFirst task of 50ms while scrolling = %v, want at most %v", turn, scrollTurn)
	}
}

// Timers and queued tasks run in the order they became due: neither the
// timers nor the tasks of a busy page hold up the others.
func TestTimersAndTasksInOrder(t *testing.T) {
	_, p := newTestPage(t)
	eval(t, p, `window.log = []; window.note = (s) => { log.push(s) }`)
	note := func(s string) func() {
		return func() { _, _ = p.ctx.Evaluate("note('" + s + "')") }
	}
	release := block(p)
	var queued time.Time // task 2
	p.post(func() {
		note("task 1")()
		p.ctx.addTask(queued.Add(time.Millisecond), note("timer after"))
		p.ctx.addTask(queued.Add(-time.Millisecond), note("timer before"))
		p.ctx.addTask(queued.Add(-time.Second), note("timer long due"))
	})
	p.post(note("task 2"))
	q := &p.tasks.lanes[laneMain]
	queued = q.tasks[len(q.tasks)-1].at
	time.Sleep(3 * time.Millisecond) // (every timer is due)
	close(release)
	waitFor(t, p, `log.join(', ')`, "task 1, timer long due, timer before, task 2, timer after")
}

// While the page has work waiting, other sites' frames get a part of the
// event loop's time, and all of it otherwise.
func TestOtherSitesFramesGiveWay(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/" {
			other := strings.Replace("http://"+r.Host, "127.0.0.1", "localhost", 1)
			fmt.Fprintf(w, `<iframe src=/same></iframe><iframe src=%s/other></iframe><iframe srcdoc=x></iframe><iframe sandbox src=/sandboxed></iframe>`, other)
			return
		}
		fmt.Fprintf(w, `%s<iframe srcdoc="in %s"></iframe>`, r.URL.Path[1:], r.URL.Path[1:])
	}))
	defer site.Close()
	_, p := newTestPage(t)
	openSite(t, p, site.URL)
	lanes := map[string]lane{}
	var other *Context
	_ = p.Do(func(c *Context) {
		for _, d := range p.frameContexts() {
			text := textContent(d.doc)
			if lanes[text] = d.lane.load(); text == "other" {
				other = d
			}
		}
	})
	want := map[string]lane{"same": laneMain, "in same": laneMain, "x": laneMain, "other": laneAside, "in other": laneAside,
		"sandboxed": laneAside, "in sandboxed": laneAside}
	if !maps.Equal(lanes, want) {
		t.Errorf("lanes = %v, want %v", lanes, want)
	}
	if other == nil {
		t.Fatal("no document of the other site")
	}
	var order strings.Builder // (on the loop)
	task := func(s string) func() {
		return func() {
			order.WriteString(s)
			time.Sleep(2 * time.Millisecond)
		}
	}
	release := block(p)
	for range 6 {
		other.post(task("o"))
	}
	for range 12 {
		p.post(task("p"))
	}
	done := make(chan struct{})
	other.post(func() { close(done) })
	close(release)
	<-done
	got := order.String()
	if n := strings.Count(got[:12], "o"); !strings.HasPrefix(got, "p") || n < 2 || n > 4 {
		t.Errorf("order = %s, want the page's tasks (p) to have about 3/4 of the time", got)
	}
}

// A slow paint can hold off another paint, not the user's next input.
// The second input must not keep the page's own tasks off the loop.
func TestInputDuringFrameDelay(t *testing.T) {
	_, p := newTestPage(t)
	var order []string
	_ = p.Do(func(*Context) { p.firstNext = time.Now().Add(time.Hour) })
	release := block(p)
	for range 2 {
		p.post(func() { order = append(order, "page") })
	}
	p.postInput(func() { order = append(order, "key") })
	p.postInput(func() { order = append(order, "click") })
	p.queueFirst(func(*Context) { order = append(order, "paint") }, func(any) {})
	close(release)
	done := make(chan struct{})
	p.queueFirst(func(*Context) { close(done) }, func(any) {})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("waiting on paint")
	}
	if got := strings.Join(order, " "); got != "key page click page paint" {
		t.Errorf("task order %q", got)
	}
}

// A busy page must be able to show the effect of a real key or pointer
// press promptly. Neither script events nor mouse movement may continually
// take the page's turn away.
func TestFrameAfterDiscreteInput(t *testing.T) {
	for _, tc := range []struct {
		name  string
		event func(*Context)
		first bool
	}{
		{"type", func(c *Context) { c.KeyDown(KeyInit{Key: "a", Text: "a", Code: "KeyA"}) }, true},
		{"press", func(c *Context) { c.MouseEvent("mousePressed", MouseInit{X: 20, Y: 20, Buttons: 1}) }, true},
		{"move", func(c *Context) { c.MouseEvent("mouseMoved", MouseInit{X: 20, Y: 20}) }, false},
		{"script", func(c *Context) { c.Evaluate(`i.dispatchEvent(new KeyboardEvent("keydown"))`) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, p := newTestPage(t)
			loadHTML(t, p, `<!doctype html><input id=i><script>i.focus()</script>`)
			release := block(p)
			var ran bool
			p.post(func() { ran = true })
			p.postInput(func() {
				p.firstNext = time.Now().Add(time.Hour)
				tc.event(p.ctx)
			})
			done := make(chan bool, 1)
			p.queueFirst(func(*Context) { done <- !ran }, func(any) {})
			close(release)
			select {
			case first := <-done:
				if first != tc.first {
					t.Errorf("frame before page task = %v, want %v", first, tc.first)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("waiting for frame")
			}
		})
	}
}

func TestInputBetweenScriptsDuringFrameDelay(t *testing.T) {
	_, p := newTestPage(t)
	p.AddBinding("queueInput")
	p.Subscribe(func(e Event) {
		if _, ok := e.(BindingCalledEvent); !ok {
			return
		}
		p.firstNext = time.Now().Add(time.Hour)
		p.postInput(func() { _, _ = p.ctx.Evaluate("log.push('key')") })
	})
	loadHTML(t, p, `<!doctype html>
	    <script>window.log=[];queueInput(''); Promise.resolve().then(()=>log.push('microtask'))</script>
	    <script>log.push('next')</script>`)
	waitFor(t, p, "log.join(' ')", "microtask key next")
}

func TestInputBurstWakesIdleLoop(t *testing.T) {
	_, p := newTestPage(t)
	release := block(p)
	count := 0
	for range 9 {
		p.postInput(func() { count++ })
	}
	close(release)
	done := make(chan error, 1)
	go func() { done <- p.DoInput(func(*Context) { count++ }) }()
	select {
	case err := <-done:
		if err != nil || count != 10 {
			t.Fatalf("input burst: %v, count %d", err, count)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("lost a wake-up")
	}
}

func TestInputDuringHTMLParsing(t *testing.T) {
	_, p := newTestPage(t)
	p.AddBinding("watch")
	p.Subscribe(func(e Event) {
		if _, ok := e.(BindingCalledEvent); !ok {
			return
		}
		c := p.ctx
		c.SetMutationHook(func(m MutationInfo) {
			if len(m.Added) == 0 || !isTag(m.Added[0], "i") {
				return
			}
			c.SetMutationHook(nil)
			p.post(func() { _, _ = c.Evaluate("log.push('task')") })
			p.postInput(func() { _, _ = c.Evaluate("log.push(document.querySelectorAll('i').length)") })
		})
	})
	loadHTML(t, p, `<!DOCTYPE html><script>window.log=[];watch('')</script><body>`+strings.Repeat("<i></i>", 320)+`<script>log.push('end')</script>`)
	waitFor(t, p, `log.length`, "3")
	if got := eval(t, p, `[log[0] > 0 && log[0] <= 32, log[1], log[2], document.querySelectorAll('i').length].join()`); got != "true,end,task,320" {
		t.Fatalf("input did not interrupt and resume parsing: %s (%s)", got, eval(t, p, "log.join()"))
	}
}
