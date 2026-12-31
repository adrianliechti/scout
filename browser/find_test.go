package browser

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// findPage is a page whose finds a test follows.
type findPage struct {
	*Page
	t    *testing.T
	cp   *Compositor
	w    *testWindow
	told FindEvent
}

func newFindPage(t *testing.T, src string) *findPage {
	t.Helper()
	_, p := newTestPage(t)
	p.SetViewport(400, 300)
	loadHTML(t, p, src)
	fp := &findPage{Page: p, t: t, cp: p.NewCompositor(nil), w: newTestWindow(t)}
	p.Subscribe(func(ev Event) {
		if ev, ok := ev.(FindEvent); ok {
			fp.told = ev
		}
	})
	return fp
}

// do runs fn on the page and returns what it told of the search: "current
// of matches".
func (p *findPage) do(fn func(c *Context)) (out string) {
	p.t.Helper()
	if err := p.Do(func(c *Context) {
		fn(c)
		out = fmt.Sprintf("%d of %d", p.told.Index, p.told.Count)
		if p.told.More {
			out += "+"
		}
	}); err != nil {
		p.t.Fatal(err)
	}
	return out
}

func (p *findPage) search(text string, words bool) string {
	p.t.Helper()
	return p.do(func(c *Context) { c.Find(text, FindOptions{WordStarts: words}) })
}

func (p *findPage) next(back bool) string {
	p.t.Helper()
	return p.do(func(c *Context) { c.FindNext(back) })
}

// frame renders a live frame and checks that what changed since the last one
// is all that did: the window shows what a frame afresh does.
func (p *findPage) frame(what string) *image.RGBA {
	p.t.Helper()
	draw := func(cp *Compositor, w *testWindow) *image.RGBA {
		for {
			f, err := cp.Frame(CompositeOptions{Scale: 1, TileSize: 128, Live: true, Budget: time.Second})
			if err != nil {
				p.t.Fatal(err)
			}
			w.apply(f)
			if !f.Changed() {
				return w.compose(f.ScrollX, f.ScrollY)
			}
		}
	}
	got, want := draw(p.cp, p.w), draw(p.NewCompositor(nil), newTestWindow(p.t))
	if n, worst := diffRGBA(want, got, 8); n > 0 {
		p.t.Errorf("%s: %d channels differ from a frame afresh (worst %d)", what, n, worst)
	}
	if dir := os.Getenv("SCOUT_FIND_DEBUG"); dir != "" {
		var b bytes.Buffer
		_ = png.Encode(&b, got)
		name := strings.NewReplacer(" ", "-", "/", "-").Replace(p.t.Name() + "-" + what)
		_ = os.WriteFile(filepath.Join(dir, name+".png"), b.Bytes(), 0o644)
	}
	return got
}

func TestFindText(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		body, text string
		words      bool
		want       string
	}{
		{`<p>One stone, one bone`, "one", false, "1 of 4"},
		{`<p>One stone, one bone`, "one", true, "1 of 2"},
		{`<p>One stone`, "", false, "0 of 0"},
		{`<p>One stone`, "  ", false, "0 of 0"},
		{`<p>One stone`, "two", false, "0 of 0"},
		// in several elements, but not in several blocks
		{`<p>el<b>ektr</b><i>isch</i>`, "elektrisch", false, "1 of 1"},
		{`<p>elek</p><p>trisch`, "elektrisch", false, "0 of 0"},
		{`<p>elek<br>trisch`, "elektrisch", false, "0 of 0"},
		{"<p>two\n   <b> words</b>", "two words", false, "1 of 1"},
		{`<p>two&nbsp;words`, "two words", false, "1 of 1"},
		// accents
		{`<p>Über uber`, "uber", false, "1 of 2"},
		{`<p>Über uber U&#x308;BER`, "über", false, "1 of 2"},
		{`<p>Straße STRASSE`, "strasse", false, "1 of 2"},
		{`<p>Straße`, "straß", false, "1 of 1"},
		{`<p>ﬁnd “it” isn’t`, `find "it" isn't`, false, "1 of 1"},
		{`<p>Donau&shy;dampf&#x200b;schiff`, "donaudampfschiff", false, "1 of 1"},
		{`<p>が か`, "か", false, "1 of 1"},
		{`<p>東京都`, "京", true, "1 of 1"},
		{`<p>aaaa`, "aa", false, "1 of 2"},
		// what doesn't show
		{`<p>a<span hidden>a</span><span style="visibility:hidden">a</span><script>a</script>`, "a", false, "1 of 1"},
		{`<div style="position:absolute;width:1px;height:1px;overflow:hidden">a</div><details><summary>a</summary>a</details>`, "a", false, "1 of 1"},
		{`<input value=a><textarea>a</textarea><select><option>a</select><button>a</button>`, "a", false, "1 of 1"},
		{`<p style="text-transform:uppercase">straße`, "STRASSE", false, "1 of 1"},
	} {
		t.Run(c.body+" "+c.text, func(t *testing.T) {
			t.Parallel()
			p := newFindPage(t, `<!DOCTYPE html>`+c.body)
			if got := p.search(c.text, c.words); got != c.want {
				t.Errorf("%q: %s, want %s", c.text, got, c.want)
			}
		})
	}
}

// Shadow trees, and what is laid out only in view.
func TestFindTrees(t *testing.T) {
	t.Parallel()
	p := newFindPage(t, `<!DOCTYPE html><div id=host>word</div>
		<div style="height:5000px"></div><div style="content-visibility:auto;contain-intrinsic-size:100px 100px"><p id=far>word</div>
		<script>host.attachShadow({ mode: 'open' }).innerHTML = 'word <slot></slot> word'</script>`)
	if got := p.search("word", false); got != "1 of 4" {
		t.Error(got)
	}
	if got := p.next(true); got != "4 of 4" {
		t.Error(got)
	}
	if got := eval(t, p.Page, `(() => { const r = far.getBoundingClientRect(); return r.top >= 0 && r.bottom <= innerHeight })()`); got != "true" {
		t.Error("the last match is out of view")
	}
	p.frame("trees")
}

func TestFindNext(t *testing.T) {
	t.Parallel()
	p := newFindPage(t, `<!DOCTYPE html><style>body { margin: 0 } p { margin: 0 0 1000px } header { position: fixed; top: 0; height: 80px; width: 100%; background: teal }</style>
		<header>menu</header><div style="height:100px"></div><p id=a>word 1<p id=b>word 2<p id=c>word 3`)
	top := func(id string) string { return eval(t, p.Page, `Math.round(`+id+`.getBoundingClientRect().top)`) }
	eval(t, p.Page, `scrollTo(0, 500)`)
	for _, step := range []struct {
		do   func() string
		want string
		id   string
	}{
		{func() string { return p.search("w", false) }, "2 of 3", "b"}, // from where it is scrolled
		{func() string { return p.search("word", false) }, "2 of 3", "b"},
		{func() string { return p.next(false) }, "3 of 3", "c"},
		{func() string { return p.next(false) }, "1 of 3", "a"},
		{func() string { return p.next(true) }, "3 of 3", "c"},
		{func() string { return p.search("word 2", false) }, "1 of 1", "b"},
		{func() string { return p.next(false) }, "1 of 1", "b"},
	} {
		if got := step.do(); got != step.want {
			t.Errorf("%s, want %s", got, step.want)
		}
		var y float64
		if _, err := fmt.Sscan(top(step.id), &y); err != nil || y < 80 || y > 280 {
			t.Errorf("%s: match at %v, out of view", step.want, y)
		}
	}
	// a match under the header is not in view
	eval(t, p.Page, `scrollTo(0, b.offsetTop - 20)`)
	p.next(false)
	var y float64
	if _, err := fmt.Sscan(top("b"), &y); err != nil || y < 130 || y > 150 {
		t.Errorf("the match under the header is at %v, not in the middle", y)
	}

	// the match is selected in the end
	p.do(func(c *Context) { c.FindDone() })
	if got := eval(t, p.Page, `getSelection().toString() + getSelection().anchorNode.parentNode.id`); got != "word 2b" {
		t.Errorf("selected %q", got)
	}
}

// The matches follow the page as it changes, and another page ends it.
func TestFindChanges(t *testing.T) {
	t.Parallel()
	p := newFindPage(t, `<!DOCTYPE html><p id=a>word<p id=b>word<p id=c>word`)
	p.search("word", false)
	if got := p.next(false); got != "2 of 3" {
		t.Fatal(got)
	}
	for _, step := range [][2]string{
		{`a.before('word ', 'word')`, "4 of 5"},
		{`a.remove()`, "3 of 4"},
		{`b.hidden = true`, "3 of 3"},
		{`document.body.textContent = ''`, "0 of 0"},
		{`document.body.textContent = 'word'`, "1 of 1"},
	} {
		eval(t, p.Page, step[0]+`; 0`)
		// A slow search (in particular under -race) can defer the next
		// one for longer than the minimum pause.
		var wait time.Duration
		p.do(func(*Context) {
			d := p.find.docs[0]
			wait = max(findPause, findShare*d.took) - time.Since(d.when)
		})
		time.Sleep(wait)
		p.frame(step[0])
		if got := p.do(func(*Context) {}); got != step[1] {
			t.Errorf("%s: %s, want %s", step[0], got, step[1])
		}
	}
	loadHTML(t, p.Page, `<p>word`)
	p.frame("another page")
	if p.do(func(*Context) {}); !p.told.Done {
		t.Error("the search goes on in another page")
	}
}

// What the window shows: incremental frames have what frames afresh have, in
// all kinds of layers.
func TestFindFrames(t *testing.T) {
	t.Parallel()
	for name, src := range map[string]string{
		"light":  `<body style="font:16px sans-serif"><h2>The word</h2><p>Some words, and a <b>wo</b>rd in parts. <a href=#>word</a>`,
		"dark":   `<body style="font:16px sans-serif;background:#222;color:#aaa"><h2>The word</h2><p>Some words, and a <b>wo</b>rd in parts.`,
		"sticky": `<body style="height:2000px"><header style="position:sticky;top:0;background:gold">word</header><p>word<div style="position:fixed;bottom:0;background:#0f08">word</div>`,
		"scroll": `<div id=s style="height:100px;overflow:auto;border:2px solid"><p>word<p style="margin-top:200px">word</div>word`,
		"scaled": `<div style="transform:scale(1.5);transform-origin:0 0">a word</div><br><div style="transform:rotate(20deg);width:100px">a word</div>`,
		"faded":  `<div style="opacity:.5">a word</div><div style="filter:blur(1px)">a word</div><div style="writing-mode:vertical-rl">a word</div><div dir=rtl>a word</div>`,
		"frame":  `<p>word<iframe style="width:200px;height:120px" srcdoc="<body style='background:pink'>a word<p>word"></iframe><p>word`,
		"dialog": `<h2>The word</h2><footer style="position:fixed;bottom:0;background:gold">a word</footer><iframe style="position:fixed;inset:0;width:100%;height:100%;border:0" srcdoc="<body style='background:#0006'><p style='margin:90px;background:#fff'>a word</p>"></iframe>`,
		"canvas": `<p>word<canvas id=k width=100 height=50></canvas><script>const g = k.getContext('2d'); g.fillStyle = 'red'; g.fillRect(0, 0, 100, 50)</script>`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newFindPage(t, `<!DOCTYPE html>`+src)
			before := p.frame("before")
			first := p.search("word", false)
			var n int
			if _, err := fmt.Sscanf(first, "1 of %d", &n); err != nil || n < 2 && name != "canvas" {
				t.Fatal(first)
			}
			p.frame("1")
			for i := range n {
				p.next(false)
				p.frame(fmt.Sprint(i + 2))
			}
			p.search("wor", false)
			p.frame("shorter")
			p.search("nothing", false)
			p.frame("nothing")
			p.search("word", false)
			p.frame("again")
			eval(t, p.Page, `scrollTo(0, 100)`)
			p.frame("scrolled")
			p.do(func(c *Context) { c.FindDone(); c.collapseSelection(c.doc, 0) })
			eval(t, p.Page, `scrollTo(0, 0); if (window.s) s.scrollTop = 0; 0`)
			after := p.frame("after")
			if n, worst := diffRGBA(before, after, 8); n > 0 {
				t.Errorf("%d channels differ from before the search (worst %d)", n, worst)
			}
		})
	}
}

// The page dims once, also where it shows through something: a frame with a
// translucent background (as consent dialogs have) or a backdrop filter.
func TestFindDimsThrough(t *testing.T) {
	t.Parallel()
	const frame = `<iframe style="position:%s;left:0;top:0;width:400px;height:300px;border:0;%s" srcdoc="<body style='background:rgba(0,0,0,.4)'>"></iframe>`
	for name, over := range map[string]string{
		"nothing":  ``,
		"frame":    fmt.Sprintf(frame, "absolute", ""),
		"fixed":    fmt.Sprintf(frame, "fixed", ""),
		"scaled":   fmt.Sprintf(frame, "absolute", "transform:scale(1.5)"),
		"rotated":  fmt.Sprintf(frame, "absolute", "transform:rotate(180.5deg) scale(2)"),
		"group":    fmt.Sprintf(frame, "absolute", "opacity:.5"),
		"filtered": `<div style="opacity:.99">` + fmt.Sprintf(frame, "absolute", "filter:contrast(1)") + `</div>`,
		"two":      fmt.Sprintf(frame, "absolute", "") + fmt.Sprintf(frame, "absolute", "left:100px"),
		"backdrop": `<div style="position:absolute;left:0;top:0;width:400px;height:300px;backdrop-filter:blur(2px)"></div>`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newFindPage(t, `<!DOCTYPE html><body style="margin:0;background:#fff;font:40px sans-serif">
				<div style="position:absolute;left:20px;top:20px">word</div><div style="position:absolute;left:180px;top:20px">word</div>`+over)
			before := p.frame("before")
			if got := p.search("word", false); got != "1 of 2" {
				t.Fatal(got)
			}
			after := p.frame("after")
			near := func(what string, got, want int) {
				if got < want-4 || got > want+4 {
					t.Errorf("%s: %d, want about %d", what, got, want)
				}
			}
			level := func(m *image.RGBA, x, y int) int { return int(m.RGBAAt(x, y).G) }
			near("the page", level(after, 360, 200), level(before, 360, 200)*6/10)
			// (between the letters of the other match and its edge)
			near("a match", level(after, 200, 26), level(before, 200, 26))
			if c := after.RGBAAt(40, 26); int(c.R)-int(c.B) < 60 {
				t.Errorf("the current match is %v, not yellow", c)
			}
		})
	}
}

// A screenshot shows the page, not the search.
func TestFindScreenshot(t *testing.T) {
	t.Parallel()
	p := newFindPage(t, `<p>word`)
	shot := func() []byte {
		b, err := p.Screenshot(t.Context(), ScreenshotOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	before := shot()
	p.search("word", false)
	p.frame("found")
	if !bytes.Equal(before, shot()) {
		t.Error("a screenshot shows the search")
	}
}

func BenchmarkFind(b *testing.B) {
	br := New(Options{})
	defer br.Close()
	p := br.NewPage()
	if err := p.SetContent(b.Context(), strings.Repeat(`<p>The <b>quick</b> brown fox jumps over the lazy dog, again and again and again.`, 5000)); err != nil {
		b.Fatal(err)
	}
	for _, text := range []string{"e", "quick brown"} {
		b.Run(text, func(b *testing.B) {
			for b.Loop() {
				_ = p.Do(func(c *Context) {
					c.page.find = nil
					c.Find(text, FindOptions{})
					c.page.find.highlight(c, nil)
				})
			}
		})
	}
}
