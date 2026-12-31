package webdriver

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/adrianliechti/scout/internal/wire"
)

// bidi is a minimal WebDriver BiDi client.
type bidi struct {
	t  *testing.T
	ws *websocket.Conn

	mu      sync.Mutex
	nextID  int
	pending map[int]chan map[string]any
	events  []map[string]any // in arrival order
	order   []string         // methods of events and "result:<id>", in arrival order
	notify  chan struct{}
	closed  chan struct{} // closed when the server closes the connection
}

func dialBiDi(t *testing.T, u string) *bidi {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(64 << 20)
	c := &bidi{t: t, ws: ws, pending: map[int]chan map[string]any{}, notify: make(chan struct{}, 1), closed: make(chan struct{})}
	t.Cleanup(func() { ws.Close(websocket.StatusNormalClosure, "") })
	go func() {
		defer close(c.closed)
		for {
			_, b, err := ws.Read(context.Background())
			if err != nil {
				return
			}
			var m map[string]any
			if json.Unmarshal(b, &m, wire.Decode) != nil {
				continue
			}
			c.mu.Lock()
			if m["type"] == "event" {
				c.events = append(c.events, m)
				c.order = append(c.order, m["method"].(string))
			} else if id, ok := m["id"].(float64); ok {
				c.order = append(c.order, "result:"+m["type"].(string))
				if ch := c.pending[int(id)]; ch != nil {
					delete(c.pending, int(id))
					ch <- m
				}
			}
			c.mu.Unlock()
			select {
			case c.notify <- struct{}{}:
			default:
			}
		}
	}()
	return c
}

// send runs a command and returns the whole response message.
func (c *bidi) send(method string, params map[string]any) map[string]any {
	c.t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan map[string]any, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	b, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params}, wire.Encode)
	if err := c.ws.Write(context.Background(), websocket.MessageText, b); err != nil {
		c.t.Fatal(err)
	}
	select {
	case m := <-ch:
		return m
	case <-time.After(10 * time.Second):
		c.t.Fatalf("%s: no response", method)
		return nil
	}
}

// call runs a command that must succeed and returns its result.
func (c *bidi) call(method string, params map[string]any) map[string]any {
	c.t.Helper()
	m := c.send(method, params)
	if m["type"] != "success" {
		c.t.Fatalf("%s: %v: %v", method, m["error"], m["message"])
	}
	r, _ := m["result"].(map[string]any)
	return r
}

// fail runs a command that must fail with the error code want.
func (c *bidi) fail(method string, params map[string]any, want string) {
	c.t.Helper()
	m := c.send(method, params)
	if m["type"] != "error" || m["error"] != want {
		c.t.Fatalf("%s: got %v %v (%v), want error %q", method, m["type"], m["error"], m["message"], want)
	}
}

// event waits for the first event of method whose params match ok (nil
// matches any), removes it and returns its params.
func (c *bidi) event(method string, ok func(p map[string]any) bool) map[string]any {
	c.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		c.mu.Lock()
		for i, e := range c.events {
			p, _ := e["params"].(map[string]any)
			if e["method"] == method && (ok == nil || ok(p)) {
				c.events = append(c.events[:i:i], c.events[i+1:]...)
				c.mu.Unlock()
				return p
			}
		}
		c.mu.Unlock()
		select {
		case <-c.notify:
		case <-deadline:
			c.t.Fatalf("no %s event", method)
			return nil
		}
	}
}

// eventBeforeResult reports whether an event of method arrived before the
// first response since clearOrder.
func (c *bidi) eventBeforeResult(method string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, o := range c.order {
		if o == method {
			return true
		}
		if strings.HasPrefix(o, "result:") {
			return false
		}
	}
	return false
}

func (c *bidi) clearOrder() {
	c.mu.Lock()
	c.order = nil
	c.mu.Unlock()
}

func str(v any) string { s, _ := v.(string); return s }

func remote(v any) (string, any) {
	m, _ := v.(map[string]any)
	return str(m["type"]), m["value"]
}

func evalIn(c *bidi, ctx, expr string) map[string]any {
	c.t.Helper()
	return c.call("script.evaluate", map[string]any{
		"expression": expr, "target": map[string]any{"context": ctx}, "awaitPromise": true,
	})
}

func TestBiDiWithClassicSession(t *testing.T) {
	s := site(t)
	d := newDriver(t)
	caps := d.start(map[string]any{"webSocketUrl": true})
	u := str(caps["webSocketUrl"])
	if !strings.HasPrefix(u, "ws://") || !strings.HasSuffix(u, "/session/"+d.sid) {
		t.Fatalf("webSocketUrl = %q", u)
	}
	c := dialBiDi(t, u)
	c.call("session.subscribe", map[string]any{"events": []string{"browsingContext", "log.entryAdded", "network.beforeRequestSent"}})

	// The browsing context ids are the window handles.
	handle := d.ok("GET", d.s("/window"), nil).(string)
	tree := c.call("browsingContext.getTree", nil)["contexts"].([]any)
	top := tree[0].(map[string]any)
	eq(t, "context id", top["context"], handle)
	eq(t, "userContext", top["userContext"], "default")

	nav := c.call("browsingContext.navigate", map[string]any{"context": handle, "url": s.URL + "/", "wait": "complete"})
	navID := str(nav["navigation"])
	if navID == "" {
		t.Fatal("no navigation id")
	}
	for _, ev := range []string{"browsingContext.navigationStarted", "browsingContext.domContentLoaded", "browsingContext.load"} {
		p := c.event(ev, func(p map[string]any) bool { return p["context"] == handle })
		eq(t, ev+" navigation", p["navigation"], navID)
	}
	req := c.event("network.beforeRequestSent", func(p map[string]any) bool { return p["navigation"] == navID })
	eq(t, "request url", req["request"].(map[string]any)["url"], s.URL+"/")
	// The iframe is a child context.
	c.event("browsingContext.contextCreated", func(p map[string]any) bool { return p["parent"] == handle })

	eq(t, "classic title", d.ok("GET", d.s("/title"), nil), "Test Page")
	typ, val := remote(evalIn(c, handle, "document.title")["result"])
	eq(t, "evaluate", []any{typ, val}, []any{"string", "Test Page"})

	// Node references are shared with classic element ids.
	nodes := c.call("browsingContext.locateNodes", map[string]any{
		"context": handle, "locator": map[string]any{"type": "css", "value": ".para"},
	})["nodes"].([]any)
	if len(nodes) != 2 {
		t.Fatalf("locateNodes: %d nodes", len(nodes))
	}
	// the private world the locator ran in is no realm of the client's
	realms := c.call("script.getRealms", map[string]any{"context": handle})["realms"].([]any)
	eq(t, "realms after locateNodes", len(realms), 1)
	sid := str(nodes[0].(map[string]any)["sharedId"])
	eq(t, "sharedId = element id", sid, d.find("css selector", ".para"))
	if !strings.HasPrefix(sid, "f."+handle+".d.") || !strings.Contains(sid, ".e.") {
		t.Errorf("sharedId %q is not shaped like Chrome's (f.<context>.d.<document>.e.<n>)", sid)
	}
	r := c.call("script.callFunction", map[string]any{
		"functionDeclaration": "el => el.textContent", "target": map[string]any{"context": handle},
		"arguments": []any{map[string]any{"sharedId": sid}}, "awaitPromise": false,
	})
	_, val = remote(r["result"])
	eq(t, "callFunction with node", val, "First   paragraph")
	el := d.exec("return arguments[0]", map[string]any{elementKey: sid}).(map[string]any)
	eq(t, "classic sees the shared id", el[elementKey], sid)

	// A shadow host references its shadow root.
	host := evalIn(c, handle, "document.getElementById('host')")["result"].(map[string]any)
	sr, _ := host["value"].(map[string]any)["shadowRoot"].(map[string]any)
	if sr == nil || str(sr["sharedId"]) == "" || sr["value"].(map[string]any)["mode"] != "open" {
		t.Errorf("shadow host value = %v", host["value"])
	}

	evalIn(c, handle, "console.log('hi', 1, {a: 2})")
	lg := c.event("log.entryAdded", nil)
	eq(t, "log text", lg["text"], "hi 1 {a: 2}")
	eq(t, "log args", len(lg["args"].([]any)), 3)
	eq(t, "log source", lg["source"].(map[string]any)["context"], handle)
	evalIn(c, handle, "setTimeout(() => { throw new Error('late') }, 0); 1")
	lg = c.event("log.entryAdded", func(p map[string]any) bool { return p["type"] == "javascript" })
	eq(t, "uncaught text", lg["text"], "Uncaught Error: late")

	// With BiDi, the default handler (dismiss) closes a prompt as it opens,
	// as Chrome does.
	d.ok("POST", d.s("/element/"+d.find("css selector", "#pr")+"/click"), map[string]any{})
	p := c.event("browsingContext.userPromptOpened", nil)
	eq(t, "prompt", []any{p["type"], p["message"], p["defaultValue"], p["context"], p["handler"]},
		[]any{"prompt", "name?", "def", handle, "dismiss"})
	closed := c.event("browsingContext.userPromptClosed", nil)
	eq(t, "accepted", closed["accepted"], false)
	d.fail("GET", d.s("/alert/text"), nil, errNoSuchAlert)
	eq(t, "prompt result", d.ok("GET", d.s("/element/"+d.find("css selector", "#out")+"/text"), nil), "null")

	// Unknown commands and bad arguments.
	c.fail("browsingContext.nope", nil, "unknown command")
	c.fail("browsingContext.navigate", map[string]any{"context": "nope", "url": s.URL}, "no such frame")

	// A session without webSocketUrl has no BiDi endpoint.
	d2 := newDriver(t)
	d2.start(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if ws, _, err := websocket.Dial(ctx, strings.Replace(d2.base, "http", "ws", 1)+"/session/"+d2.sid, nil); err == nil {
		ws.CloseNow()
		t.Error("BiDi endpoint for a classic-only session")
	}
}

func TestBiDiOnlySession(t *testing.T) {
	s := site(t)
	d := newDriver(t)
	wsBase := strings.Replace(d.base, "http", "ws", 1)

	// Cross-origin WebSocket connections are refused.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if ws, _, err := websocket.Dial(ctx, wsBase+"/session", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://evil.example"}}}); err == nil {
		ws.CloseNow()
		t.Error("cross-origin WebSocket accepted")
	}

	c := dialBiDi(t, wsBase+"/session")
	st := c.call("session.status", nil)
	eq(t, "ready", st["ready"], true)
	c.fail("browsingContext.getTree", nil, "invalid session id")
	res := c.call("session.new", map[string]any{"capabilities": map[string]any{
		"alwaysMatch": map[string]any{"unhandledPromptBehavior": map[string]any{"default": "ignore"}},
	}})
	if str(res["sessionId"]) == "" {
		t.Fatal("no session id")
	}
	c.fail("session.new", map[string]any{"capabilities": map[string]any{}}, "session not created")
	c.call("session.subscribe", map[string]any{"events": []string{"browsingContext", "script.realmCreated"}})

	// contextCreated is sent before the create response.
	c.clearOrder()
	cr := c.call("browsingContext.create", map[string]any{"type": "tab"})
	id := str(cr["context"])
	if !c.eventBeforeResult("browsingContext.contextCreated") {
		t.Error("contextCreated after the create response")
	}
	c.event("browsingContext.contextCreated", func(p map[string]any) bool { return p["context"] == id })

	first := c.call("browsingContext.navigate", map[string]any{"context": id, "url": s.URL + "/", "wait": "interactive"})
	realm := c.event("script.realmCreated", func(p map[string]any) bool {
		return p["context"] == id && strings.HasPrefix(str(p["origin"]), "http://")
	})

	// Promises, exceptions, and values that stay in the page.
	r := evalIn(c, id, "new Promise(r => setTimeout(() => r(6 * 7), 10))")
	_, v := remote(r["result"])
	eq(t, "awaited", v, float64(42))
	eq(t, "realm", r["realm"], realm["realm"])
	r = c.call("script.evaluate", map[string]any{"expression": "nope()", "target": map[string]any{"context": id}, "awaitPromise": false})
	eq(t, "exception type", r["type"], "exception")
	if !strings.Contains(str(r["exceptionDetails"].(map[string]any)["text"]), "nope") {
		t.Errorf("exception text = %v", r["exceptionDetails"])
	}
	r = c.call("script.evaluate", map[string]any{
		"expression": "({x: 1})", "target": map[string]any{"context": id}, "awaitPromise": false, "resultOwnership": "root",
	})
	h := str(r["result"].(map[string]any)["handle"])
	if h == "" {
		t.Fatal("no handle with resultOwnership root")
	}
	r = c.call("script.callFunction", map[string]any{
		"functionDeclaration": "o => o.x + 1", "target": map[string]any{"context": id}, "awaitPromise": false,
		"arguments": []any{map[string]any{"handle": h}},
	})
	_, v = remote(r["result"])
	eq(t, "handle argument", v, float64(2))
	c.call("script.disown", map[string]any{"handles": []string{h}, "target": map[string]any{"context": id}})
	c.fail("script.callFunction", map[string]any{
		"functionDeclaration": "o => o", "target": map[string]any{"context": id}, "awaitPromise": false,
		"arguments": []any{map[string]any{"handle": h}},
	}, "no such handle")

	// With the ignore handler a prompt waits for handleUserPrompt.
	evalIn(c, id, "setTimeout(() => { window.answer = prompt('q?', 'd') }, 0)")
	p := c.event("browsingContext.userPromptOpened", func(p map[string]any) bool { return p["context"] == id })
	eq(t, "handler", p["handler"], "ignore")
	c.call("browsingContext.handleUserPrompt", map[string]any{"context": id, "accept": true, "userText": "typed"})
	closed := c.event("browsingContext.userPromptClosed", nil)
	eq(t, "closed", []any{closed["accepted"], closed["userText"]}, []any{true, "typed"})
	_, v = remote(evalIn(c, id, "window.answer")["result"])
	eq(t, "prompt answer", v, "typed")
	c.fail("browsingContext.handleUserPrompt", map[string]any{"context": id}, "no such alert")

	// Preload scripts run in new documents.
	c.call("script.addPreloadScript", map[string]any{"functionDeclaration": "() => { window.preloaded = 'yes' }"})
	c.call("browsingContext.navigate", map[string]any{"context": id, "url": s.URL + "/second", "wait": "complete"})
	_, v = remote(evalIn(c, id, "window.preloaded")["result"])
	eq(t, "preload", v, "yes")

	c.fail("browsingContext.traverseHistory", map[string]any{"context": id, "delta": -10}, "no such history entry")
	c.call("browsingContext.traverseHistory", map[string]any{"context": id, "delta": 0})
	_, v = remote(evalIn(c, id, "document.title")["result"])
	eq(t, "after zero delta", v, "Second")
	c.call("browsingContext.traverseHistory", map[string]any{"context": id, "delta": -1})
	// BiDi queues a traversal. Wait for its document, ignoring the
	// earlier load of this same URL still in the event queue.
	c.event("browsingContext.load", func(p map[string]any) bool {
		return p["context"] == id && p["url"] == s.URL+"/" && p["navigation"] != first["navigation"]
	})
	_, v = remote(evalIn(c, id, "document.title")["result"])
	eq(t, "after back", v, "Test Page")

	// A closed context fails at once instead of waiting for a load.
	c.call("browsingContext.close", map[string]any{"context": id})
	c.event("browsingContext.contextDestroyed", func(p map[string]any) bool { return p["context"] == id })
	start := time.Now()
	c.fail("browsingContext.navigate", map[string]any{"context": id, "url": s.URL + "/", "wait": "complete"}, "no such frame")
	if time.Since(start) > 2*time.Second {
		t.Error("navigate on a closed context was slow")
	}

	// Separate user contexts have separate cookies.
	uc := str(c.call("browser.createUserContext", nil)["userContext"])
	a := str(c.call("browsingContext.create", map[string]any{"type": "tab"})["context"])
	b := str(c.call("browsingContext.create", map[string]any{"type": "tab", "userContext": uc})["context"])
	for _, x := range []string{a, b} {
		c.call("browsingContext.navigate", map[string]any{"context": x, "url": s.URL + "/frame", "wait": "complete"})
	}
	evalIn(c, a, "document.cookie = 'k=v; path=/'")
	_, v = remote(evalIn(c, b, "document.cookie")["result"])
	eq(t, "cookie in other user context", v, "")
	_, v = remote(evalIn(c, b, "navigator.webdriver")["result"])
	eq(t, "webdriver-active flag in other user context", v, true)
	c.call("browser.removeUserContext", map[string]any{"userContext": uc})
	c.event("browsingContext.contextDestroyed", func(p map[string]any) bool { return p["context"] == b })

	// session.end answers, then closes the connection.
	c.call("session.end", nil)
	select {
	case <-c.closed:
	case <-time.After(5 * time.Second):
		t.Error("connection still open after session.end")
	}
}

// TestBiDiParamTypeError checks the message of a parameter of the wrong
// type: what was expected, and what came.
func TestBiDiParamTypeError(t *testing.T) {
	r := &bidiRequest{params: map[string]jsontext.Value{"n": jsontext.Value(`"x"`), "s": jsontext.Value(`[1]`)}}
	var n float64
	if err := r.decode("n", &n, true); err == nil || !strings.Contains(err.Error(), `parameter "n": expected float64, got string`) {
		t.Errorf("number: %v", err)
	}
	var s string
	if err := r.decode("s", &s, true); err == nil || !strings.Contains(err.Error(), `parameter "s": expected string, got array`) {
		t.Errorf("string: %v", err)
	}
}
