package browser

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// postMessageSite serves https://site.test: a page whose frame (/frame)
// runs the script given in its query.
type postMessageSite struct{}

func (postMessageSite) RoundTrip(r *http.Request) (*http.Response, error) {
	body := "<!doctype html><title>Top</title>"
	if r.URL.Path == "/frame" {
		body = "<!doctype html><script>" + r.URL.Query().Get("js") + "</script>"
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func waitEval(t *testing.T, p *Page, src, want string) {
	t.Helper()
	got := eval(t, p, src)
	for i := 0; i < 200 && got != want; i++ {
		time.Sleep(10 * time.Millisecond)
		got = eval(t, p, src)
	}
	if got != want {
		t.Errorf("%s\n got  %s\n want %s", src, got, want)
	}
}

// A target origin is parsed as a URL and compared by its origin: the
// default port, case and path do not matter (reCAPTCHA posts its setup
// message to "https://www.google.com:443"). A frame posts to its parent.
func TestPostMessageTargetOriginParsed(t *testing.T) {
	b := New(Options{Transport: postMessageSite{}})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://site.test/"); err != nil {
		t.Fatal(err)
	}
	frame := `
		const send = (msg, origin) => { try { parent.postMessage(msg, origin) } catch (e) { parent.postMessage(msg + ':' + e.name, '*') } };
		send('default port', 'https://site.test:443');
		send('case and path', 'HTTPS://SITE.Test/some/path?q#f');
		send('other port', 'https://site.test:8443');
		send('other scheme', 'http://site.test');
		send('opaque', 'data:,x');
		send('relative', 'site.test');
		send('done', '*');`
	eval(t, p, `window.got = []; addEventListener('message', e => got.push(e.data));
		const f = document.createElement('iframe');
		f.src = '/frame?js=' + encodeURIComponent(`+"`"+frame+"`"+`);
		document.body.appendChild(f); ''`)
	waitEval(t, p, `got.join(', ')`, "default port, case and path, opaque:SyntaxError, relative:SyntaxError, done")
}

// Window's postMessage takes a target origin or a WindowPostMessageOptions
// dictionary second, never a transfer list: an array there is read as the
// dictionary and transfers nothing, as in Chrome, while worker and port
// postMessage take it as the transfer list.
func TestWindowPostMessageArrayIsOptions(t *testing.T) {
	b := New(Options{Transport: postMessageSite{}})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://site.test/"); err != nil {
		t.Fatal(err)
	}
	eval(t, p, `window.got = [];
		const a = new MessageChannel(), b = new MessageChannel();
		addEventListener('message', e => got.push(e.data + ':' + e.ports.length));
		postMessage('array', [a.port2]);
		postMessage('options', { transfer: [b.port2] });
		a.port1.onmessage = e => got.push('kept ' + e.data);
		a.port2.postMessage('port');
		// a frame posting to its parent with an array keeps its port too
		const f = document.createElement('iframe');
		f.src = '/frame?js=' + encodeURIComponent("const c = new MessageChannel(); parent.postMessage('frame', [c.port2]); c.port1.onmessage = e => parent.postMessage('frame kept ' + e.data, '*'); c.port2.postMessage('port')");
		document.body.appendChild(f); ''`)
	waitEval(t, p, `got.slice().sort().join(', ')`, "array:0, frame kept port:0, frame:0, kept port, options:1")
}

// postMessage requires a message: without an argument it throws and posts
// nothing, on a window, a port and a channel. Scout posted undefined, on
// which listeners that read a member of the data threw. A message that is
// posted fires a trusted event.
func TestPostMessageRequiresMessage(t *testing.T) {
	b := New(Options{Transport: postMessageSite{}})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://site.test/"); err != nil {
		t.Fatal(err)
	}
	eval(t, p, `window.got = [];
		const get = (name) => (e) => got.push(name + ' ' + e.data + ' ' + e.isTrusted);
		const f = document.createElement('iframe');
		document.body.appendChild(f);
		const m = new MessageChannel(), a = new BroadcastChannel('c'), b = new BroadcastChannel('c');
		addEventListener('message', get('window'));
		f.contentWindow.addEventListener('message', get('frame'));
		m.port2.onmessage = get('port');
		b.onmessage = get('channel');
		window.threw = [window, f.contentWindow, m.port1, a].map((target) => {
			try { target.postMessage(); return 'posted'; } catch (e) { return e.name + ': ' + e.message; }
		});
		for (const target of [window, f.contentWindow, m.port1, a]) {
			target.postMessage(undefined);
			target.postMessage('end');
		} ''`)
	const missing = "TypeError: Failed to execute 'postMessage' on '%s': 1 argument required, but only 0 present."
	var want []string
	for _, iface := range []string{"Window", "Window", "MessagePort", "BroadcastChannel"} {
		want = append(want, fmt.Sprintf(missing, iface))
	}
	waitEval(t, p, `threw.join('\n')`, strings.Join(want, "\n"))
	waitEval(t, p, `got.slice().sort().join(', ')`,
		"channel end true, channel undefined true, frame end true, frame undefined true, port end true, port undefined true, window end true, window undefined true")
}

// The browser fires these events, not the page, so they are trusted.
func TestBrowserFiredEventsTrusted(t *testing.T) {
	_, p := newTestPage(t)
	setContent(t, p, `<!DOCTYPE html><form id=f><input name=a value=1></form>`)
	eval(t, p, `window.got = [];
		const get = (e) => got.push(e.type + ' ' + e.isTrusted);
		f.addEventListener('formdata', get);
		new FormData(f);
		const r = new FileReader();
		for (const type of ['loadstart', 'load', 'loadend']) r.addEventListener(type, get);
		r.readAsText(new Blob(['x'])); ''`)
	waitEval(t, p, `got.join(', ')`, "formdata true, loadstart true, load true, loadend true")
}
