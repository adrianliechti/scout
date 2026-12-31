package webdriver

import (
	"bytes"
	"encoding/base64"
	"encoding/json/v2"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/wire"
)

const indexHTML = `<!doctype html>
<html><head><title>Test Page</title>
<style>#hidden{display:none} button{width:100px;height:30px}</style></head>
<body>
<h1 id="h">Hello <b>World</b></h1>
<p class="para">First   paragraph</p>
<p class="para">Second paragraph</p>
<a id="link" href="/second">Go to second</a>
<input id="name" type="text">
<input id="cb" type="checkbox">
<select id="sel"><option value="a">A</option><option value="b">B</option></select>
<button id="btn" onclick="document.getElementById('out').textContent='clicked '+(++window.n)">Click me</button>
<div id="out"></div>
<div id="hidden">secret</div>
<button id="al" onclick="alert('hi there')">alert</button>
<button id="pr" onclick="document.getElementById('out').textContent=String(prompt('name?','def'))">prompt</button>
<iframe id="fr" name="fr" src="/frame"></iframe>
<div id="host"></div>
<script>window.n=0;
document.getElementById('host').attachShadow({mode:'open'}).innerHTML='<span id="inner">shadow text</span>';
</script>
</body></html>`

func site(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	page := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, body)
		}
	}
	mux.HandleFunc("/{$}", page(indexHTML))
	mux.HandleFunc("/second", page(`<!doctype html><title>Second</title><p id="p">second page</p><script>document.cookie="sc=1; path=/"</script>`))
	mux.HandleFunc("/frame", page(`<!doctype html><p id="fp">in frame</p><button id="fb" onclick="this.textContent='done'">frame btn</button>`))
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		page(`<!doctype html><title>Slow</title>`)(w, r)
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// wd is a minimal WebDriver client.
type wd struct {
	t    *testing.T
	base string
	sid  string
}

func newDriver(t *testing.T) *wd {
	srv := NewServer(Options{Browser: browser.Options{ViewportWidth: 1280, ViewportHeight: 800}})
	hs := httptest.NewServer(srv)
	t.Cleanup(func() { hs.Close(); srv.Close() })
	return &wd{t: t, base: hs.URL}
}

func (d *wd) raw(method, path string, body any) (int, map[string]any) {
	d.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body, wire.Encode)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, d.base+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		d.t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	if err := json.UnmarshalRead(resp.Body, &m, wire.Decode); err != nil {
		d.t.Fatalf("%s %s: bad response: %v", method, path, err)
	}
	return resp.StatusCode, m
}

// s builds a session path.
func (d *wd) s(path string) string { return "/session/" + d.sid + path }

func (d *wd) ok(method, path string, body any) any {
	d.t.Helper()
	code, m := d.raw(method, path, body)
	if code != 200 {
		d.t.Fatalf("%s %s: %d %v", method, path, code, m["value"])
	}
	return m["value"]
}

// fail expects the WebDriver error code.
func (d *wd) fail(method, path string, body any, want string) map[string]any {
	d.t.Helper()
	code, m := d.raw(method, path, body)
	v, _ := m["value"].(map[string]any)
	if code == 200 || v == nil || v["error"] != want {
		d.t.Fatalf("%s %s: got %d %v, want error %q", method, path, code, m["value"], want)
	}
	if errStatus[want] != code {
		d.t.Errorf("%s %s: status %d for %q, want %d", method, path, code, want, errStatus[want])
	}
	return v
}

func (d *wd) start(caps map[string]any) map[string]any {
	d.t.Helper()
	v := d.ok("POST", "/session", map[string]any{"capabilities": map[string]any{"alwaysMatch": caps}}).(map[string]any)
	d.sid = v["sessionId"].(string)
	d.t.Cleanup(func() {
		if d.sid != "" {
			d.raw("DELETE", "/session/"+d.sid, nil)
		}
	})
	return v["capabilities"].(map[string]any)
}

func (d *wd) find(using, value string) string {
	d.t.Helper()
	v := d.ok("POST", d.s("/element"), map[string]any{"using": using, "value": value}).(map[string]any)
	return v[elementKey].(string)
}

func (d *wd) exec(script string, args ...any) any {
	d.t.Helper()
	if args == nil {
		args = []any{}
	}
	return d.ok("POST", d.s("/execute/sync"), map[string]any{"script": script, "args": args})
}

func elem(id string) map[string]any { return map[string]any{elementKey: id} }

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", what, got, want)
	}
}

func TestSessionLifecycle(t *testing.T) {
	d := newDriver(t)
	st := d.ok("GET", "/status", nil).(map[string]any)
	eq(t, "ready", st["ready"], true)

	d.fail("POST", "/session", map[string]any{"capabilities": map[string]any{"alwaysMatch": map[string]any{"browserName": "firefox"}}}, errSessionNotCreated)
	d.fail("POST", "/session", map[string]any{"capabilities": map[string]any{"alwaysMatch": map[string]any{"timeouts": "x"}}}, errInvalidArgument)

	caps := d.start(map[string]any{"browserName": "chrome", "pageLoadStrategy": "eager", "timeouts": map[string]any{"implicit": 250}})
	eq(t, "browserName", caps["browserName"], "chrome")
	eq(t, "pageLoadStrategy", caps["pageLoadStrategy"], "eager")
	eq(t, "implicit", caps["timeouts"].(map[string]any)["implicit"], float64(250))

	eq(t, "timeouts", d.ok("GET", d.s("/timeouts"), nil), map[string]any{"implicit": float64(250), "pageLoad": float64(300000), "script": float64(30000)})
	d.ok("POST", d.s("/timeouts"), map[string]any{"script": nil})
	eq(t, "script timeout", d.ok("GET", d.s("/timeouts"), nil).(map[string]any)["script"], nil)
	d.fail("POST", d.s("/timeouts"), map[string]any{"implicit": -1}, errInvalidArgument)

	d.fail("GET", "/session/nope/title", nil, errInvalidSessionID)
	d.fail("GET", d.s("/no/such/thing"), nil, errUnknownCommand)
	d.fail("PUT", d.s("/url"), nil, errUnknownMethod)

	sid := d.sid
	d.ok("DELETE", d.s(""), nil)
	d.sid = ""
	d.fail("GET", "/session/"+sid+"/title", nil, errInvalidSessionID)
}

func TestNavigateAndFind(t *testing.T) {
	ws := site(t)
	d := newDriver(t)
	d.start(nil)
	d.ok("POST", d.s("/url"), map[string]any{"url": ws.URL + "/"})
	eq(t, "title", d.ok("GET", d.s("/title"), nil), "Test Page")
	eq(t, "url", d.ok("GET", d.s("/url"), nil), ws.URL+"/")

	h := d.find("css selector", "#h")
	eq(t, "text", d.ok("GET", d.s("/element/"+h+"/text"), nil), "Hello World")
	eq(t, "tag", d.ok("GET", d.s("/element/"+h+"/name"), nil), "h1")
	eq(t, "attr", d.ok("GET", d.s("/element/"+h+"/attribute/id"), nil), "h")
	eq(t, "missing attr", d.ok("GET", d.s("/element/"+h+"/attribute/nope"), nil), nil)
	eq(t, "property", d.ok("GET", d.s("/element/"+h+"/property/localName"), nil), "h1")

	b := d.ok("POST", d.s("/element/"+h+"/element"), map[string]any{"using": "xpath", "value": "./b"}).(map[string]any)
	eq(t, "child text", d.ok("GET", d.s("/element/"+b[elementKey].(string)+"/text"), nil), "World")

	paras := d.ok("POST", d.s("/elements"), map[string]any{"using": "css selector", "value": ".para"}).([]any)
	eq(t, "paras", len(paras), 2)
	p0 := paras[0].(map[string]any)[elementKey].(string)
	eq(t, "normalized text", d.ok("GET", d.s("/element/"+p0+"/text"), nil), "First paragraph")

	link := d.find("link text", "Go to second")
	eq(t, "link", d.ok("GET", d.s("/element/"+link+"/attribute/id"), nil), "link")
	eq(t, "partial", d.find("partial link text", "second"), link)
	eq(t, "tag name", d.find("tag name", "h1"), h)

	hidden := d.find("css selector", "#hidden")
	eq(t, "displayed", d.ok("GET", d.s("/element/"+hidden+"/displayed"), nil), false)
	eq(t, "hidden text", d.ok("GET", d.s("/element/"+hidden+"/text"), nil), "")
	eq(t, "css", d.ok("GET", d.s("/element/"+hidden+"/css/display"), nil), "none")

	d.fail("POST", d.s("/element"), map[string]any{"using": "css selector", "value": "#nope"}, errNoSuchElement)
	d.fail("POST", d.s("/element"), map[string]any{"using": "css selector", "value": "[[["}, errInvalidSelector)
	d.fail("POST", d.s("/element"), map[string]any{"using": "id", "value": "h"}, errInvalidArgument)

	host := d.find("css selector", "#host")
	sr := d.ok("GET", d.s("/element/"+host+"/shadow"), nil).(map[string]any)[shadowKey].(string)
	inner := d.ok("POST", d.s("/shadow/"+sr+"/element"), map[string]any{"using": "css selector", "value": "#inner"}).(map[string]any)
	eq(t, "shadow text", d.ok("GET", d.s("/element/"+inner[elementKey].(string)+"/text"), nil), "shadow text")
	d.fail("GET", d.s("/element/"+h+"/shadow"), nil, errNoSuchShadowRoot)

	// links navigate, history works
	d.ok("POST", d.s("/element/"+link+"/click"), map[string]any{})
	eq(t, "title after click", d.ok("GET", d.s("/title"), nil), "Second")
	d.fail("GET", d.s("/element/"+h+"/text"), nil, errStaleElement)
	d.ok("POST", d.s("/back"), map[string]any{})
	eq(t, "title after back", d.ok("GET", d.s("/title"), nil), "Test Page")
	d.ok("POST", d.s("/forward"), map[string]any{})
	eq(t, "title after forward", d.ok("GET", d.s("/title"), nil), "Second")
	d.ok("POST", d.s("/refresh"), map[string]any{})
	eq(t, "title after refresh", d.ok("GET", d.s("/title"), nil), "Second")

	// implicit wait
	d.ok("POST", d.s("/timeouts"), map[string]any{"implicit": 2000})
	d.exec(`setTimeout(() => { const p = document.createElement('p'); p.id = 'late'; document.body.append(p); }, 200)`)
	d.find("css selector", "#late")

	// page load timeout
	d.ok("POST", d.s("/timeouts"), map[string]any{"pageLoad": 50})
	d.fail("POST", d.s("/url"), map[string]any{"url": ws.URL + "/slow"}, errTimeout)
	d.fail("POST", d.s("/url"), map[string]any{"url": "not a url"}, errInvalidArgument)
}

func TestInteraction(t *testing.T) {
	ws := site(t)
	d := newDriver(t)
	d.start(nil)
	d.ok("POST", d.s("/url"), map[string]any{"url": ws.URL + "/"})

	btn := d.find("css selector", "#btn")
	out := d.find("css selector", "#out")
	d.ok("POST", d.s("/element/"+btn+"/click"), map[string]any{})
	d.ok("POST", d.s("/element/"+btn+"/click"), map[string]any{})
	eq(t, "out", d.ok("GET", d.s("/element/"+out+"/text"), nil), "clicked 2")
	d.fail("POST", d.s("/element/"+d.find("css selector", "#hidden")+"/click"), map[string]any{}, errElementNotInteractable)

	name := d.find("css selector", "#name")
	d.ok("POST", d.s("/element/"+name+"/value"), map[string]any{"text": "hello"})
	d.ok("POST", d.s("/element/"+name+"/value"), map[string]any{"text": "P"}) // Backspace
	eq(t, "value", d.ok("GET", d.s("/element/"+name+"/property/value"), nil), "hellP")
	eq(t, "active", d.ok("GET", d.s("/element/active"), nil).(map[string]any)[elementKey], name)
	d.ok("POST", d.s("/element/"+name+"/clear"), map[string]any{})
	eq(t, "cleared", d.ok("GET", d.s("/element/"+name+"/property/value"), nil), "")
	d.fail("POST", d.s("/element/"+btn+"/clear"), map[string]any{}, errInvalidElementState)

	cb := d.find("css selector", "#cb")
	d.ok("POST", d.s("/element/"+cb+"/click"), map[string]any{})
	eq(t, "checked", d.ok("GET", d.s("/element/"+cb+"/selected"), nil), true)

	opt := d.find("css selector", "#sel option[value=b]")
	d.ok("POST", d.s("/element/"+opt+"/click"), map[string]any{})
	eq(t, "select", d.exec(`return document.getElementById('sel').value`), "b")

	// actions: double click and shifted keys
	d.exec(`window.evs = []; for (const t of ['mousedown','mouseup','click','dblclick']) document.getElementById('btn').addEventListener(t, e => evs.push(t + e.detail))`)
	pointer := func(typ string) map[string]any { return map[string]any{"type": typ, "button": 0} }
	d.ok("POST", d.s("/actions"), map[string]any{"actions": []any{map[string]any{
		"type": "pointer", "id": "mouse", "parameters": map[string]any{"pointerType": "mouse"},
		"actions": []any{
			map[string]any{"type": "pointerMove", "origin": elem(btn), "x": 0, "y": 0},
			pointer("pointerDown"), pointer("pointerUp"), pointer("pointerDown"), pointer("pointerUp"),
		},
	}}})
	eq(t, "events", d.exec(`return evs`), []any{"mousedown1", "mouseup1", "click1", "mousedown2", "mouseup2", "click2", "dblclick2"})

	// a wheel action is a trusted wheel event, which scrolls
	d.exec(`window.wh = []; document.body.style.height = '5000px'; addEventListener('wheel', e => wh.push([e.isTrusted, e.deltaY, e.wheelDeltaY].join()))`)
	d.ok("POST", d.s("/actions"), map[string]any{"actions": []any{map[string]any{
		"type": "wheel", "id": "wheel",
		"actions": []any{map[string]any{"type": "scroll", "x": 10, "y": 10, "deltaX": 0, "deltaY": 40}},
	}}})
	eq(t, "wheel", d.exec(`return [wh.join(' '), scrollY]`), []any{"true,40,-120", float64(40)})

	d.ok("POST", d.s("/element/"+name+"/click"), map[string]any{})
	key := func(typ, v string) map[string]any { return map[string]any{"type": typ, "value": v} }
	d.ok("POST", d.s("/actions"), map[string]any{"actions": []any{map[string]any{
		"type": "key", "id": "kb",
		"actions": []any{key("keyDown", ""), key("keyDown", "a"), key("keyUp", "a"), key("keyUp", ""), key("keyDown", "b"), key("keyUp", "b")},
	}}})
	eq(t, "typed", d.ok("GET", d.s("/element/"+name+"/property/value"), nil), "Ab")
	d.ok("DELETE", d.s("/actions"), nil)
	d.fail("POST", d.s("/actions"), map[string]any{"actions": []any{map[string]any{"type": "key", "id": "kb", "actions": []any{key("keyDown", "ab")}}}}, errInvalidArgument)
}

func TestExecuteScript(t *testing.T) {
	ws := site(t)
	d := newDriver(t)
	d.start(nil)
	d.ok("POST", d.s("/url"), map[string]any{"url": ws.URL + "/"})

	eq(t, "webdriver-active flag", d.exec(`return navigator.webdriver`), true)
	eq(t, "sum", d.exec(`return arguments[0] + arguments[1]`, 2, 3), float64(5))
	eq(t, "object", d.exec(`return {a: [1, 'x', null, true], b: {c: 1.5}, u: undefined}`), map[string]any{"a": []any{float64(1), "x", nil, true}, "b": map[string]any{"c": 1.5}, "u": nil})
	eq(t, "promise", d.exec(`return new Promise(r => setTimeout(() => r('later'), 20))`), "later")
	h := d.find("css selector", "#h")
	eq(t, "element out", d.exec(`return document.getElementById('h')`), elem(h))
	eq(t, "element in", d.exec(`return arguments[0].id`, elem(h)), "h")
	eq(t, "collection", len(d.exec(`return document.querySelectorAll('.para')`).([]any)), 2)
	win := d.exec(`return window`).(map[string]any)
	eq(t, "window handle", win[windowKey], d.ok("GET", d.s("/window"), nil))

	v := d.fail("POST", d.s("/execute/sync"), map[string]any{"script": `throw new Error('boom')`, "args": []any{}}, errJavaScript)
	if !strings.Contains(v["message"].(string), "boom") {
		t.Errorf("message = %q", v["message"])
	}
	d.fail("POST", d.s("/execute/sync"), map[string]any{"script": `const o = {}; o.o = o; return o`, "args": []any{}}, errJavaScript)
	d.fail("POST", d.s("/execute/sync"), map[string]any{"script": `return 1`, "args": []any{elem("nope")}}, errNoSuchElement)

	got := d.ok("POST", d.s("/execute/async"), map[string]any{"script": `const cb = arguments[arguments.length - 1]; setTimeout(() => cb(arguments[0] * 2), 20)`, "args": []any{21}})
	eq(t, "async", got, float64(42))
	d.ok("POST", d.s("/timeouts"), map[string]any{"script": 100})
	d.fail("POST", d.s("/execute/async"), map[string]any{"script": `/* never calls back */`, "args": []any{}}, errScriptTimeout)
}

func TestPrompts(t *testing.T) {
	ws := site(t)
	d := newDriver(t)
	d.start(map[string]any{"unhandledPromptBehavior": "ignore"})
	d.ok("POST", d.s("/url"), map[string]any{"url": ws.URL + "/"})

	d.fail("GET", d.s("/alert/text"), nil, errNoSuchAlert)
	d.ok("POST", d.s("/element/"+d.find("css selector", "#al")+"/click"), map[string]any{})
	eq(t, "alert text", d.ok("GET", d.s("/alert/text"), nil), "hi there")
	d.fail("GET", d.s("/title"), nil, errUnexpectedAlertOpen)
	d.fail("POST", d.s("/alert/text"), map[string]any{"text": "x"}, errElementNotInteractable)
	d.ok("POST", d.s("/alert/accept"), map[string]any{})
	eq(t, "title", d.ok("GET", d.s("/title"), nil), "Test Page")

	d.ok("POST", d.s("/element/"+d.find("css selector", "#pr")+"/click"), map[string]any{})
	d.ok("POST", d.s("/alert/text"), map[string]any{"text": "Bob"})
	d.ok("POST", d.s("/alert/accept"), map[string]any{})
	eq(t, "prompt result", d.exec(`return document.getElementById('out').textContent`), "Bob")

	// a script that opens a dialog returns null, the dialog stays open
	eq(t, "exec alert", d.exec(`alert('from script'); return 1`), nil)
	eq(t, "alert text", d.ok("GET", d.s("/alert/text"), nil), "from script")
	d.ok("POST", d.s("/alert/dismiss"), map[string]any{})
}

func TestDefaultPromptHandler(t *testing.T) {
	ws := site(t)
	d := newDriver(t)
	d.start(nil)
	d.ok("POST", d.s("/url"), map[string]any{"url": ws.URL + "/"})
	d.exec(`setTimeout(() => window.r = confirm('ok?'), 0)`)
	time.Sleep(50 * time.Millisecond)
	v := d.fail("GET", d.s("/title"), nil, errUnexpectedAlertOpen)
	eq(t, "data", v["data"], map[string]any{"text": "ok?"})
	// dismissed by the default handler
	eq(t, "confirm result", d.exec(`return window.r`), false)
}

func TestFramesAndWindows(t *testing.T) {
	ws := site(t)
	d := newDriver(t)
	d.start(nil)
	d.ok("POST", d.s("/url"), map[string]any{"url": ws.URL + "/"})
	main := d.ok("GET", d.s("/window"), nil).(string)

	d.ok("POST", d.s("/frame"), map[string]any{"id": 0})
	fb := d.find("css selector", "#fb")
	d.ok("POST", d.s("/element/"+fb+"/click"), map[string]any{})
	eq(t, "frame button", d.ok("GET", d.s("/element/"+fb+"/text"), nil), "done")
	d.fail("POST", d.s("/element"), map[string]any{"using": "css selector", "value": "#h"}, errNoSuchElement)
	d.ok("POST", d.s("/frame/parent"), map[string]any{})
	d.find("css selector", "#h")
	d.ok("POST", d.s("/frame"), map[string]any{"id": elem(d.find("css selector", "#fr"))})
	d.find("css selector", "#fp")
	d.ok("POST", d.s("/frame"), map[string]any{"id": nil})
	d.fail("POST", d.s("/frame"), map[string]any{"id": 5}, errNoSuchFrame)

	// popups are windows
	d.exec(`window.open('/second', 'pop')`)
	handles := d.ok("GET", d.s("/window/handles"), nil).([]any)
	eq(t, "handles", len(handles), 2)
	d.ok("POST", d.s("/window"), map[string]any{"handle": handles[1]})
	deadline := time.Now().Add(5 * time.Second)
	for d.ok("GET", d.s("/title"), nil) != "Second" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	eq(t, "popup title", d.ok("GET", d.s("/title"), nil), "Second")
	d.ok("DELETE", d.s("/window"), nil)
	d.fail("GET", d.s("/title"), nil, errNoSuchWindow)
	d.ok("POST", d.s("/window"), map[string]any{"handle": main})

	// new top-level windows
	nw := d.ok("POST", d.s("/window/new"), map[string]any{"type": "tab"}).(map[string]any)
	d.ok("POST", d.s("/window"), map[string]any{"handle": nw["handle"]})
	eq(t, "new window url", d.ok("GET", d.s("/url"), nil), "about:blank")
	left := d.ok("DELETE", d.s("/window"), nil).([]any)
	eq(t, "left", left, []any{main})
	d.fail("POST", d.s("/window"), map[string]any{"handle": "nope"}, errNoSuchWindow)

	d.ok("POST", d.s("/window"), map[string]any{"handle": main})
	r := d.ok("POST", d.s("/window/rect"), map[string]any{"width": 800, "height": 600}).(map[string]any)
	eq(t, "rect", []any{r["width"], r["height"]}, []any{float64(800), float64(600)})
	eq(t, "innerWidth", d.exec(`return innerWidth`), float64(800))
}

func TestCookies(t *testing.T) {
	ws := site(t)
	d := newDriver(t)
	d.start(nil)
	d.fail("POST", d.s("/cookie"), map[string]any{"cookie": map[string]any{"name": "a", "value": "b"}}, errInvalidCookieDomain)
	d.ok("POST", d.s("/url"), map[string]any{"url": ws.URL + "/second"})
	cs := d.ok("GET", d.s("/cookie"), nil).([]any)
	eq(t, "cookies", len(cs), 1)
	eq(t, "name", cs[0].(map[string]any)["name"], "sc")
	d.ok("POST", d.s("/cookie"), map[string]any{"cookie": map[string]any{"name": "x", "value": "y", "httpOnly": true}})
	c := d.ok("GET", d.s("/cookie/x"), nil).(map[string]any)
	eq(t, "cookie", []any{c["value"], c["httpOnly"], c["path"]}, []any{"y", true, "/"})
	eq(t, "document.cookie", d.exec(`return document.cookie`), "sc=1")
	d.fail("POST", d.s("/cookie"), map[string]any{"cookie": map[string]any{"name": "x", "value": "y", "domain": "example.com"}}, errInvalidCookieDomain)
	d.ok("DELETE", d.s("/cookie/x"), nil)
	d.fail("GET", d.s("/cookie/x"), nil, errNoSuchCookie)
	d.ok("DELETE", d.s("/cookie"), nil)
	eq(t, "none", d.ok("GET", d.s("/cookie"), nil), []any{})
}

func TestScreenshot(t *testing.T) {
	ws := site(t)
	d := newDriver(t)
	d.start(nil)
	d.ok("POST", d.s("/url"), map[string]any{"url": ws.URL + "/"})
	decode := func(v any) (w, h int) {
		b, err := base64.StdEncoding.DecodeString(v.(string))
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		return img.Bounds().Dx(), img.Bounds().Dy()
	}
	w, h := decode(d.ok("GET", d.s("/screenshot"), nil))
	eq(t, "screenshot size", []int{w, h}, []int{1280, 800})
	btn := d.find("css selector", "#btn")
	w, h = decode(d.ok("GET", d.s("/element/"+btn+"/screenshot"), nil))
	eq(t, "element size", []int{w, h}, []int{100, 30})
}

func TestHostAndOriginChecks(t *testing.T) {
	d := newDriver(t)
	req, _ := http.NewRequest("GET", d.base+"/status", nil)
	req.Host = "evil.example"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == 200 {
		t.Error("foreign Host accepted")
	}
	req, _ = http.NewRequest("POST", d.base+"/session", strings.NewReader(`{"capabilities":{}}`))
	req.Header.Set("Origin", "https://evil.example")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == 200 {
		t.Error("cross-origin request accepted")
	}
}

// TestHelpersInvisible checks that WebDriver commands run none of the
// page's script: a page that replaces DOM methods and getters sees no call
// from finding, reading, clicking, typing or taking screenshots.
func TestHelpersInvisible(t *testing.T) {
	ws := site(t)
	d := newDriver(t)
	d.start(nil)
	d.ok("POST", d.s("/url"), map[string]any{"url": ws.URL + "/"})
	d.exec(`window.seen = [];
		const hook = (o, k) => {
			const d = Object.getOwnPropertyDescriptor(o, k);
			if (!d) throw new Error('no ' + k);
			if (d.get) Object.defineProperty(o, k, {...d, get() { seen.push(k); return d.get.call(this); }});
			else Object.defineProperty(o, k, {...d, value: function (...a) { seen.push(k); return d.value.apply(this, a); }});
		};
		hook(Element.prototype, 'getBoundingClientRect');
		hook(Element.prototype, 'getClientRects');
		hook(Element.prototype, 'matches');
		hook(Element.prototype, 'closest');
		hook(Element.prototype, 'scrollIntoView');
		hook(Document.prototype, 'evaluate');
		hook(Document.prototype, 'activeElement');
		hook(Document.prototype, 'querySelectorAll');
		hook(HTMLElement.prototype, 'focus');
		hook(HTMLElement.prototype, 'isContentEditable');
		hook(HTMLElement.prototype, 'innerText');
		hook(HTMLElement.prototype, 'offsetWidth');
		hook(HTMLInputElement.prototype, 'disabled');
		hook(HTMLInputElement.prototype, 'select');
		hook(HTMLOptionElement.prototype, 'selected');
		hook(CSSStyleDeclaration.prototype, 'getPropertyValue');
		hook(window, 'getComputedStyle');
		hook(window, 'scrollX');
		hook(window, 'scrollY');
		hook(window, 'innerWidth');
		hook(window, 'innerHeight');
		hook(Node.prototype, 'textContent');`)

	btn := d.find("xpath", "//button[@id='btn']")
	d.find("css selector", "#btn")
	d.ok("POST", d.s("/elements"), map[string]any{"using": "link text", "value": "Go to second"})
	d.ok("POST", d.s("/elements"), map[string]any{"using": "partial link text", "value": "second"})
	d.ok("GET", d.s("/element/"+btn+"/rect"), nil)
	d.ok("GET", d.s("/element/"+btn+"/css/width"), nil)
	d.ok("GET", d.s("/element/"+btn+"/text"), nil)
	d.ok("GET", d.s("/element/"+btn+"/displayed"), nil)
	d.ok("GET", d.s("/element/"+btn+"/enabled"), nil)
	d.ok("GET", d.s("/element/"+btn+"/computedrole"), nil)
	d.ok("GET", d.s("/element/"+btn+"/computedlabel"), nil)
	d.ok("POST", d.s("/element/"+btn+"/click"), map[string]any{})
	name := d.find("css selector", "#name")
	d.ok("POST", d.s("/element/"+name+"/value"), map[string]any{"text": "hi"})
	d.ok("GET", d.s("/element/active"), nil)
	d.ok("POST", d.s("/element/"+name+"/clear"), map[string]any{})
	d.ok("GET", d.s("/element/"+d.find("css selector", "#cb")+"/selected"), nil)
	d.ok("POST", d.s("/element/"+d.find("css selector", "#sel option[value=b]")+"/click"), map[string]any{})
	d.ok("POST", d.s("/actions"), map[string]any{"actions": []any{map[string]any{
		"type": "pointer", "id": "mouse", "parameters": map[string]any{"pointerType": "mouse"},
		"actions": []any{map[string]any{"type": "pointerMove", "origin": elem(btn), "x": 0, "y": 0}},
	}}})
	d.ok("GET", d.s("/element/"+btn+"/screenshot"), nil)
	d.ok("GET", d.s("/screenshot"), nil)
	d.ok("GET", d.s("/source"), nil)
	d.ok("GET", d.s("/window/rect"), nil)
	eq(t, "page code run by commands", d.exec(`return seen`), []any{})
}

// TestColorSchemeCapability: scout:options colorScheme and Chrome's
// --force-dark-mode make pages prefer the dark color scheme.
func TestColorSchemeCapability(t *testing.T) {
	for _, tc := range []struct {
		caps map[string]any
		want bool
	}{
		{map[string]any{}, false},
		{map[string]any{"scout:options": map[string]any{"colorScheme": "dark"}}, true},
		{map[string]any{"goog:chromeOptions": map[string]any{"args": []any{"--force-dark-mode"}}}, true},
	} {
		d := newDriver(t)
		d.start(tc.caps)
		eq(t, "prefers dark", d.exec(`return matchMedia('(prefers-color-scheme: dark)').matches`), tc.want)
	}
}
