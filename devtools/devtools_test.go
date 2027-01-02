package devtools

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/adrianliechti/scout/browser"
)

const testPage = `<!doctype html>
<html><head><title>Test page</title>
<style>p { color: blue; margin: 2px } .x { color: green }</style>
</head><body>
<p id="first" class="x">Hello <b>world</b></p>
<p>Second</p>
<!-- a comment -->
<div id="host"></div>
<iframe src="/frame"></iframe>
<script>
document.getElementById("host").attachShadow({mode: "open"}).innerHTML = "<i>shadowed</i>";
console.log("hello", {a: 1, b: [1, 2], c: "s"}, 42);
console.warn("careful");
console.table([{x: 1}, {x: 2, y: 3}]);
console.group("grouped");
console.info("inside");
console.groupEnd();
document.cookie = "visit=1; path=/";
localStorage.setItem("theme", "dark");
fetch("/data.json").then(r => r.json()).then(d => console.log("data", d.ok));
fetch("/missing");
setTimeout(() => { null.boom }, 0);
Promise.reject(new TypeError("rejected"));
</script>
</body></html>`

func testServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "abc", Path: "/", HttpOnly: true})
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, testPage)
		case "/frame":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><p class="in-frame">Framed</p>`)
		case "/data.json":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Disposition", "attachment; filename=\"caf\xe9.json\"") // (Latin-1: not UTF-8)
			fmt.Fprint(w, `{"ok": true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// testFrontend is a frontend: it calls the Inspector's methods and
// collects its events.
type testFrontend struct {
	t       *testing.T
	f       *Frontend
	mu      sync.Mutex
	seq     int64
	replies map[int64]map[string]jsontext.Value
	events  []map[string]jsontext.Value
	ch      chan struct{}
}

func connect(t *testing.T, in *Inspector) *testFrontend {
	tf := &testFrontend{t: t, replies: map[int64]map[string]jsontext.Value{}, ch: make(chan struct{}, 1)}
	tf.f = in.Connect(func(batch []byte) {
		var msgs []map[string]jsontext.Value
		if err := json.Unmarshal(batch, &msgs); err != nil {
			t.Errorf("batch %s: %v", batch, err)
			return
		}
		tf.mu.Lock()
		for _, m := range msgs {
			if id, ok := m["id"]; ok {
				var n int64
				_ = json.Unmarshal(id, &n)
				tf.replies[n] = m
			} else {
				tf.events = append(tf.events, m)
			}
		}
		tf.mu.Unlock()
		select {
		case tf.ch <- struct{}{}:
		default:
		}
	})
	t.Cleanup(tf.f.Close)
	return tf
}

// call calls a method and decodes its result into out (if not nil).
func (tf *testFrontend) call(method string, params any, out any) error {
	tf.t.Helper()
	tf.mu.Lock()
	tf.seq++
	id := tf.seq
	tf.mu.Unlock()
	b, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if params == nil {
		b, _ = json.Marshal(map[string]any{"id": id, "method": method})
	}
	tf.f.Handle(b)
	deadline := time.After(10 * time.Second)
	for {
		tf.mu.Lock()
		m, ok := tf.replies[id]
		tf.mu.Unlock()
		if ok {
			if e, ok := m["error"]; ok {
				var s string
				_ = json.Unmarshal(e, &s)
				return fmt.Errorf("%s", s)
			}
			if out != nil {
				if err := json.Unmarshal(m["result"], out, json.MatchCaseInsensitiveNames(true)); err != nil {
					tf.t.Fatalf("%s result %s: %v", method, m["result"], err)
				}
			}
			return nil
		}
		select {
		case <-tf.ch:
		case <-time.After(20 * time.Millisecond):
		case <-deadline:
			tf.t.Fatalf("%s: no reply", method)
		}
	}
}

func (tf *testFrontend) mustCall(method string, params any, out any) {
	tf.t.Helper()
	if err := tf.call(method, params, out); err != nil {
		tf.t.Fatalf("%s: %v", method, err)
	}
}

// forNode accepts the params of an event about node id.
func forNode(id int, also func(p string) bool) func(jsontext.Value) bool {
	return func(p jsontext.Value) bool {
		var v struct {
			ID int `json:"id"`
		}
		_ = json.Unmarshal(p, &v)
		return v.ID == id && also(string(p))
	}
}

// event waits for an event of method whose params ok accepts.
func (tf *testFrontend) event(method string, ok func(params jsontext.Value) bool) jsontext.Value {
	tf.t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		tf.mu.Lock()
		for _, e := range tf.events {
			var m string
			_ = json.Unmarshal(e["method"], &m)
			if m == method && (ok == nil || ok(e["params"])) {
				tf.mu.Unlock()
				return e["params"]
			}
		}
		tf.mu.Unlock()
		select {
		case <-tf.ch:
		case <-time.After(20 * time.Millisecond):
		case <-deadline:
			tf.t.Fatalf("no event %s", method)
		}
	}
}

func openPage(t *testing.T, u string, opts Options) (*browser.Browser, *browser.Page, *Inspector) {
	t.Helper()
	b := browser.New(browser.Options{})
	t.Cleanup(b.Close)
	p := b.NewPage()
	in := New(p, opts)
	t.Cleanup(in.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, u); err != nil {
		t.Fatal(err)
	}
	return b, p, in
}

type enableResult struct {
	URL, Title string
	Console    []consoleMessage
	Network    []netRequest
}

// waitFor polls the Inspector's history until ok holds for it.
func waitFor(t *testing.T, tf *testFrontend, what string, ok func(r enableResult) bool) enableResult {
	t.Helper()
	for i := 0; i < 200; i++ {
		var r enableResult
		tf.mustCall("Inspector.enable", nil, &r)
		if ok(r) {
			return r
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("waiting for %s", what)
	return enableResult{}
}

func TestConsole(t *testing.T) {
	srv := testServer(t)
	_, _, in := openPage(t, srv.URL, Options{})
	tf := connect(t, in)
	r := waitFor(t, tf, "the page's messages", func(r enableResult) bool {
		n := 0
		for _, m := range r.Console {
			if m.Text == "data true" || m.Source == "exception" || m.Source == "network" {
				n++
			}
		}
		return n == 4
	})
	if r.Title != "Test page" {
		t.Errorf("title %q", r.Title)
	}
	var got []string
	for _, m := range r.Console {
		got = append(got, m.Source+"/"+m.Level+"/"+m.Type+": "+m.Text)
	}
	for _, want := range []string{
		`console/log/log: hello {a: 1, b: [1, 2], c: "s"} 42`,
		"console/warning/warning: careful",
		"console/log/startGroup: grouped",
		"console/info/info:   inside",
		"console/log/endGroup: ",
		"network/error/log: Failed to load resource: the server responded with a status of 404 (Not Found)",
		"console/log/log: data true",
		"exception/error/error: Uncaught TypeError: Cannot read properties of null (reading 'boom')",
		"exception/error/error: Uncaught (in promise) TypeError: rejected",
	} {
		found := false
		for _, g := range got {
			found = found || g == want
		}
		if !found {
			t.Errorf("no message %q in\n%s", want, strings.Join(got, "\n"))
		}
	}
	hello := r.Console[0]
	if len(hello.Args) != 3 || hello.Args[1].Preview == nil || hello.Args[1].ObjectID == "" {
		t.Fatalf("hello's arguments: %+v", hello.Args)
	}
	pv, _ := json.Marshal(hello.Args[1].Preview)
	if want := `{"properties":[{"name":"a","type":"number","value":"1"},{"name":"b","type":"object","subtype":"array","value":"Array(2)"},{"name":"c","type":"string","value":"s"}]}`; string(pv) != want {
		t.Errorf("preview %s, want %s", pv, want)
	}
	for _, m := range r.Console {
		if m.Type == "table" {
			tb, _ := json.Marshal(m.Table)
			if want := `{"columns":["(index)","x","y"],"rows":[[{"name":"","type":"string","value":"0"},{"name":"x","type":"number","value":"1"},null],[{"name":"","type":"string","value":"1"},{"name":"x","type":"number","value":"2"},{"name":"y","type":"number","value":"3"}]]}`; string(tb) != want {
				t.Errorf("table %s\nwant  %s", tb, want)
			}
		}
	}

	// properties
	var props struct {
		Properties []property
	}
	tf.mustCall("Runtime.getProperties", map[string]any{"objectId": hello.Args[1].ObjectID}, &props)
	var names []string
	for _, p := range props.Properties {
		names = append(names, p.Name)
	}
	if strings.Join(names, " ") != "a b c [[Prototype]]" {
		t.Errorf("properties %v", names)
	}

	// evaluation
	eval := func(src string) (string, string) {
		var res struct{ Result, Exception *remoteObject }
		tf.mustCall("Console.evaluate", map[string]any{"expression": src}, &res)
		if res.Exception != nil {
			return "", res.Exception.Description
		}
		return res.Result.Type + " " + res.Result.Description, ""
	}
	for _, c := range [][2]string{
		{"1 + 2", "number 3"},
		{"let zz = 4", "undefined undefined"},
		{"zz * 2", "number 8"},
		{"{a: 1}", "object Object"},
		{"await Promise.resolve(5)", "number 5"},
		{"$$('p').length", "number 2"},
		{"$('#first').id", "string first"},
		{"$_ + '!'", "string first!"},
		{"document.title", "string Test page"},
	} {
		if got, ex := eval(c[0]); got != c[1] || ex != "" {
			t.Errorf("%s = %q %q, want %q", c[0], got, ex, c[1])
		}
	}
	// the console's functions are gone once the input ran
	eval("setTimeout(() => console.log('after: ' + typeof $ + typeof $0))")
	tf.event("Console.messageAdded", func(p jsontext.Value) bool { return strings.Contains(string(p), "after: undefinedundefined") })
	if _, ex := eval("throw new RangeError('bad')"); !strings.HasPrefix(ex, "RangeError: bad") {
		t.Errorf("exception %q", ex)
	}
	if _, ex := eval("await Promise.reject(new Error('no'))"); !strings.HasPrefix(ex, "Error: no") {
		t.Errorf("rejection %q", ex)
	}

	// getters run when asked
	var res struct{ Result *remoteObject }
	tf.mustCall("Console.evaluate", map[string]any{"expression": "({get g() { return 7 }})"}, &res)
	if res.Result.Preview == nil || res.Result.Preview.Properties[0].Value != "(...)" {
		t.Errorf("getter preview %+v", res.Result.Preview)
	}
	var got2 struct{ Result *remoteObject }
	tf.mustCall("Runtime.invokeGetter", map[string]any{"objectId": res.Result.ObjectID, "name": "g"}, &got2)
	if got2.Result == nil || got2.Result.Description != "7" {
		t.Errorf("getter %+v", got2.Result)
	}

	// clearing
	tf.mustCall("Console.clear", nil, nil)
	tf.event("Console.cleared", nil)
	tf.mustCall("Console.evaluate", map[string]any{"expression": "console.log('after')"}, nil)
	tf.event("Console.messageAdded", func(p jsontext.Value) bool { return strings.Contains(string(p), `"text":"after"`) })
}

// A worker's values are read on its own event loop.
func TestConsoleOfWorker(t *testing.T) {
	_, _, in := openPage(t, testServer(t).URL, Options{})
	tf := connect(t, in)
	var res struct{ Result, Exception *remoteObject }
	tf.mustCall("Console.evaluate", map[string]any{"expression": `globalThis.w = new Worker(URL.createObjectURL(new Blob([
		"const o = {n: 1, list: [1, 2], get late() { return this.n + 1 }}; console.log('of the worker', o); onmessage = () => { for (;;); }"]))); 0`}, &res)
	r := waitFor(t, tf, "the worker's message", func(r enableResult) bool {
		return slices.ContainsFunc(r.Console, func(m consoleMessage) bool { return strings.HasPrefix(m.Text, "of the worker") })
	})
	var o *remoteObject
	for _, m := range r.Console {
		if strings.HasPrefix(m.Text, "of the worker") {
			o = m.Args[1]
		}
	}
	var props struct{ Properties []property }
	tf.mustCall("Runtime.getProperties", map[string]any{"objectId": o.ObjectID}, &props)
	var names []string
	for _, p := range props.Properties {
		names = append(names, p.Name)
	}
	if got := strings.Join(names, " "); got != "n list late [[Prototype]]" {
		t.Errorf("properties %s", got)
	}
	tf.mustCall("Runtime.invokeGetter", map[string]any{"objectId": o.ObjectID, "name": "late"}, &res)
	if res.Result == nil || res.Result.Description != "2" {
		t.Errorf("getter: %+v", res.Result)
	}

	// One that is busy doesn't hold up the frontend, and one that is gone
	// takes its values along.
	tf.mustCall("Console.evaluate", map[string]any{"expression": `w.postMessage(0)`}, &res)
	time.Sleep(50 * time.Millisecond)
	if err := tf.call("Runtime.getProperties", map[string]any{"objectId": o.ObjectID}, nil); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Errorf("properties of a busy worker's object: %v", err)
	}
	tf.mustCall("Console.evaluate", map[string]any{"expression": `w.terminate()`}, &res)
	time.Sleep(50 * time.Millisecond)
	if err := tf.call("Runtime.getProperties", map[string]any{"objectId": o.ObjectID}, nil); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Errorf("properties of an ended worker's object: %v", err)
	}
}

func TestNetwork(t *testing.T) {
	srv := testServer(t)
	_, _, in := openPage(t, srv.URL, Options{})
	tf := connect(t, in)
	r := waitFor(t, tf, "the requests", func(r enableResult) bool {
		n := 0
		for _, q := range r.Network {
			switch strings.TrimPrefix(q.URL, srv.URL) {
			case "", "/", "/data.json":
				if q.Finished {
					n++
				}
			case "/missing": // nothing reads its body
				if q.Status != 0 {
					n++
				}
			}
		}
		return n == 3
	})
	byPath := map[string]netRequest{}
	for _, q := range r.Network {
		path := strings.TrimPrefix(q.URL, srv.URL)
		if path == "" {
			path = "/"
		}
		byPath[path] = q
	}
	doc, data, missing := byPath["/"], byPath["/data.json"], byPath["/missing"]
	if doc.Type != "Document" || doc.Status != 200 || doc.MimeType != "text/html" || !doc.HasBody {
		t.Errorf("document %+v", doc)
	}
	if data.Type != "Fetch" || data.Status != 200 || data.Size != 12 || data.Start == 0 || data.End < data.Start {
		t.Errorf("data %+v", data)
	}
	if missing.Status != 404 {
		t.Errorf("missing %+v", missing)
	}
	if !strings.Contains(fmt.Sprint(data.ResponseHeaders), "caf\ufffd.json") {
		t.Errorf("a header not in UTF-8: %v", data.ResponseHeaders)
	}
	var body struct{ Text, MimeType string }
	tf.mustCall("Network.getBody", map[string]any{"id": data.ID}, &body)
	if body.Text != `{"ok": true}` || body.MimeType != "application/json" {
		t.Errorf("body %+v", body)
	}
	// a new request, as an event
	tf.mustCall("Console.evaluate", map[string]any{"expression": "fetch('/data.json?again')"}, nil)
	tf.event("Network.updated", func(p jsontext.Value) bool {
		return strings.Contains(string(p), "again") && strings.Contains(string(p), `"finished":true`)
	})
}

func TestDOM(t *testing.T) {
	srv := testServer(t)
	var hmu sync.Mutex
	var highlights []*Highlight
	var modes []bool
	_, p, in := openPage(t, srv.URL, Options{
		Highlight:   func(h *Highlight) { hmu.Lock(); highlights = append(highlights, h); hmu.Unlock() },
		InspectMode: func(on bool) { hmu.Lock(); modes = append(modes, on); hmu.Unlock() },
	})
	p.SetViewport(800, 600)
	tf := connect(t, in)
	tf.mustCall("Inspector.enable", nil, nil)
	var doc struct{ Root domNode }
	tf.mustCall("DOM.getDocument", nil, &doc)
	root := doc.Root
	if root.Name != "#document" || len(root.Children) != 2 || root.Children[0].Name != "#doctype" || root.Children[1].Name != "html" {
		t.Fatalf("document %+v", root)
	}
	html := root.Children[1]
	if len(html.Children) != 2 || html.Children[0].Name != "head" || html.Children[0].Children != nil || html.Children[1].Name != "body" {
		t.Fatalf("html %+v", html)
	}
	body := html.Children[1]
	var tags []string
	for _, k := range body.Children {
		tags = append(tags, k.Name)
	}
	if strings.Join(tags, " ") != "p p #comment div iframe script" {
		t.Errorf("body's children %v", tags)
	}
	first, second := body.Children[0], body.Children[1]
	if first.ChildCount != 2 || first.Children != nil || strings.Join(first.Attrs, " ") != "id first class x" {
		t.Errorf("first %+v", first)
	}
	if second.ChildCount != 1 || len(second.Children) != 1 || second.Children[0].Value != "Second" {
		t.Errorf("second (its text inline) %+v", second)
	}
	var kids struct{ Children []domNode }
	tf.mustCall("DOM.getChildren", map[string]any{"id": first.ID}, &kids)
	if len(kids.Children) != 2 || kids.Children[0].Value != "Hello " || kids.Children[1].Name != "b" {
		t.Errorf("first's children %+v", kids.Children)
	}

	// a shadow root, under its host
	var host struct{ Children []domNode }
	tf.mustCall("DOM.getChildren", map[string]any{"id": body.Children[3].ID}, &host)
	if len(host.Children) != 1 || host.Children[0].Name != "#shadow-root" || host.Children[0].Mode != "open" || host.Children[0].Type != 11 {
		t.Errorf("the shadow host's children %+v", host.Children)
	}

	// changes
	tf.mustCall("Console.evaluate", map[string]any{"expression": "document.body.insertAdjacentHTML('afterbegin', '<div>new</div>'); first.className = 'y'"}, nil)
	tf.event("DOM.childrenUpdated", forNode(body.ID, func(p string) bool { return strings.Contains(p, `"name":"div"`) }))
	tf.event("DOM.attributesUpdated", forNode(first.ID, func(p string) bool { return strings.Contains(p, `"class","y"`) }))
	tf.mustCall("DOM.setAttribute", map[string]any{"id": first.ID, "name": "title", "value": "t"}, nil)
	tf.event("DOM.attributesUpdated", func(p jsontext.Value) bool { return strings.Contains(string(p), `"title","t"`) })
	var outer struct{ HTML string }
	tf.mustCall("DOM.getOuterHTML", map[string]any{"id": first.ID}, &outer)
	if outer.HTML != `<p id="first" class="y" title="t">Hello <b>world</b></p>` {
		t.Errorf("outer HTML %s", outer.HTML)
	}

	// styles
	var st struct {
		Rules    []styleRule
		Computed [][2]string
		Box      *boxModel
	}
	tf.mustCall("CSS.getStyles", map[string]any{"id": second.ID}, &st)
	if len(st.Rules) == 0 || st.Rules[0].Selector != "p" || st.Rules[0].Source != "<style>" || st.Box == nil || st.Box.Margin != [4]float64{2, 2, 2, 2} {
		t.Errorf("styles %+v %+v", st.Rules, st.Box)
	}

	// search and reveal: a node inside a node not sent yet
	var found struct{ IDs []int }
	tf.mustCall("DOM.search", map[string]any{"query": "world"}, &found)
	if len(found.IDs) != 1 {
		t.Fatalf("search %v", found.IDs)
	}
	// in a frame: revealing it sends the frame's document
	tf.mustCall("DOM.search", map[string]any{"query": ".in-frame"}, &found)
	if len(found.IDs) != 1 {
		t.Fatalf("search in the frame %v", found.IDs)
	}
	tf.mustCall("DOM.reveal", map[string]any{"id": found.IDs[0]}, nil)
	tf.event("DOM.childrenUpdated", func(p jsontext.Value) bool {
		return strings.Contains(string(p), `"name":"#document"`)
	})

	// $0
	tf.mustCall("DOM.setSelected", map[string]any{"id": first.ID}, nil)
	var res struct{ Result *remoteObject }
	tf.mustCall("Console.evaluate", map[string]any{"expression": "$0"}, &res)
	if res.Result.Subtype != "node" || res.Result.Description != "p#first.y" {
		t.Errorf("$0 %+v", res.Result)
	}
	// a node of the console, in the tree
	tf.mustCall("Console.evaluate", map[string]any{"expression": "document.querySelector('b')"}, &res)
	var node struct{ ID int }
	tf.mustCall("DOM.requestNode", map[string]any{"objectId": res.Result.ObjectID}, &node)
	if node.ID != kids.Children[1].ID {
		t.Errorf("requestNode %d, want %d", node.ID, kids.Children[1].ID)
	}

	// highlighting and the picker
	tf.mustCall("DOM.highlight", map[string]any{"id": second.ID}, nil)
	tf.mustCall("DOM.setInspectMode", map[string]any{"enabled": true}, nil)
	if !in.Inspecting() {
		t.Error("not inspecting")
	}
	in.InspectAt(20, 50, true) // the second paragraph
	tf.event("DOM.inspect", nil)
	tf.event("DOM.inspectModeChanged", func(p jsontext.Value) bool { return strings.Contains(string(p), "false") })
	hmu.Lock()
	if len(highlights) < 2 || highlights[0] == nil || highlights[0].Border.W != 780 || highlights[0].Margin.W != 784 || highlights[0].Label != "p  780 × 18" {
		t.Errorf("highlights %+v %+v", highlights[0], highlights)
	}
	if fmt.Sprint(modes) != "[true false]" {
		t.Errorf("inspect modes %v", modes)
	}
	hmu.Unlock()

	// edits
	tf.mustCall("DOM.remove", map[string]any{"id": second.ID}, nil)
	tf.event("DOM.childrenUpdated", forNode(body.ID, func(p string) bool { return !strings.Contains(p, fmt.Sprintf(`"id":%d,`, second.ID)) }))

	// a new document
	tf.mustCall("Console.evaluate", map[string]any{"expression": "location.href = '/?2'"}, nil)
	tf.event("DOM.documentUpdated", nil)
}

func TestStorage(t *testing.T) {
	srv := testServer(t)
	_, p, in := openPage(t, srv.URL, Options{})
	tf := connect(t, in)
	tf.mustCall("Inspector.enable", nil, nil)
	_ = p
	var cookies struct{ Cookies []cookie }
	tf.mustCall("Storage.getCookies", nil, &cookies)
	if len(cookies.Cookies) != 2 || cookies.Cookies[0].Name != "session" || !cookies.Cookies[0].HttpOnly || cookies.Cookies[1].Name != "visit" {
		t.Errorf("cookies %+v", cookies.Cookies)
	}
	tf.mustCall("Storage.setCookie", map[string]any{"name": "added", "value": "x", "path": "/"}, nil)
	tf.mustCall("Storage.deleteCookie", map[string]any{"name": "visit", "domain": "127.0.0.1", "path": "/"}, nil)
	var res struct{ Result *remoteObject }
	tf.mustCall("Console.evaluate", map[string]any{"expression": "document.cookie"}, &res)
	if res.Result.Description != "added=x" {
		t.Errorf("document.cookie %q", res.Result.Description)
	}

	var items struct {
		Origin string
		Items  [][2]string
	}
	tf.mustCall("Storage.getItems", map[string]any{"session": false}, &items)
	if len(items.Items) != 1 || items.Items[0] != [2]string{"theme", "dark"} || items.Origin != srv.URL {
		t.Errorf("localStorage %+v", items)
	}
	tf.mustCall("Storage.setItem", map[string]any{"key": "mode", "value": "m", "oldKey": "theme"}, nil)
	tf.mustCall("Console.evaluate", map[string]any{"expression": "localStorage.getItem('theme') + localStorage.getItem('mode')"}, &res)
	if res.Result.Description != "nullm" {
		t.Errorf("after the edit %q", res.Result.Description)
	}

	tf.mustCall("Console.evaluate", map[string]any{"expression": `await (async () => {
		const root = await navigator.storage.getDirectory();
		const f = await root.getFileHandle('a.txt', { create: true });
		const w = await f.createWritable(); await w.write('content'); await w.close();
		const r = indexedDB.open('db', 1);
		r.onupgradeneeded = () => r.result.createObjectStore('things', { autoIncrement: true });
		const db = await new Promise((ok) => r.onsuccess = () => ok(r.result));
		const tx = db.transaction('things', 'readwrite');
		tx.objectStore('things').add({ name: 'one' });
		await new Promise((ok) => tx.oncomplete = ok);
	})()`}, nil)
	var fs struct{ Root *fsEntry }
	tf.mustCall("Storage.getFileSystem", nil, &fs)
	if fs.Root == nil || len(fs.Root.Children) != 1 || fs.Root.Children[0].Name != "a.txt" || fs.Root.Children[0].Size != 7 {
		t.Errorf("file system %+v", fs.Root)
	}
	var file struct {
		Text string
		Size int
	}
	tf.mustCall("Storage.readFile", map[string]any{"path": []string{"a.txt"}}, &file)
	if file.Text != "content" || file.Size != 7 {
		t.Errorf("file %+v", file)
	}
	tf.mustCall("Storage.removeFile", map[string]any{"path": []string{"a.txt"}}, nil)
	fs.Root = nil
	tf.mustCall("Storage.getFileSystem", nil, &fs)
	if len(fs.Root.Children) != 0 {
		t.Errorf("after the removal %+v %+v", fs.Root, fs.Root.Children[0])
	}
	var dbs struct{ Databases []idbDatabase }
	tf.mustCall("Storage.getIndexedDB", nil, &dbs)
	if len(dbs.Databases) != 1 || dbs.Databases[0].Stores[0].Name != "things" || dbs.Databases[0].Stores[0].Records != 1 {
		t.Errorf("databases %+v", dbs.Databases)
	}
	var recs struct {
		Records []idbRecord
		Total   int
	}
	tf.mustCall("Storage.getIndexedDBRecords", map[string]any{"db": "db", "store": "things"}, &recs)
	if recs.Total != 1 || recs.Records[0].Key != "1" || recs.Records[0].Value != `{name: "one"}` {
		t.Errorf("records %+v", recs)
	}
}

// TestHandler talks to the Inspector over Handler's WebSocket.
func TestHandler(t *testing.T) {
	srv := testServer(t)
	_, _, in := openPage(t, srv.URL, Options{})
	hs := httptest.NewServer(Handler(in))
	defer hs.Close()
	res, err := http.Get(hs.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("frontend: %s", res.Status)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(hs.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"id":1,"method":"Inspector.enable"}`)); err != nil {
		t.Fatal(err)
	}
	_, msg, err := ws.Read(ctx)
	for err == nil && strings.HasPrefix(string(msg), `[{"method":`) && !strings.Contains(string(msg), `{"id":1,`) {
		_, msg, err = ws.Read(ctx) // (an event of the page came first, perhaps in the same message)
	}
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(msg), `{"id":1,"result":{`) || !strings.Contains(string(msg), `"title":"Test page"`) {
		t.Errorf("reply %.200s", msg)
	}
}

// A context menu's Inspect opens the frontend: the element is selected
// once it enables.
func TestInspectBeforeTheFrontendEnables(t *testing.T) {
	srv := testServer(t)
	_, _, in := openPage(t, srv.URL, Options{})
	in.Inspect(20, 40) // the second paragraph
	tf := connect(t, in)
	tf.mustCall("Inspector.enable", nil, nil)
	tf.event("DOM.inspectPending", nil)
	tf.mustCall("DOM.getDocument", nil, nil)
	inspected := func(want string) {
		t.Helper()
		// the frontend selects the node DOM.inspect names
		var p struct {
			ID int `json:"id"`
		}
		tf.event("DOM.inspect", func(v jsontext.Value) bool { return json.Unmarshal(v, &p) == nil })
		tf.mu.Lock()
		tf.events = nil
		tf.mu.Unlock()
		tf.mustCall("DOM.setSelected", map[string]any{"id": p.ID}, nil)
		var res struct{ Result *remoteObject }
		tf.mustCall("Console.evaluate", map[string]any{"expression": "$0.textContent"}, &res)
		if res.Result == nil || res.Result.Description != want {
			t.Errorf("inspected %+v, want %q", res.Result, want)
		}
	}
	inspected("Second")

	// with the frontend enabled, at once
	in.Inspect(20, 20)
	inspected("Hello world")
}
