package browser

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestRequestHook: whatever makes a request, the hook sees it before the
// network does, each redirect too, and what it refuses is not made.
func TestRequestHook(t *testing.T) {
	s := &policySite{pages: map[string]string{
		"a.test/": "\n\n" + `<link rel=stylesheet href=https://evil.test/s.css><link rel=preload as=script href=https://evil.test/pre.js><script src=https://evil.test/s.js onerror="window.err = 1"></script>
<script src=/go.js></script><script type=module>import 'https://evil.test/m.js'</script><img src=https://evil.test/i.png><iframe src=https://evil.test/f></iframe>
<style>@import 'https://evil.test/i.css'; @font-face { font-family: f; src: url(https://evil.test/f.woff2) } p { font-family: f; background: url(https://evil.test/bg.png) }</style><p>x</p>
<a id=a href=https://evil.test/link>x</a><a id=r href=/go>x</a><a id=b target=_blank href=https://evil.test/pop>x</a><a id=ok href=/next>x</a>
<form id=f method=post action=https://evil.test/form><input name=q value=secret></form>`,
		"a.test/go.js":   "Location: https://evil.test/s.js\n\n",
		"a.test/go":      "Location: https://evil.test/link\n\n",
		"a.test/w.js":    "\n\nfetch('https://evil.test/w').then(() => postMessage('GOT'), () => postMessage('no'))",
		"a.test/sw.js":   "\n\noninstall = e => e.waitUntil(fetch('https://evil.test/sw').then(() => 0, () => 0))",
		"a.test/refresh": "\n\n<meta http-equiv=refresh content='0; url=https://evil.test/meta'>",
		"a.test/next":    "\n\nnext",
	}}
	var mu sync.Mutex
	saw := map[string]RequestInfo{}
	p, _ := policyPage(t, s, Options{LoadImages: true, LoadFonts: true, Hooks: Hooks{Request: func(r RequestInfo) error {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Host != "a.test" {
			saw[r.Type+" "+r.URL.String()] = r
			return errors.New("not a.test")
		}
		return nil
	}}}, "https://a.test/")
	expect(t, p, "window.err", "1")
	for _, c := range [][2]string{
		{`fetch('https://evil.test/x')`, "TypeError: Failed to fetch"},
		{`fetch('/go')`, "TypeError: Failed to fetch"},
		{`new Promise(r => { const x = new XMLHttpRequest; x.open('GET', 'https://evil.test/xhr'); x.onerror = () => r('error'); x.onload = () => r('LOAD'); x.send() })`, "error"},
		{`new Promise(r => { const e = new EventSource('https://evil.test/es'); e.onerror = () => { e.close(); r('error') }; e.onopen = () => r('OPEN') })`, "error"},
		{`new Promise(r => { const w = new WebSocket('wss://evil.test/ws'); w.onerror = () => r('error'); w.onopen = () => r('OPEN') })`, "error"},
		{`new Promise(r => { const w = new Worker('/w.js'); w.onmessage = e => r(e.data); w.onerror = () => r('ERROR') })`, "no"},
		{`navigator.serviceWorker.register('/sw.js').then(() => 'registered')`, "registered"},
		{`!!open('https://evil.test/open')`, "false"},
		{`document.fonts.load('10px f').then(() => 'no', () => 'no')`, "no"},
		{`navigator.sendBeacon('https://evil.test/beacon', 'secret')`, "true"},
	} {
		if got := evalWait(t, p, c[0]); got != c[1] {
			t.Errorf("%s: %s, want %s", c[0], got, c[1])
		}
	}
	for _, src := range []string{"a.click()", "r.click()", "b.click()", "f.submit()", "location = 'https://evil.test/loc'", "location = '/refresh'"} {
		policyLoad(t, p, "https://a.test/")
		eval(t, p, "for (const i of ['a', 'b', 'f', 'r']) window[i] = document.getElementById(i); "+src)
		time.Sleep(80 * time.Millisecond)
		if u := p.URL(); u != "https://a.test/" && u != "https://a.test/refresh" {
			t.Errorf("%s went to %s", src, u)
		}
	}
	if err := p.Navigate(t.Context(), "https://evil.test/typed"); !errors.Is(err, ErrBlocked) || !strings.Contains(err.Error(), "not a.test") {
		t.Error("Navigate:", err)
	}
	if err := p.Navigate(t.Context(), "https://a.test/go"); !errors.Is(err, ErrBlocked) {
		t.Error("Navigate to a redirect:", err)
	}
	s.mu.Lock()
	for _, u := range s.asked {
		if !strings.HasPrefix(u, "https://a.test/") {
			t.Error("asked", u)
		}
	}
	s.mu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"Stylesheet https://evil.test/s.css", "Stylesheet https://evil.test/i.css", "Script https://evil.test/pre.js", "Script https://evil.test/s.js",
		"Script https://evil.test/m.js", "Image https://evil.test/i.png", "Font https://evil.test/f.woff2", "Document https://evil.test/f",
		"Fetch https://evil.test/x", "XHR https://evil.test/xhr", "EventSource https://evil.test/es", "WebSocket wss://evil.test/ws",
		"Fetch https://evil.test/w", "Fetch https://evil.test/sw", "Popup https://evil.test/open", "Popup https://evil.test/pop",
		"Document https://evil.test/link", "Document https://evil.test/form", "Document https://evil.test/loc", "Document https://evil.test/meta", "Document https://evil.test/typed"} {
		if _, ok := saw[want]; !ok {
			t.Errorf("not asked about %q", want)
		}
	}
	if r := saw["Document https://evil.test/link"]; !r.MainFrame || r.PageID != p.ID {
		t.Errorf("%+v", r)
	}
	if r := saw["Document https://evil.test/form"]; r.Method != "POST" || r.Initiator != "https://a.test/" {
		t.Errorf("%+v", r)
	}
	if r := saw["Document https://evil.test/f"]; r.MainFrame {
		t.Errorf("%+v", r)
	}
}

// TestConnectHook: the hook is asked for the address of every connection,
// whatever its name is.
func TestConnectHook(t *testing.T) {
	var reached atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		io.WriteString(w, "<title>reached</title>")
	}))
	defer srv.Close()
	var mu sync.Mutex
	asked := map[string]bool{}
	allow := false
	b := New(Options{Hooks: Hooks{Connect: func(a netip.AddrPort) error {
		mu.Lock()
		defer mu.Unlock()
		asked[a.String()] = true
		if !allow {
			return errors.New("not here")
		}
		return nil
	}}})
	defer b.Close()
	p := b.NewPage()
	defer p.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	for _, host := range []string{"127.0.0.1", "0x7f.1", "localhost"} {
		if err := p.Navigate(t.Context(), "http://"+host+":"+port+"/"); err == nil {
			t.Errorf("a page at %s", host)
		}
	}
	if err := p.Navigate(t.Context(), "data:text/html,x"); err != nil {
		t.Fatal(err)
	}
	if got := evalWait(t, p, "new Promise(r => { const w = new WebSocket('ws://"+srv.Listener.Addr().String()+"'); w.onerror = () => r('error'); w.onopen = () => r('OPEN') })"); got != "error" {
		t.Errorf("a WebSocket: %s", got)
	}
	if n := reached.Load(); n != 0 || !asked[srv.Listener.Addr().String()] {
		t.Errorf("%d requests, asked for %v", n, asked)
	}
	mu.Lock()
	allow = true
	mu.Unlock()
	if err := p.Navigate(t.Context(), srv.URL); err != nil || reached.Load() == 0 {
		t.Errorf("an address the hook allows: %v", err)
	}
}

func TestRequestFilter(t *testing.T) {
	s := &policySite{pages: map[string]string{"a.test/": "\n\n", "b.test/": "Access-Control-Allow-Origin: *\n\nb"}}
	p, _ := policyPage(t, s, Options{}, "https://a.test/")
	const get = "fetch('https://b.test/').then(r => r.text())"
	p.SetRequestFilter(func(r RequestInfo) error {
		if r.URL.Host == "b.test" {
			return errors.New("no")
		}
		return nil
	})
	if got := evalWait(t, p, get); got != "TypeError: Failed to fetch" {
		t.Error("with the filter:", got)
	}
	q := p.b.NewPage()
	policyLoad(t, q, "https://a.test/")
	if got := evalWait(t, q, get); got != "b" {
		t.Error("another page:", got)
	}
	p.SetRequestFilter(nil)
	if got := evalWait(t, p, get); got != "b" {
		t.Error("without the filter:", got)
	}
}

func TestClipboardHooks(t *testing.T) {
	var from []ActionSource
	deny := false
	hook := func(src ActionSource, i ClipboardItem) (ClipboardItem, error) {
		from = append(from, src)
		if deny {
			return nil, errors.New("not here")
		}
		delete(i, "text/html")
		i["text/plain"] = []byte(strings.ReplaceAll(string(i["text/plain"]), "secret", "***"))
		return i, nil
	}
	s := &policySite{pages: map[string]string{"a.test/": "\n\n<textarea id=t>a secret</textarea>"}}
	p, console := policyPage(t, s, Options{Hooks: Hooks{Copy: hook, Paste: hook}}, "https://a.test/")
	b := p.b
	var writes []ClipboardItem
	p.SetClipboardWriter(func(i ClipboardItem) error {
		writes = append(writes, i)
		return nil
	})
	do := func(fn func(c *Context)) {
		t.Helper()
		if err := p.Do(fn); err != nil {
			t.Fatal(err)
		}
	}
	const all = "document.getElementById('t').focus(); document.getElementById('t').select(); "
	eval(t, p, all)
	do(func(c *Context) {
		if got := string(c.Copy()["text/plain"]); got != "a ***" {
			t.Errorf("copied %q", got)
		}
		c.Paste(ClipboardItem{"text/plain": []byte("the secret"), "text/html": []byte("<b>x</b>")})
	})
	expect(t, p, "document.getElementById('t').value", "the ***")
	if from[0].URL != "https://a.test/" || from[0].Origin != "https://a.test" || from[0].PageID != p.ID {
		t.Errorf("source %+v", from[0])
	}
	do(func(c *Context) { c.UserGesture() })
	if got := evalWait(t, p, `navigator.clipboard.write([new ClipboardItem({
		"text/plain":"web secret", "text/html":"<b>secret</b>"
	})]).then(() => "ok")`); got != "ok" {
		t.Errorf("write: %s", got)
	}
	if len(writes) != 2 || string(writes[0]["text/plain"]) != "a ***" ||
		len(writes[1]) != 1 || string(writes[1]["text/plain"]) != "web ***" || b.Clipboard() != "web ***" {
		t.Errorf("filtered writes: window %q, browser %q", writes, b.Clipboard())
	}

	deny = true
	b.SetClipboard("kept")
	eval(t, p, all)
	do(func(c *Context) {
		if got := c.Copy(); len(got) != 0 {
			t.Errorf("copied %q", got)
		}
		if got := c.Cut(); len(got) != 0 {
			t.Errorf("cut %q", got)
		}
		c.Paste(ClipboardItem{"text/plain": []byte("x")})
		c.ClipboardKey(KeyInit{Key: "v", Modifiers: modCtrl})
	})
	expect(t, p, "document.getElementById('t').value", "the ***")
	expect(t, p, "document.execCommand('copy')", "false")
	for src, want := range map[string]string{
		"navigator.clipboard.writeText('leak')":                                                "NotAllowedError",
		"navigator.clipboard.write([new ClipboardItem({'text/plain': new Blob(['leak'])})])":   "NotAllowedError",
		"navigator.clipboard.readText().then(t => 'READ ' + t)":                                "NotAllowedError",
		"navigator.clipboard.read().then(i => i[0].getType('text/plain')).then(b => b.text())": "NotAllowedError",
	} {
		if got := evalWait(t, p, src); !strings.HasPrefix(got, want) {
			t.Errorf("%s: %s", src, got)
		}
	}
	if got := b.Clipboard(); got != "kept" {
		t.Errorf("the clipboard has %q", got)
	}
	if len(writes) != 2 {
		t.Errorf("denied copy reached window: %q", writes)
	}
	if !strings.Contains(console(), "The application does not allow this page to copy: not here") {
		t.Error(console())
	}
}

func TestPrintAndScreenshotHooks(t *testing.T) {
	s := &policySite{pages: map[string]string{"a.test/": "\n\n<p>x"}}
	var printed, asked []string
	deny := errors.New("no")
	p, _ := policyPage(t, s, Options{Hooks: Hooks{
		Print:      func(src ActionSource) error { asked = append(asked, "print "+src.URL); return deny },
		Screenshot: func(src ActionSource) error { asked = append(asked, "shot "+src.URL); return deny },
	}}, "https://a.test/")
	p.Subscribe(func(e Event) {
		if e, ok := e.(PrintEvent); ok {
			printed = append(printed, e.Context.href())
		}
	})
	shot := func(o ScreenshotOptions) error { _, err := p.Screenshot(t.Context(), o); return err }
	eval(t, p, "print()")
	if err := shot(ScreenshotOptions{}); !errors.Is(err, ErrBlocked) || !errors.Is(err, deny) {
		t.Error("screenshot:", err)
	}
	if err := shot(ScreenshotOptions{Print: true}); !errors.Is(err, ErrBlocked) {
		t.Error("image to print:", err)
	}
	if len(printed) != 0 || strings.Join(asked, ",") != "print https://a.test/,shot https://a.test/,print https://a.test/" {
		t.Error(printed, asked)
	}
	deny = nil
	eval(t, p, "print()")
	if err := errors.Join(shot(ScreenshotOptions{}), shot(ScreenshotOptions{Print: true})); err != nil {
		t.Error(err)
	}
	if !slices.Equal(printed, []string{"https://a.test/"}) {
		t.Error("printed", printed)
	}
}

func TestDownloadHook(t *testing.T) {
	s := &policySite{pages: map[string]string{
		"a.test/":       "\n\n<a id=a href=/f.zip>x</a><a id=b download=n.txt href='data:text/plain,hi'>x</a><a id=ok href=/ok.zip>x</a>",
		"a.test/f.zip":  "Content-Type: application/zip\n\nzip",
		"a.test/ok.zip": "Content-Type: application/zip\n\nfine",
	}}
	asked, saved := make(chan DownloadInfo, 10), make(chan string, 10)
	p, _ := policyPage(t, s, Options{
		Download: func(_ context.Context, d Download) error {
			b, err := io.ReadAll(d.Body)
			saved <- d.Name + " " + string(b)
			return err
		},
		Hooks: Hooks{Download: func(d DownloadInfo) error {
			asked <- d
			if d.Name != "ok.zip" {
				return errors.New("not this")
			}
			return nil
		}},
	}, "https://a.test/")
	for _, c := range [][3]string{{"a", "f.zip", "https://a.test/f.zip"}, {"b", "n.txt", "data:text/plain,hi"}, {"ok", "ok.zip", "https://a.test/ok.zip"}} {
		if err := p.Do(func(c1 *Context) { c1.Click(c1.byID(c[0])) }); err != nil {
			t.Fatal(err)
		}
		select {
		case d := <-asked:
			if d.Name != c[1] || d.URL != c[2] || d.Source.URL != "https://a.test/" || d.Source.PageID != p.ID {
				t.Errorf("asked %+v", d)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("not asked about", c[1])
		}
	}
	select {
	case got := <-saved:
		if got != "ok.zip fine" {
			t.Error("saved", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("an allowed download did not happen")
	}
	if len(saved) > 0 {
		t.Error("saved", <-saved)
	}
	// the user asks for a file: there is no source, and the page stays
	err := p.Navigate(t.Context(), "https://a.test/f.zip")
	if !errors.Is(err, ErrDownload) || !errors.Is(err, ErrBlocked) || p.URL() != "https://a.test/" {
		t.Error(err, p.URL())
	}
	if d := <-asked; d.Source.URL != "" || d.Source.PageID != p.ID {
		t.Errorf("source %+v", d.Source)
	}
}

func TestUploadHook(t *testing.T) {
	s := &policySite{pages: map[string]string{"a.test/": "\n\n<input id=i type=file multiple onchange='window.n = (window.n || 0) + 1'>"}}
	p, _ := policyPage(t, s, Options{Hooks: Hooks{Upload: func(src ActionSource, files []InputFile) ([]InputFile, error) {
		if src.URL != "https://a.test/" {
			t.Error(src)
		}
		if slices.ContainsFunc(files, func(f InputFile) bool { return strings.HasSuffix(f.Name, ".key") }) {
			return nil, errors.New("no keys")
		}
		return slices.DeleteFunc(slices.Clone(files), func(f InputFile) bool { return len(f.Data) > 3 }), nil
	}}}, "https://a.test/")
	set := func(files ...InputFile) (err error) {
		if e := p.Do(func(c *Context) { err = c.SetInputFiles(c.byID("i"), files, false) }); e != nil {
			t.Fatal(e)
		}
		return err
	}
	const got = "[window.n, ...[...document.getElementById('i').files].map(f => f.name)].join()"
	if err := set(InputFile{Name: "a.txt", Data: []byte("abc")}, InputFile{Name: "big", Data: []byte("abcd")}); err != nil {
		t.Error(err)
	}
	expect(t, p, got, "1,a.txt")
	if err := set(InputFile{Name: "id.key"}); !errors.Is(err, ErrBlocked) {
		t.Error(err)
	}
	expect(t, p, got, "1,a.txt")
}
