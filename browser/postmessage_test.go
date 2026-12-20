package browser

import (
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
