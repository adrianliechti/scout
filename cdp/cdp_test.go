package cdp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/wire"
)

type client struct {
	t      *testing.T
	ws     *websocket.Conn
	mu     sync.Mutex
	id     int
	waits  map[int]chan map[string]any
	events chan map[string]any
}

func dial(t *testing.T, u string) *client {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(64 << 20)
	c := &client{t: t, ws: ws, waits: map[int]chan map[string]any{}, events: make(chan map[string]any, 1000)}
	go func() {
		for {
			_, data, err := ws.Read(context.Background())
			if err != nil {
				return
			}
			var m map[string]any
			if json.Unmarshal(data, &m, wire.Decode) != nil {
				continue
			}
			if id, ok := m["id"].(float64); ok {
				c.mu.Lock()
				ch := c.waits[int(id)]
				c.mu.Unlock()
				if ch != nil {
					ch <- m
				}
				continue
			}
			select {
			case c.events <- m:
			default:
			}
		}
	}()
	return c
}

func (c *client) call(session, method string, params any) map[string]any {
	c.t.Helper()
	c.mu.Lock()
	c.id++
	id := c.id
	ch := make(chan map[string]any, 1)
	c.waits[id] = ch
	c.mu.Unlock()
	msg := map[string]any{"id": id, "method": method, "params": params}
	if session != "" {
		msg["sessionId"] = session
	}
	b, _ := json.Marshal(msg, wire.Encode)
	if err := c.ws.Write(context.Background(), websocket.MessageText, b); err != nil {
		c.t.Fatal(err)
	}
	select {
	case m := <-ch:
		if e, ok := m["error"]; ok {
			c.t.Fatalf("%s: error %v", method, e)
		}
		r, _ := m["result"].(map[string]any)
		return r
	case <-time.After(10 * time.Second):
		c.t.Fatalf("%s: no reply", method)
	}
	return nil
}

func (c *client) waitEvent(method string) map[string]any {
	c.t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case m := <-c.events:
			if m["method"] == method {
				p, _ := m["params"].(map[string]any)
				return p
			}
		case <-deadline:
			c.t.Fatalf("no %s event", method)
			return nil
		}
	}
}

func TestCDPFlow(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>T</title><h1>Hi</h1><button aria-label="Go">x</button><script>console.log("ready")</script>`)
	}))
	defer site.Close()

	b := browser.New(browser.Options{})
	defer b.Close()
	srv := NewServer(b, Options{})
	hs := httptest.NewServer(srv)
	defer hs.Close()

	resp, err := http.Get(hs.URL + "/json/version")
	if err != nil {
		t.Fatal(err)
	}
	var ver map[string]string
	_ = json.UnmarshalRead(resp.Body, &ver, wire.Decode)
	resp.Body.Close()
	if !strings.HasPrefix(ver["webSocketDebuggerUrl"], "ws://") {
		t.Fatalf("version: %v", ver)
	}

	c := dial(t, ver["webSocketDebuggerUrl"])
	defer c.ws.CloseNow()
	tid := c.call("", "Target.createTarget", map[string]any{"url": "about:blank"})["targetId"].(string)
	sid := c.call("", "Target.attachToTarget", map[string]any{"targetId": tid, "flatten": true})["sessionId"].(string)
	c.call(sid, "Page.enable", nil)
	c.call(sid, "Runtime.enable", nil)
	c.call(sid, "Page.setLifecycleEventsEnabled", map[string]any{"enabled": true})

	nav := c.call(sid, "Page.navigate", map[string]any{"url": site.URL + "/"})
	if nav["errorText"] != nil {
		t.Fatalf("navigate: %v", nav)
	}
	c.waitEvent("Page.loadEventFired")

	ev := c.call(sid, "Runtime.evaluate", map[string]any{"expression": "document.querySelector('h1').textContent + document.title", "returnByValue": true})
	if v := ev["result"].(map[string]any)["value"]; v != "HiT" {
		t.Fatalf("evaluate: %v", ev)
	}
	ev = c.call(sid, "Runtime.evaluate", map[string]any{"expression": "new Promise(r => setTimeout(() => r(7), 10))", "awaitPromise": true})
	if v := ev["result"].(map[string]any)["value"]; v != float64(7) {
		t.Fatalf("await: %v", ev)
	}
	ev = c.call(sid, "Runtime.evaluate", map[string]any{"expression": "nope.x"})
	if ev["exceptionDetails"] == nil {
		t.Fatalf("expected exception: %v", ev)
	}

	doc := c.call(sid, "DOM.getDocument", map[string]any{"depth": 1})
	root := doc["root"].(map[string]any)["nodeId"]
	q := c.call(sid, "DOM.querySelector", map[string]any{"nodeId": root, "selector": "button"})
	if q["nodeId"].(float64) == 0 {
		t.Fatal("querySelector found nothing")
	}
	box := c.call(sid, "DOM.getBoxModel", map[string]any{"nodeId": q["nodeId"]})
	if box["model"] == nil {
		t.Fatalf("box: %v", box)
	}

	m := box["model"].(map[string]any)
	if w := m["width"].(float64); w <= 0 || w > 100 {
		t.Fatalf("box width: %v", m)
	}
	cq := c.call(sid, "DOM.getContentQuads", map[string]any{"nodeId": q["nodeId"]})
	if qs := cq["quads"].([]any); len(qs) != 1 || len(qs[0].([]any)) != 8 {
		t.Fatalf("content quads: %v", cq)
	}

	// DOM edits are native: a page that wraps the DOM's methods sees none
	// of them run; a file selection fires trusted events
	file := t.TempDir() + "/a.txt"
	if err := os.WriteFile(file, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.call(sid, "Runtime.evaluate", map[string]any{"expression": `window.hooked = [];
		for (const [o, k] of [[Element.prototype, 'setAttribute'], [Element.prototype, 'removeAttribute'], [EventTarget.prototype, 'dispatchEvent'], [window, 'File'], [window, 'DataTransfer']]) {
			const f = o[k]; o[k] = function () { hooked.push(k); return f.apply(this, arguments); };
		}
		document.body.insertAdjacentHTML('beforeend', '<input type=file id=f>');
		f.addEventListener('change', (e) => { window.changed = e.isTrusted + ',' + e.target.files[0].name + ',' + e.target.files[0].size; });`})
	c.call(sid, "DOM.setAttributeValue", map[string]any{"nodeId": q["nodeId"], "name": "data-x", "value": "1"})
	c.call(sid, "DOM.setAttributeValue", map[string]any{"nodeId": q["nodeId"], "name": "data-y", "value": "2"})
	c.call(sid, "DOM.removeAttribute", map[string]any{"nodeId": q["nodeId"], "name": "data-y"})
	fi := c.call(sid, "DOM.querySelector", map[string]any{"nodeId": root, "selector": "#f"})
	c.call(sid, "DOM.setFileInputFiles", map[string]any{"nodeId": fi["nodeId"], "files": []string{file}})
	ev = c.call(sid, "Runtime.evaluate", map[string]any{"expression": `[hooked.length, document.querySelector('button').outerHTML, window.changed, Object.getOwnPropertyNames(f).length].join('|')`, "returnByValue": true})
	if v := ev["result"].(map[string]any)["value"]; v != `0|<button aria-label="Go" data-x="1">x</button>|true,a.txt,5|0` {
		t.Fatalf("native edits: %v", v)
	}

	// an XPath search and Page.setDocumentContent run none of the page's
	// script either, and the private world they use is never announced
	announced := func() (names []string) {
		for {
			select {
			case m := <-c.events:
				if m["method"] == "Runtime.executionContextCreated" {
					ctx, _ := m["params"].(map[string]any)["context"].(map[string]any)
					names = append(names, fmt.Sprint(ctx["name"]))
				}
			default:
				return names
			}
		}
	}
	announced()
	c.call(sid, "Runtime.evaluate", map[string]any{"expression": `window.hooked = [];
		for (const [o, k] of [[Document.prototype, 'evaluate'], [Document.prototype, 'open'], [Document.prototype, 'write'], [Document.prototype, 'close'], [XPathResult.prototype, 'snapshotItem']]) {
			const f = o[k]; o[k] = function () { hooked.push(k); return f.apply(this, arguments); };
		}`})
	sr := c.call(sid, "DOM.performSearch", map[string]any{"query": "//button[@aria-label='Go']"})
	if sr["resultCount"] != float64(1) {
		t.Fatalf("XPath search: %v", sr)
	}
	c.call(sid, "Page.setDocumentContent", map[string]any{"frameId": tid, "html": `<!doctype html><title>T</title><h1>Hi</h1><button aria-label="Go">x</button>`})
	ev = c.call(sid, "Runtime.evaluate", map[string]any{"expression": `[hooked.length, document.body.innerHTML].join('|')`, "returnByValue": true})
	if v := ev["result"].(map[string]any)["value"]; v != `0|<h1>Hi</h1><button aria-label="Go">x</button>` {
		t.Fatalf("search and document content: %v", v)
	}
	if names := announced(); len(names) != 0 {
		t.Fatalf("contexts announced: %q", names)
	}

	// screenshots and metrics
	c.call(sid, "Emulation.setDeviceMetricsOverride", map[string]any{"width": 400, "height": 300, "deviceScaleFactor": 2, "mobile": false})
	lm := c.call(sid, "Page.getLayoutMetrics", nil)
	if v := lm["cssLayoutViewport"].(map[string]any); v["clientWidth"] != float64(400) || v["clientHeight"] != float64(300) {
		t.Fatalf("layout metrics: %v", lm)
	}
	if v := lm["contentSize"].(map[string]any); v["width"] != float64(800) {
		t.Fatalf("content size: %v", lm)
	}
	shot := c.call(sid, "Page.captureScreenshot", map[string]any{"format": "png"})
	pngData, err := base64.StdEncoding.DecodeString(shot["data"].(string))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(pngData))
	if err != nil || cfg.Width != 800 || cfg.Height != 600 {
		t.Fatalf("screenshot: %v %+v", err, cfg)
	}
	shot = c.call(sid, "Page.captureScreenshot", map[string]any{"format": "jpeg", "quality": 50,
		"clip": map[string]any{"x": 0, "y": 0, "width": 100, "height": 50, "scale": 1}})
	jpg, _ := base64.StdEncoding.DecodeString(shot["data"].(string))
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(jpg)); err != nil || cfg.Width != 200 || cfg.Height != 100 {
		t.Fatalf("clip screenshot: %v %+v", err, cfg)
	}
	ev = c.call(sid, "Runtime.evaluate", map[string]any{"expression": "devicePixelRatio", "returnByValue": true})
	if v := ev["result"].(map[string]any)["value"]; v != float64(2) {
		t.Fatalf("devicePixelRatio: %v", ev)
	}
	c.call(sid, "Emulation.clearDeviceMetricsOverride", nil)

	// prefers-color-scheme (Playwright's emulateMedia, Puppeteer's
	// emulateMediaFeatures): unlisted features go back to the default
	scheme := func() any {
		ev := c.call(sid, "Runtime.evaluate", map[string]any{"returnByValue": true,
			"expression": `matchMedia('(prefers-color-scheme: dark)').matches`})
		return ev["result"].(map[string]any)["value"]
	}
	c.call(sid, "Emulation.setEmulatedMedia", map[string]any{"media": "", "features": []any{
		map[string]any{"name": "prefers-color-scheme", "value": "dark"}}})
	if v := scheme(); v != true {
		t.Fatalf("prefers-color-scheme dark: %v", v)
	}
	c.call(sid, "Emulation.setEmulatedMedia", map[string]any{"features": []any{}})
	if v := scheme(); v != false {
		t.Fatalf("prefers-color-scheme reset: %v", v)
	}

	ax := c.call(sid, "Accessibility.queryAXTree", map[string]any{"nodeId": root, "accessibleName": "Go", "role": "button"})
	if n := ax["nodes"].([]any); len(n) != 1 {
		t.Fatalf("queryAXTree: %v", ax)
	}

	// Unknown methods fail the way clients expect.
	msg := map[string]any{"id": 999, "method": "Nope.nothing", "sessionId": sid}
	c.mu.Lock()
	ch := make(chan map[string]any, 1)
	c.waits[999] = ch
	c.mu.Unlock()
	data, _ := json.Marshal(msg, wire.Encode)
	_ = c.ws.Write(context.Background(), websocket.MessageText, data)
	select {
	case m := <-ch:
		e, _ := m["error"].(map[string]any)
		if e == nil || e["code"] != float64(-32601) || !strings.Contains(e["message"].(string), "wasn't found") {
			t.Fatalf("unknown method reply: %v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no reply to unknown method")
	}

	c.call("", "Target.closeTarget", map[string]any{"targetId": tid})
}

func TestOriginCheck(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	hs := httptest.NewServer(NewServer(b, Options{}))
	defer hs.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	u := strings.Replace(hs.URL, "http://", "ws://", 1) + "/devtools/browser/x"
	_, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://evil.example"}}})
	if err == nil {
		t.Fatal("cross-origin WebSocket accepted")
	}
}

func TestStopLoading(t *testing.T) {
	started, stopped, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-release:
		}
	}))
	defer site.Close()
	defer close(release)
	c, sid := dialPage(t)
	c.call(sid, "Page.enable", nil)
	c.call(sid, "Runtime.evaluate", map[string]any{"expression": fmt.Sprintf("location.href = %q", site.URL)})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no navigation")
	}
	c.waitEvent("Page.frameStartedLoading")
	c.call(sid, "Page.stopLoading", nil)
	c.waitEvent("Page.frameStoppedLoading")
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("request still in progress")
	}
}
