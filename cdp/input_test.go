package cdp

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/wire"
)

// TestInterceptDrags drags a link as Playwright does: the press and the
// moves start the drag, which the client gets and goes on with itself.
func TestInterceptDrags(t *testing.T) {
	c, session := dialPage(t)
	c.call(session, "Page.enable", nil)
	c.call(session, "Input.setInterceptDrags", map[string]any{"enabled": true})
	c.call(session, "Runtime.evaluate", map[string]any{"expression": `document.body.innerHTML = '<style>body{margin:0}a,div{display:block;height:40px}</style><a href="https://example.com/x">link</a><div id=d>here</div>';
		window.log = []; for (const t of ['dragstart', 'dragenter', 'dragover', 'drop', 'dragend', 'mouseup']) addEventListener(t, (e) => { log.push(t + '@' + (e.target.id || e.target.nodeName)); if (t !== 'dragstart') e.preventDefault(); if (t === 'drop') log.push(e.dataTransfer.getData('text/uri-list')); })`})
	mouse := func(typ string, x, y, buttons int) {
		t.Helper()
		c.call(session, "Input.dispatchMouseEvent", map[string]any{"type": typ, "x": x, "y": y, "button": "left", "buttons": buttons, "clickCount": 1})
	}
	mouse("mousePressed", 10, 20, 1)
	mouse("mouseMoved", 30, 30, 1)
	data, _ := c.waitEvent("Input.dragIntercepted")["data"].(map[string]any)
	items, _ := data["items"].([]any)
	if len(items) == 0 || items[0].(map[string]any)["mimeType"] != "text/uri-list" || items[0].(map[string]any)["data"] != "https://example.com/x" {
		t.Fatalf("drag data %v", data)
	}
	for _, typ := range []string{"dragEnter", "dragOver", "drop"} {
		c.call(session, "Input.dispatchDragEvent", map[string]any{"type": typ, "x": 10, "y": 60, "data": data})
	}
	mouse("mouseReleased", 10, 60, 0)
	res := c.call(session, "Runtime.evaluate", map[string]any{"expression": "log.join(' ')"})
	got := res["result"].(map[string]any)["value"]
	if want := "dragstart@A dragenter@d dragover@d dragover@d drop@d https://example.com/x dragend@A mouseup@d"; got != want {
		t.Errorf("events %q, want %q", got, want)
	}
}

// dialPage connects to a new server's page.
func dialPage(t *testing.T) (*client, string) {
	t.Helper()
	b := browser.New(browser.Options{})
	t.Cleanup(func() { b.Close() })
	hs := httptest.NewServer(NewServer(b, Options{}))
	t.Cleanup(hs.Close)
	resp, err := http.Get(hs.URL + "/json/version")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var ver map[string]string
	if err := json.UnmarshalRead(resp.Body, &ver, wire.Decode); err != nil {
		t.Fatal(err)
	}
	c := dial(t, ver["webSocketDebuggerUrl"])
	t.Cleanup(func() { c.ws.CloseNow() })
	tid := c.call("", "Target.createTarget", map[string]any{"url": "about:blank"})["targetId"].(string)
	return c, c.call("", "Target.attachToTarget", map[string]any{"targetId": tid, "flatten": true})["sessionId"].(string)
}

// Pages can tell that a client drives the browser.
func TestAutomated(t *testing.T) {
	c, sid := dialPage(t)
	res := c.call(sid, "Runtime.evaluate", map[string]any{"expression": "navigator.webdriver", "returnByValue": true})
	if v := res["result"].(map[string]any)["value"]; v != true {
		t.Errorf("navigator.webdriver = %v", v)
	}
}
