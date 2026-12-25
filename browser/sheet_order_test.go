package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestSheetOrder checks what waits for the style sheets that load: scripts,
// the parser, rendering and the load event. The results are Chrome's: what
// the page logs, with * once the slow sheet arrived, z once the parser
// reached the end, and S where its styles apply. The slow sheet waits for a
// timer of the page, which a blocked event loop would not run.
func TestSheetOrder(t *testing.T) {
	const log = `<script>window.log = []; window.L = n => log.push(n + (window.slow ? '*' : '') + (document.querySelector('#z') ? 'z' : ''));
		window.S = () => getComputedStyle(document.documentElement).color == 'rgb(1, 2, 3)' ? 'S' : '-';
		requestAnimationFrame(() => L('raf')); document.addEventListener('DOMContentLoaded', () => L('dcl')); addEventListener('load', () => L('load'));
		setTimeout(() => { L('timer'); window.slow = 1; navigator.sendBeacon('/go') }, 100)</script>`
	const slow = `<link rel=stylesheet href=/slow.css onload="L('sheet')">`
	const inline = `<script>L('inline' + S())</script>`
	const missing = ` onload="L('sheet')" onerror="L('error')"`
	for _, tc := range [][3]string{
		{"head", log + slow + inline + `<script src=/a.js></script></head><body><p id=z>x`, "timer inlineS* sheet* aS* dcl*z load*z raf*z"},
		{"head without scripts", log + slow + `</head><body><p id=z>x`, "dclz timerz sheet*z load*z raf*z"},
		{"print", log + `<link rel=stylesheet media=print href=/slow.css onload="L('sheet')">` + inline + `</head><body><p id=z>x`, "inline- dclz rafz timerz sheet*z load*z"},
		{"print until loaded", log + `<link rel=stylesheet media=print href=/slow.css onload="this.media = 'all'; L('sheet' + S())">` + inline + `</head><body><p id=z>x`, "inline- dclz rafz timerz sheetS*z load*z"},
		{"alternate", log + `<link rel="alternate stylesheet" title=x href=/slow.css onload="L('sheet')">` + inline + `</head><body><p id=z>x`, "inline- dclz rafz timerz sheet*z load*z"},
		{"disabled", log + `<link id=k rel=stylesheet disabled href=/slow.css onload="L('sheet')">` + inline + `<script>setTimeout(() => { L(k.sheet + '' + k.disabled); k.disabled = false }, 200)</script></head><body><p id=z>x`,
			"inline- dclz loadz rafz timerz nulltrue*z sheet*z"},
		{"imported by a style", log + `<style onload="L('sheet')">@import "/slow.css"</style>` + inline + `</head><body><p id=z>x`, "timer inlineS* sheet* dcl*z load*z raf*z"},
		{"imported by a link", log + `<link rel=stylesheet href=/import.css onload="L('sheet')">` + inline + `</head><body><p id=z>x`, "timer inlineS* sheet* dcl*z load*z raf*z"},
		{"missing", log + `<link rel=stylesheet href=/slowmissing.css` + missing + `>` + inline + `</head><body><p id=z>x`, "timer inline-* error* dcl*z load*z raf*z"},
		{"missing import", log + `<style` + missing + `>@import "/slowmissing.css"</style>` + inline + `</head><body><p id=z>x`, "timer inline-* error* dcl*z load*z raf*z"},
		{"body", log + `</head><body><p>a</p>` + slow + `<p id=z>x</p>` + inline, "raf timer sheet* inlineS*z dcl*z load*z"},
		{"body without scripts", log + `</head><body><p>a</p>` + slow + `<p id=z>x</p>`, "raf timer sheet* dcl*z load*z"},
		{"body, print", log + `</head><body><p>a</p><link rel=stylesheet media=print href=/slow.css onload="L('sheet')"><p id=z>x</p>` + inline, "inline-z dclz rafz timerz sheet*z load*z"},
		{"scripted", log + `<script>{ const l = document.createElement('link'); l.rel = 'stylesheet'; l.href = '/slow.css'; l.onload = () => L('sheet'); document.head.append(l); L('sheets' + document.styleSheets.length + l.sheet) }</script>` + inline + `</head><body><p id=z>x`,
			"sheets0null inline- dclz rafz timerz sheet*z load*z"},
		{"blocking", log + `<script>{ const l = document.createElement('link'); l.rel = 'stylesheet'; l.blocking = 'render'; l.href = '/slow.css'; l.onload = () => L('sheet'); document.head.append(l) }</script>` + inline + `</head><body><p id=z>x`,
			"inline- dclz timerz sheet*z load*z raf*z"},
		{"written", log + `<script>document.write('<link rel=stylesheet href=/slow.css onload="L(\'sheet\')">'); L('after')</script>` + inline + `</head><body><p id=z>x`, "after timer inlineS* sheet* dcl*z load*z raf*z"},
		{"written in the body", log + `</head><body><p>a</p><script>document.write('<link rel=stylesheet href=/slow.css><p>w</p>'); L('after' + document.querySelectorAll('p').length)</script><p id=z>x</p>`,
			"after1 raf timer dcl*z load*z"},
	} {
		t.Run(tc[0], func(t *testing.T) {
			t.Parallel()
			arrive := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := r.URL.Path
				if strings.Contains(path, "slow") {
					select {
					case <-arrive:
					case <-time.After(5 * time.Second):
					}
				}
				switch {
				case path == "/go":
					close(arrive)
				case path == "/a.js":
					w.Header().Set("Content-Type", "text/javascript")
					fmt.Fprint(w, "L('a' + S())")
				case path == "/import.css":
					w.Header().Set("Content-Type", "text/css")
					fmt.Fprint(w, `@import "/slow.css";`)
				case path == "/slow.css":
					w.Header().Set("Content-Type", "text/css")
					fmt.Fprint(w, `:root { color: rgb(1, 2, 3) }`)
				case path == "/":
					w.Header().Set("Content-Type", "text/html")
					fmt.Fprint(w, "<!DOCTYPE html><head>"+tc[1])
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			b := New(Options{})
			defer b.Close()
			p := b.NewPage()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := p.Navigate(ctx, srv.URL); err != nil {
				t.Fatal(err)
			}
			got := ""
			for range 300 {
				if got = eval(t, p, "log.join(' ')"); strings.Count(got, " ") >= strings.Count(tc[2], " ") {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if i := strings.Index(got, " raf*"); i >= 0 {
				// (when the frame that waited comes after the sheet is up
				// to the clock)
				raf, rest, _ := strings.Cut(got[i+1:], " ")
				got = strings.TrimSpace(got[:i+1]+rest) + " " + raf
			}
			if got != tc[2] {
				t.Errorf("got  %s\nwant %s", got, tc[2])
			}
		})
	}
}

// A style preload doesn't apply the sheet or hold up the document. A
// script after a blocking sheet can still listen for the pending download
// and turn the hint into a stylesheet when it arrives.
func TestStylePreload(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	var requests atomic.Int32
	arrive := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html>
<link id=hint rel=preload as=style href=/more.css>
<link rel=stylesheet href=/base.css>
<script>
window.log = [];
const link = document.getElementById('hint');
link.onload = () => {
  log.push(link.rel + ':' + !!link.sheet + ':' + getComputedStyle(document.documentElement).color);
  if (link.rel === 'preload') link.rel = 'stylesheet';
};
addEventListener('load', () => log.push('page'));
</script>`)
		case "/base.css":
			w.Header().Set("Content-Type", "text/css")
			fmt.Fprint(w, `:root { color: rgb(1, 2, 3) }`)
		case "/more.css":
			requests.Add(1)
			select {
			case <-arrive:
			case <-ctx.Done():
				return
			}
			w.Header().Set("Content-Type", "text/css")
			fmt.Fprint(w, `:root { color: rgb(4, 5, 6) !important }`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer cancel()
	_, p := newTestPage(t)
	if err := p.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, "log.join()"); got != "page" {
		t.Errorf("while preloading: %q, want page", got)
	}
	close(arrive)
	if err := p.WaitIdle(ctx, 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got, want := eval(t, p, "log.join('|')"), "page|preload:false:rgb(1, 2, 3)|stylesheet:true:rgb(4, 5, 6)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("style sheet requested %d times, want 1", n)
	}
}

// Hints for the same resource share the download. Changing rel before
// it arrives supersedes the hint's event, and a failed hint fires error.
func TestStylePreloadEvents(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><script>
window.log = [];
function hint(id, href) {
  const l = document.createElement('link');
  l.rel = 'preload';
  l.href = href;
  l.onload = l.onerror = e => log.push(id + ':' + e.type + ':' + !!l.sheet);
  document.head.append(l);
  l.as = 'style';
  return l;
}
hint('gone', '/a.css').remove();
hint('hint', '/a.css');
hint('early', '/a.css').rel = 'stylesheet';
hint('bad', '/missing.css');
</script>`)
		case "/a.css":
			requests.Add(1)
			w.Header().Set("Content-Type", "text/css")
			fmt.Fprint(w, "body { color: green }")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	openSite(t, p, srv.URL)
	if got, want := eval(t, p, "log.sort().join()"), "bad:error:false,early:load:true,hint:load:false"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("style sheet requested %d times, want 1", n)
	}
}

// TestFramesWaitForSheets: a window shows no page, and no frame of one,
// whose head's style sheets still load, and the event loop goes on.
func TestFramesWaitForSheets(t *testing.T) {
	arrive := make(chan struct{})
	const frame = `<head><link rel=stylesheet href=/slow.css></head><body style="margin:0"><div>frame</div>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow.css" {
			<-arrive
			w.Header().Set("Content-Type", "text/css")
			fmt.Fprint(w, `div { background: rgb(0, 128, 0); height: 50px; color: transparent }`)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/frame" {
			fmt.Fprint(w, `<body style="margin:0"><iframe src="/page" style="border:0;width:100px;height:50px;background:red"></iframe>`)
			return
		}
		fmt.Fprint(w, frame)
	}))
	defer srv.Close()
	b := New(Options{})
	defer b.Close()
	page, outer := b.NewPage(), b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 2)
	go func() { done <- page.Navigate(ctx, srv.URL+"/page") }()
	go func() { done <- outer.Navigate(ctx, srv.URL+"/frame") }()
	ready := func(p *Page, src string) {
		for range 500 {
			if eval(t, p, src) == "true" {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s: not in time", src)
	}
	ready(page, `document.readyState != 'loading' && !!document.querySelector('div')`)
	ready(outer, `{ const f = document.querySelector('iframe'); !!f && !!f.contentDocument.querySelector('div') }`)
	pc, oc := page.NewCompositor(nil), outer.NewCompositor(nil)
	if f, err := pc.Frame(CompositeOptions{Live: true}); err != nil || !f.Deferred {
		t.Errorf("the page shows before its style sheet: %v", err)
	}
	if f, err := oc.Frame(CompositeOptions{Live: true}); err != nil || f.Deferred {
		t.Errorf("the page around the frame waits: %v", err)
	}
	pixel := func() string {
		img, err := outer.ScreenshotImage(ctx, ScreenshotOptions{})
		if err != nil {
			t.Fatal(err)
		}
		c := img.RGBAAt(5, 40)
		return fmt.Sprint(c.R, c.G, c.B)
	}
	if got := pixel(); got != "255 0 0" {
		t.Errorf("the frame shows %s before its style sheet", got)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(arrive)
	}()
	// a screenshot is of the page with its style sheets
	img, err := page.ScreenshotImage(ctx, ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if c := img.RGBAAt(5, 40); c.R != 0 || c.G != 128 {
		t.Errorf("the screenshot shows %v", c)
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if f, err := pc.Frame(CompositeOptions{Live: true}); err != nil || f.Deferred {
		t.Errorf("the page doesn't show: %v", err)
	}
	if got := pixel(); got != "0 128 0" {
		t.Errorf("the frame shows %s with its style sheet", got)
	}
}
