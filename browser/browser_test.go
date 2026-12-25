package browser

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestPage(t *testing.T) (*Browser, *Page) {
	t.Helper()
	b := New(Options{})
	t.Cleanup(b.Close)
	return b, b.NewPage()
}

func eval(t *testing.T, p *Page, src string) string {
	t.Helper()
	var out string
	err := p.Do(func(c *Context) {
		v, err := c.Evaluate(src)
		if err != nil {
			out = "ERR: " + err.Error()
			return
		}
		out = v.String()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestBasicDOM(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	html := `<!DOCTYPE html><html><head><title>Hi</title></head><body>
<div id="a" class="x y">hello <b>world</b></div>
<ul><li>1</li><li>2</li><li>3</li></ul>
<script>(async () => { let s = 0; for await (const x of (async function*(){ yield 1; yield 2 })()) s += x; window.agen = s })()</script>
<button id=btn onclick="window.clicked = (window.clicked||0) + 1">b</button>
<script>
const mo = new MutationObserver(recs => { window.mo = recs[0].type + ':' + recs[0].addedNodes.length });
mo.observe(document.body, {childList: true});
document.body.appendChild(document.createElement('span'));
document.getElementById('btn').click();
</script>
<script>document.getElementById('a').dataset.ok = 'yes'; window.sum = [...document.querySelectorAll('li')].map(l => +l.textContent).reduce((a,b)=>a+b)</script>
</body></html>`
	if err := p.SetContent(ctx, html); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		`document.title`: "Hi",
		`sum`:            "6",
		`document.querySelector('#a').dataset.ok`:              "yes",
		`document.querySelector('#a').classList.contains('y')`: "true",
		`document.querySelector('b').textContent`:              "world",
		`new URL('../x?a=1#h', 'https://e.com/a/b/c').href`:    "https://e.com/a/x?a=1#h",
		`typeof fetch`:        "function",
		`document.readyState`: "complete",
		`(() => { const d = document.createElement('p'); d.innerHTML = '<i>x</i>'; document.body.append(d); return document.body.lastElementChild.outerHTML })()`: "<p><i>x</i></p>",
		`JSON.stringify(structuredClone({a:[1,{b:2}]}))`: `{"a":[1,{"b":2}]}`,
		`window.agen`:    "3",
		`window.mo`:      "childList:1",
		`window.clicked`: "1",
	}
	for src, want := range cases {
		if got := eval(t, p, src); got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}
}

func TestNavigateHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "1", HttpOnly: true})
			http.SetCookie(w, &http.Cookie{Name: "vis", Value: "2"})
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<html><body><div id=out></div><script src="/app.js"></script></body></html>`))
		case "/app.js":
			w.Header().Set("Content-Type", "application/javascript")
			w.Write([]byte(`fetch('/data').then(r => r.json()).then(d => { document.getElementById('out').textContent = d.msg })`))
		case "/data":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"msg":"loaded"}`))
		}
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	if err := p.WaitIdle(ctx, 100*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `document.getElementById('out').textContent`); got != "loaded" {
		t.Errorf("out = %q", got)
	}
	if got := eval(t, p, `document.cookie`); got != "vis=2" {
		t.Errorf("cookie = %q", got)
	}
	h := p.HTML()
	if !strings.Contains(h, "loaded") {
		t.Errorf("html = %s", h)
	}
}

func TestFormsAndInput(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := p.SetContent(ctx, `<form id=f action="/submit"><input name=q id=q required><select name=s><option>a<option selected>b</select>
<input type=checkbox name=c id=c><textarea name=t>x</textarea></form>
<script>window.log = []; document.getElementById('q').addEventListener('input', e => log.push(e.target.value))</script>`)
	if err != nil {
		t.Fatal(err)
	}
	_ = p.Do(func(c *Context) {
		q, _ := c.QuerySelector(c.Document(), "#q")
		c.Focus(q)
		c.InsertText("hi")
		cb, _ := c.QuerySelector(c.Document(), "#c")
		c.Click(cb)
	})
	cases := map[string]string{
		`document.getElementById('q').value`:                        "hi",
		`log.join(",")`:                                             "hi",
		`document.getElementById('c').checked`:                      "true",
		`[...new FormData(document.getElementById('f'))].join('|')`: "q,hi|s,b|c,on|t,x",
		`document.getElementById('f').checkValidity()`:              "true",
	}
	for src, want := range cases {
		if got := eval(t, p, src); got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}
	if got := eval(t, p, `(document.getElementById('q').value = '', document.getElementById('f').checkValidity())`); got != "false" {
		t.Errorf("validity after clearing = %q", got)
	}
}

func TestTimersAndLoad(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := p.SetContent(ctx, `<script>
window.order = [];
document.addEventListener('DOMContentLoaded', () => order.push('dcl'));
window.addEventListener('load', () => order.push('load'));
setTimeout(() => order.push('t0'), 0);
setTimeout(() => order.push('t50'), 50);
Promise.resolve().then(() => order.push('micro'));
order.push('sync');
</script>`)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	got := eval(t, p, `order.join(',')`)
	if !strings.HasPrefix(got, "sync,micro,dcl") || !strings.Contains(got, "t50") || !strings.Contains(got, "load") {
		t.Errorf("order = %q", got)
	}
}

func TestModulesTLA(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<script type=module>
import { dep, later } from './dep.js';
import * as ns from './dep.js';
const v = await new Promise(r => setTimeout(() => r(dep + 1), 5));
const dyn = await import('./dyn.js');
window.result = [v, ns.dep, dyn.default, later(), ` + "`${'import('}x`" + `].join(',');
</script>`))
		case "/dep.js":
			w.Write([]byte(`export const dep = 41; export function later() { return 'L' }`))
		case "/dyn.js":
			w.Write([]byte(`await null; export default 'D';`))
		}
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if got := eval(t, p, `window.result`); got != "42,41,D,L,import(x" {
		t.Errorf("result = %q", got)
	}
}

// Fragments scroll to what they name (HTML "scroll to the fragment"): a
// URL loaded with one, a clicked link, location.hash, <a name>, and "#"
// back to the top; href="#" resolves without the current fragment.
func TestScrollToFragment(t *testing.T) {
	page := `<!DOCTYPE html><body style="margin:0">
		<a id=go href="#target">go</a> <a id=up href="#">up</a> <a id=named href="#old">named</a> <a id=enc href="#caf%C3%A9">enc</a>
		<div style="height:3000px"></div><h2 id=target style="margin:0;height:20px">T</h2>
		<div style="height:1000px"></div><a name=old>N</a>
		<div style="height:1000px"></div><p id="café" style="margin:0">C</p>
		<div style="height:3000px"></div></body>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(page))
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/#target"); err != nil {
		t.Fatal(err)
	}
	near := func(what, src string, want float64) {
		t.Helper()
		got := eval(t, p, src)
		var f float64
		if _, err := fmt.Sscan(got, &f); err != nil || math.Abs(f-want) > 1 {
			t.Errorf("%s: %s = %s, want %g", what, src, got, want)
		}
	}
	// the indicated element is at the top of the viewport
	atTop := func(what, sel string) {
		t.Helper()
		near(what, `scrollY > 2000 ? document.querySelector(`+"`"+sel+"`"+`).getBoundingClientRect().top : 'not scrolled: ' + scrollY`, 0)
	}
	atTop("loaded with #target", "#target")
	if got := eval(t, p, `document.querySelector(':target')?.id`); got != "target" {
		t.Errorf(":target after load = %q", got)
	}
	if got := eval(t, p, `up.href.endsWith('/#') + ' ' + document.createElement('a').href`); got != "true " {
		t.Errorf(`href="#" and no href: %q`, got)
	}
	eval(t, p, `up.click()`)
	near(`clicked href="#"`, `scrollY`, 0)
	eval(t, p, `go.click()`)
	atTop(`clicked href="#target"`, "#target")
	eval(t, p, `named.click()`)
	atTop(`<a name>`, "a[name=old]")
	eval(t, p, `scrollTo(0, 0); location.hash = 'target'`)
	atTop(`location.hash`, "#target")
	eval(t, p, `enc.click()`)
	atTop(`percent-encoded fragment`, "p")
	eval(t, p, `scrollTo(0, 100); location.hash = 'nowhere'`)
	near(`an unknown fragment leaves the scroll`, `scrollY`, 100)
}

// TestFormSubmissionBodies submits forms in each encoding to an echo
// server: entries the formdata event adds, a selected file, newlines
// normalized to CRLF, the urlencoded byte set (* kept, ~ escaped, space
// as +), a legacy charset with _charset_, and a click handler's submit()
// superseded by the button's own submission.
func TestFormSubmissionBodies(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/echo" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(`<iframe name=f></iframe>`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		mt, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if b := params["boundary"]; b != "" {
			body = bytes.ReplaceAll(body, []byte(b), []byte("B"))
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintf(w, "%s %s %s %q", r.Method, r.URL.RequestURI(), mt, body)
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	eval(t, p, `window.results = [];
const frame = document.querySelector('iframe');
const add = (form, name, value) => { const i = document.createElement('input'); i.type = 'hidden'; i.name = name; i.value = value; form.append(i); return i; };
const make = (enctype, method, charset) => {
  const form = document.createElement('form');
  Object.assign(form, { action: '/echo', method, enctype, target: 'f' });
  if (charset) form.acceptCharset = charset;
  document.body.append(form);
  return form;
};
const loaded = () => new Promise(res => { frame.onload = () => res(frame.contentDocument.body.textContent); });
(async () => {
  let f = make('application/x-www-form-urlencoded', 'post');
  add(f, 'a b', 'x*y~z\n');
  f.addEventListener('formdata', e => e.formData.append('ev', 'é'));
  let l = loaded(); f.submit(); results.push(await l);
  f = make('text/plain', 'post');
  add(f, 'a', 'b\nc');
  l = loaded(); f.submit(); results.push(await l);
  f = make('multipart/form-data', 'post');
  add(f, 'n', 'v');
  const fi = document.createElement('input'); fi.type = 'file'; fi.name = 'up';
  const dt = new DataTransfer(); dt.items.add(new File(['hi'], 'h.txt', { type: 'text/plain' })); fi.files = dt.files;
  f.append(fi);
  l = loaded(); f.submit(); results.push(await l);
  f = make('', 'get', 'windows-1252');
  add(f, 'q', 'é€ɑ'); add(f, '_charset_', '');
  l = loaded(); f.submit(); results.push(await l);
  f = make('', 'get');
  const n1 = add(f, 'n1', 'v1');
  const button = document.createElement('button'); f.append(button);
  button.addEventListener('click', () => { n1.value = 'v2'; f.submit(); n1.value = 'v3'; });
  l = loaded(); button.click(); results.push(await l);
  window.done = true;
})(); ''`)
	var got string
	for i := 0; i < 100 && got == ""; i++ {
		time.Sleep(30 * time.Millisecond)
		got = eval(t, p, `window.done ? results.join('\n') : ''`)
	}
	want := strings.Join([]string{
		`POST /echo application/x-www-form-urlencoded "a+b=x*y%7Ez%0D%0A&ev=%C3%A9"`,
		`POST /echo text/plain "a=b\r\nc\r\n"`,
		`POST /echo multipart/form-data "--B\r\nContent-Disposition: form-data; name=\"n\"\r\n\r\nv\r\n--B\r\nContent-Disposition: form-data; name=\"up\"; filename=\"h.txt\"\r\nContent-Type: text/plain\r\n\r\nhi\r\n--B--\r\n"`,
		`GET /echo?q=%E9%80%26%23593%3B&_charset_=windows-1252  ""`,
		`GET /echo?n1=v3  ""`,
	}, "\n")
	if got != want {
		t.Errorf("submissions:\n%s\nwant:\n%s", got, want)
	}
}

// TestControlsInLinksAndAutocomplete checks that a control inside a link
// follows the link unless it handles the click (submits, checks, ...), as
// in Chrome, and the autocomplete IDL attributes (the autofill processing
// model, and form.autocomplete's on/off).
func TestControlsInLinksAndAutocomplete(t *testing.T) {
	_, p := newTestPage(t)
	expectEval(t, p, [][2]string{{`(() => {
  const c = document.createElement('div'); document.body.append(c);
  const click = (markup, inForm) => {
    location.hash = 'start';
    const link = '<a href="#nav">' + markup + '</a>';
    c.innerHTML = inForm ? '<form onsubmit="event.preventDefault(); window.sub = true">' + link + '</form>' : link;
    window.sub = false;
    c.querySelector('#x').click();
    return (location.hash === '#nav' ? 'nav' : '-') + (window.sub ? '+sub' : '');
  };
  return [
    click('<button id=x>b</button>'),
    click('<button id=x>b</button>', true),
    click('<button id=x type=button>b</button>', true),
    click('<button id=x commandfor=y>b</button>', true),
    click('<input id=x type=checkbox>'),
    click('<input id=x>'),
  ].join(' ');
})()`, "nav -+sub nav nav - nav"}, {`(() => {
  const i = document.createElement('input'), f = document.createElement('form');
  const ac = v => { i.setAttribute('autocomplete', v); return i.autocomplete; };
  const fac = v => { f.setAttribute('autocomplete', v); return f.autocomplete; };
  const out = [ac(' Section-A  shipping WORK tel\t'), ac('name tel'), ac('home name'), ac('username webauthn'), ac('OFF'), fac('OFF'), fac('x')];
  i.type = 'hidden';
  out.push(ac('on') || '(none)');
  return out.join('|');
})()`, "section-a shipping work tel|||username webauthn|off|off|on|(none)"}})
}

// TestSelectEvents checks that changing a text field's selection through
// the API queues a select event (one for the changes of a task), and that
// calls that leave it unchanged don't; setRangeText() needs an argument.
func TestSelectEvents(t *testing.T) {
	_, p := newTestPage(t)
	eval(t, p, `window.log = [];
const i = document.createElement('input'); i.value = 'hello world'; document.body.append(i);
i.addEventListener('select', e => log.push(e.type + ':' + i.selectionStart + '-' + i.selectionEnd + ':' + e.bubbles));
i.setSelectionRange(0, 5);
setTimeout(() => { i.setSelectionRange(0, 5); setTimeout(() => { i.setRangeText('HI', 0, 5, 'select'); i.selectionEnd = 11; }, 0); }, 0);
let threw = ''; try { i.setRangeText(); } catch (e) { threw = e.name; }
window.threw = threw; ''`)
	var got string
	for k := 0; k < 50; k++ {
		time.Sleep(20 * time.Millisecond)
		if got = eval(t, p, `log.join(' ') + ' ' + threw`); strings.Count(got, "select:") >= 2 && k > 10 {
			break
		}
	}
	if want := "select:0-5:true select:0-8:true TypeError"; got != want {
		t.Errorf("select events = %q, want %q", got, want)
	}
}

// TestInvokerCommands checks command/commandfor buttons: the CommandEvent
// (cancelable, composed, its source), the built-in popover and dialog
// commands, custom commands, the reflection, and the auto button type.
func TestInvokerCommands(t *testing.T) {
	_, p := newTestPage(t)
	expectEval(t, p, [][2]string{{`(() => {
  document.body.innerHTML = '<div id=pop popover>p</div><dialog id=dlg>d</dialog><div id=div></div>' +
    '<button id=b1 commandfor=pop command=toggle-popover></button>' +
    '<button id=b2 commandfor=dlg command=SHOW-modal></button>' +
    '<button id=b3 commandfor=dlg command=close value=done></button>' +
    '<button id=b4 commandfor=div command=--go></button>' +
    '<button id=b5 commandfor=pop command=show-modal></button>' +
    '<form><button id=b6 commandfor=pop command=toggle-popover></button></form>';
  const log = [];
  for (const el of [pop, dlg, div]) el.addEventListener('command', e => log.push(el.id + ':' + e.command + ':' + (e.source && e.source.id) + ':' + e.cancelable + e.composed + e.bubbles));
  b1.click(); const popOpen = pop.matches(':popover-open');
  b2.click(); const modal = dlg.matches(':modal');
  b3.click();
  b4.click();
  b5.click();
  b6.click(); const b6pop = pop.matches(':popover-open');
  div.addEventListener('command', e => e.preventDefault());
  return [log.join(' '), popOpen, modal, dlg.open, dlg.returnValue, b6pop,
    b2.command, b4.command, (b4.command = 'bogus', b4.command), b1.commandForElement === pop,
    b1.type, b6.type, document.createElement('button').type,
    new CommandEvent('command', { command: '--x' }).source].join('|');
})()`, "pop:toggle-popover:b1:truetruefalse dlg:show-modal:b2:truetruefalse dlg:close:b3:truetruefalse div:--go:b4:truetruefalse|true|true|false|done|false|show-modal|--go||true|button|button|submit|"}})
}

// TestDocumentReferrer checks document.referrer and the Referer header of
// navigations: the full URL to the same origin, the origin alone to
// another (strict-origin-when-cross-origin, as Chrome sends), and none for
// rel=noreferrer.
func TestDocumentReferrer(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	page := func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path+"<"+r.Header.Get("Referer"))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<a id=l>link</a>`)
	}
	other := httptest.NewServer(http.HandlerFunc(page))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(page))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var refs []string
	for _, c := range []struct{ href, rel string }{{srv.URL + "/same?q", ""}, {other.URL + "/cross?q", ""}, {srv.URL + "/norefer", "noreferrer"}} {
		if err := p.Navigate(ctx, srv.URL+"/start"); err != nil {
			t.Fatal(err)
		}
		eval(t, p, `l.href = `+strconv.Quote(c.href)+`; l.rel = `+strconv.Quote(c.rel)+`; l.click(); ''`)
		var got string
		for i := 0; i < 100; i++ {
			time.Sleep(20 * time.Millisecond)
			if got = eval(t, p, `location.pathname === '/start' ? '' : document.referrer || '(none)'`); got != "" {
				break
			}
		}
		refs = append(refs, got)
	}
	want := []string{srv.URL + "/start", srv.URL + "/", "(none)"}
	if strings.Join(refs, " ") != strings.Join(want, " ") {
		t.Errorf("document.referrer = %q, want %q", refs, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if got, want := strings.Join(seen, " "), strings.Join([]string{"/start<", "/same<" + srv.URL + "/start", "/start<", "/cross<" + srv.URL + "/", "/start<", "/norefer<"}, " "); got != want {
		t.Errorf("Referer headers = %q, want %q", got, want)
	}
}

// TestParserFormAssociation checks controls the parser associates with a
// form that isn't their ancestor (<table><form><tr><td><input>, as legacy
// pages write it): they are its elements and submit with it, until the
// form leaves their tree. Also email IDN, option text and color values.
func TestParserFormAssociation(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<table><form id=f action=/x><tr><td><input name=q value=1><img name=pic></td></tr></table></form><div id=d></div>
<input type=email id=e value="a@exämle.com"><select><option id=o>&nbsp;x&nbsp;</option></select><input type=color id=c value=crimson>`); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{`[f.contains(q = document.querySelector('[name=q]')), q.form === f, f.elements.length, [...new FormData(f)].join(), f.pic === document.querySelector('img')].join()`, "false,true,1,q,1,true"},
		{`(() => { const tr = document.querySelector('tr'); d.append(tr); return [q.form === f, (f.remove(), q.form)].join(); })()`, "false,"},
		{`[e.value, JSON.stringify(o.text), c.value].join(' ')`, "a@xn--exmle-hra.com \"\u00a0x\u00a0\" #dc143c"},
	})
}

// TestBidiLayout checks right-to-left text: words of a right-to-left run
// are placed from the right (in a left-to-right paragraph too), a
// right-to-left paragraph keeps left-to-right runs in order, dir=rtl sets
// direction and start alignment, and an inline box in right-to-left text
// covers its words.
func TestBidiLayout(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<style>p { width: 400px; font: 16px sans-serif; margin: 0 }</style>
<p id=ltr>Go <span id=a1>مرحبا</span> <span id=a2>بالعالم</span> now</p>
<p id=rtl dir=rtl><span id=r1>مرحبا</span> <span id=e1>Hello</span> <span id=e2>World</span> <a id=link href=#><span id=r2>بالعالم</span> <span id=r3>كله</span></a></p>`); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{{`(() => {
  const r = id => document.getElementById(id).getBoundingClientRect();
  const left = (a, b) => r(a).right <= r(b).left + 0.5;
  const style = getComputedStyle(document.getElementById('rtl'));
  return [
    left('a2', 'a1'),            // the Arabic run reads right to left
    left('a1', 'ltr') === false, // (sanity: spans are inside the paragraph)
    left('e1', 'e2'),            // an English run in it stays left to right
    left('e2', 'r1'),            // ...to the left of the Arabic before it
    left('r3', 'r2'),            // the link's words, right to left
    left('link', 'e1'),          // the link (after the English) is left of it
    r('r1').right > 390,         // start alignment: at the right edge
    style.direction,
  ].join();
})()`, "true,true,true,true,true,true,true,rtl"}})
}

// TestRTLMirroring checks that flex rows, grid columns and over-constrained
// block margins run from the right edge under direction: rtl.
func TestRTLMirroring(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<style>body { margin: 0; width: 600px } div div { width: 100px; height: 10px }</style>
<div dir=rtl>
<div id=flex style="display: flex; width: 600px"><div id=f1></div><div id=f2></div></div>
<div id=rev style="display: flex; flex-direction: row-reverse; width: 600px"><div id=v1></div><div id=v2></div></div>
<div id=jleft style="display: flex; justify-content: left; width: 600px"><div id=l1></div><div id=l2></div></div>
<div id=col style="display: flex; flex-direction: column; align-items: flex-start; width: 600px"><div id=c1></div></div>
<div id=grid style="display: grid; grid-template-columns: 100px 200px; width: 600px"><div id=g1></div><div id=g2 style="justify-self: end"></div></div>
<div id=block style="width: 200px; height: 10px"></div>
</div>`); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{{`(() => {
  const r = id => document.getElementById(id).getBoundingClientRect();
  return [
    r('f1').left, r('f2').left,
    r('v1').left, r('v2').left,
    r('l1').left, r('l2').left,
    r('c1').left,
    r('g1').left, r('g2').left,
    r('block').left,
  ].join();
})()`, "500,400,0,100,100,0,500,500,300,400"}})
}

// TestBlockJustifySelf checks justify-self and justify-items on block-level
// boxes (values from Chrome 158): an aligned box shrinks to fit.
func TestBlockJustifySelf(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<style>body { margin: 0 } span { display: inline-block; width: 8px; height: 5px }</style>
<div style="width:200px; justify-items: legacy center"><div id=a style="width:50px;height:5px"></div><div id=a2 style="height:5px"><span></span></div></div>
<div style="width:200px; justify-items: center"><div id=b style="width:50px;height:5px"></div><div id=b2 style="height:5px"><span></span></div></div>
<div style="width:200px; justify-items: legacy center"><div><div id=c style="width:50px;height:5px"></div></div></div>
<div style="width:200px; justify-items: right"><p id=e style="margin:0 10px"><span></span></p></div>
<div style="width:200px; justify-items: center"><div id=h style="margin: 0 auto 0 0; width: 50px">x</div></div>
<div style="width:200px" dir=rtl><div id=i style="justify-self: end"><span></span></div><div id=j style="justify-self: self-start"><span></span></div></div>`); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{{`['a', 'a2', 'b', 'b2', 'c', 'e', 'h', 'i', 'j'].map(id => {
  const r = document.getElementById(id).getBoundingClientRect();
  return id + ':' + r.left + '/' + r.width;
}).join(' ')`, "a:75/50 a2:96/8 b:75/50 b2:96/8 c:75/50 e:182/8 h:0/50 i:0/8 j:192/8"}})
}

// TestRTLScroll checks that a right-to-left scroll container overflows to
// the left, with scrollLeft from -(scrollWidth - clientWidth) to 0 (values
// from Chrome 158).
func TestRTLScroll(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<style>body{margin:0}</style>
<div id=s dir=rtl style="width:100px;height:50px;overflow:auto;padding:0 5px"><div style="width:300px;height:10px"></div><div style="display:flex;gap:10px"><div id=i1 style="flex:none;width:80px;height:10px"></div><div id=i2 style="flex:none;width:80px;height:10px"></div></div></div>
<div id=rr style="display:flex;flex-direction:row-reverse;width:100px;height:50px;overflow:auto"><div style="flex:none;width:300px;height:10px"></div></div>`); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{{`(() => {
  const s = document.getElementById('s');
  const r = [s.scrollWidth, s.scrollLeft];
  s.scrollLeft = -50;
  r.push(s.scrollLeft, document.getElementById('i2').getBoundingClientRect().left);
  s.scrollLeft = 30;
  r.push(s.scrollLeft);
  s.scrollLeft = -1000;
  r.push(s.scrollLeft);
  // a row-reverse flex container's origin is at its main start, the right
  const rr = document.getElementById('rr');
  r.push(rr.scrollWidth);
  rr.scrollLeft = -50;
  r.push(rr.scrollLeft);
  rr.scrollLeft = 50;
  r.push(rr.scrollLeft);
  return r.join();
})()`, "310,0,-50,-15,0,-200,300,-50,0"}})
}

// TestRTLAbsStatic checks that an absolutely positioned block-level box
// with left and right auto starts at the right edge right to left (values
// from Chrome 158).
func TestRTLAbsStatic(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<style>body{margin:0} span{display:inline-block;width:10px;height:5px}</style>
<div dir=rtl style="width:300px;padding:0 7px;position:relative"><div id=a style="position:absolute;width:20px;height:5px"></div><div id=b style="position:absolute;height:5px;margin-right:4px"><span></span></div>text<div id=c style="position:absolute;width:20px;height:5px"></div> more</div>`); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{{`['a', 'b', 'c'].map(id => {
  const r = document.getElementById(id).getBoundingClientRect();
  return id + ':' + r.left + '/' + r.width;
}).join(' ')`, "a:287/20 b:293/10 c:287/20"}})
}

// TestRTLLogicalProperties checks that inline-start/end properties map to
// the right side right to left (values from Chrome 158).
func TestRTLLogicalProperties(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<style>body{margin:0} #a{margin-inline-start:10px;padding-inline-end:5px;border-inline-start:3px solid;border-start-start-radius:4px;width:50px;height:5px} #r{position:relative;width:200px;height:20px} #c{position:absolute;inset-inline-start:7px;width:10px;height:5px} ul{margin:0}</style><div dir=rtl style="width:200px"><div id=a></div><div id=r><div id=c></div></div><ul id=u><li>x</li></ul></div>`); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{{`(() => { const g = id => getComputedStyle(document.getElementById(id)); const r = id => document.getElementById(id).getBoundingClientRect(); const a = g("a"); return [a.marginLeft, a.marginRight, a.marginInlineStart, a.paddingLeft, a.paddingRight, a.paddingInlineEnd, a.borderLeftWidth, a.borderRightWidth, a.borderTopRightRadius, a.borderTopLeftRadius, r("a").left, g("c").left, g("c").right, g("c").insetInlineStart, r("c").left, g("u").paddingRight, g("u").paddingLeft].join(); })()`, "0px,10px,10px,5px,0px,5px,0px,3px,4px,0px,132,183px,7px,7px,183,40px,0px"}})
}

// TestBidiNumberSpaces checks that the spaces around a number in
// right-to-left text stay on both sides of it: a word's trailing space
// takes its own (right-to-left) level.
func TestBidiNumberSpaces(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<p dir=rtl id=p style="width:300px;font:20px sans-serif">قبل 4 ساعة</p>`); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{{`(() => {
  const t = document.getElementById('p').firstChild;
  const rect = (s, e) => { const r = document.createRange(); r.setStart(t, s); r.setEnd(t, e); return r.getBoundingClientRect(); };
  const before = rect(0, 3), num = rect(4, 5), after = rect(6, 10);
  // visually: after, space, number, space, before
  return [num.left - after.right > 2, before.left - num.right > 2, before.left - num.right < 10].join();
})()`, "true,true,true"}})
}

func TestFragmentRevealsAncestors(t *testing.T) {
	_, p := newTestPage(t)
	setContent(t, p, `<!doctype html><details id="outer"><summary id="tab">Title</summary>
		<div hidden="until-found" id="box"><details id="inner" hidden="until-found">
		<p id="item">target</p></details></div></details>`)
	got := eval(t, p, `(() => {
		location.hash = "#tab";
		const log = [outer.open];
		outer.addEventListener("beforematch", e => log.push(e.target.id, inner.open, outer.open));
		location.hash = "#item";
		log.push(inner.hidden, box.hidden, outer.open);
		return log.join();
	})()`)
	if got != "false,inner,true,false,box,true,false,false,false,true" {
		t.Fatal(got)
	}
	got = eval(t, p, `(() => {
		outer.open = false;
		inner.hidden = "until-found";
		const element = inner; element.onbeforematch = () => element.remove();
		location.hash = "#inner";
		return [outer.open, element.isConnected].join();
	})()`)
	if got != "false,false" {
		t.Fatal(got)
	}
}
