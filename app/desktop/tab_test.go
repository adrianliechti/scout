package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/engine"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestWindow(t *testing.T) {
	const start = `"><script>alert(1)</script>`
	handler, closeWindow := application(start, nil)
	defer closeWindow()
	for path, want := range map[string]string{
		"/": "data-start=", "/scout.js": "new WebSocket(", "/page.js": "putImageData(",
		"/scout.css": "--shell-titlebar-inset-right", "/inspector": "window.devtoolsHost",
	} {
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, httptest.NewRequest("GET", path, nil))
		if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), want) || strings.Contains(resp.Body.String(), start) {
			t.Errorf("unexpected response to %s (%d)", path, resp.Code)
		}
	}
}

func TestTabSocket(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	b := browser.New(browser.Options{})
	defer b.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveTab(&app{ctx: ctx, browser: b}, w, r)
	}))
	defer server.Close()
	_, resp, err := websocket.Dial(ctx, server.URL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://other.example"}}})
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin handshake: response %v, error %v; want HTTP 403", resp, err)
	}

	send := func(c *websocket.Conn, in input) {
		t.Helper()
		if err := wsjson.Write(ctx, c, in); err != nil {
			t.Fatal(err)
		}
	}
	open := func(title string) *websocket.Conn {
		t.Helper()
		c, _, err := websocket.Dial(ctx, server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.CloseNow() })
		c.SetReadLimit(4 << 20)
		html := "<title>" + title + "</title><body style='margin:0;height:1700px'><script>console.log('early')</script>"
		send(c, input{Type: "open", Text: "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(html)),
			Width: 240, Height: 160, Scale: 1})
		return c
	}
	// Read until both the toolbar and a frame describe the requested page.
	wait := func(c *websocket.Conn, title string, height float64) {
		t.Helper()
		for title != "" || height != 0 {
			kind, data, err := c.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if kind == websocket.MessageBinary {
				f, _ := decodeFrame(t, data)
				if f.Height == height && len(f.Updates) > 0 {
					height = 0
				}
				send(c, input{Type: "painted"})
				continue
			}
			var msg struct {
				Type string
				Data struct{ Title string }
			}
			if json.Unmarshal(data, &msg) == nil && msg.Type == "location" && msg.Data.Title == title {
				title = ""
			}
		}
	}
	first := open("One")
	wait(first, "One", 1700)
	send(first, input{Type: "hidden", Hidden: true})
	second := open("Two")
	wait(second, "Two", 1700)
	if len(b.Pages()) != 2 {
		t.Fatal("each tab needs its own page")
	}
	send(first, input{Type: "resize", Width: 300, Height: 200, Scale: 1})
	send(first, input{Type: "hidden"})
	wait(first, "", 1700)
	send(first, input{Type: "connect"})
	send(first, input{Type: "devtools", Text: `{"id":1,"method":"Inspector.enable"}`})
	for {
		kind, data, err := first.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.MessageBinary {
			send(first, input{Type: "painted"})
		} else if bytes.Contains(data, []byte(`"Type":"devtools"`)) && bytes.Contains(data, []byte(`"text":"early"`)) {
			break
		}
	}
	first.CloseNow()
	for len(b.Pages()) != 1 {
		select {
		case <-ctx.Done():
			t.Fatal("closed tab still open")
		case <-time.After(time.Millisecond):
		}
	}
	send(second, input{Type: "home"})
	wait(second, "Scout", 0)
	remaining := b.Pages()[0]
	cancel() // shutting down the host must release even a connected tab
	select {
	case <-remaining.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("window shutdown left a tab open")
	}
}

// The same query in a private tab can offer a web search but must never
// return a page from the profile's history.
func TestTabSuggestions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	h := openHistory("")
	h.Visit("https://example.org/", "Example")
	a := newApp(ctx, browser.New(browser.Options{}), h, nil)
	a.private["1"], a.incognito = true, a.newPrivate()
	defer a.close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveTab(a, w, r)
	}))
	defer server.Close()
	for _, window := range []string{"", "1"} {
		c, _, err := websocket.Dial(ctx, server.URL+"?window="+window, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer c.CloseNow()
		c.SetReadLimit(4 << 20)
		for _, in := range []input{
			{Type: "open", Width: 320, Height: 180, Scale: 1, Hidden: true},
			{Type: "suggest", Seq: 4, Text: "example"},
		} {
			if err := wsjson.Write(ctx, c, in); err != nil {
				t.Fatal(err)
			}
		}
		for {
			kind, data, err := c.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if kind != websocket.MessageText {
				continue
			}
			var msg struct {
				Type string
				Data engine.Suggestions
			}
			if json.Unmarshal(data, &msg) != nil || msg.Type != "suggestions" {
				continue
			}
			d := msg.Data
			if d.Seq != 4 || !d.Search || window == "1" && len(d.Pages) != 0 ||
				window == "" && (len(d.Pages) != 1 || d.Pages[0].URL != "https://example.org/") {
				t.Errorf("window %q: %+v", window, d)
			}
			break
		}
	}
}
