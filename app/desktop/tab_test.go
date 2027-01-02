package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/engine"
	"github.com/adrianliechti/scout/internal/settings"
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

// A slow password tool must leave the first window free to paint and
// handle input. Only opening the tab should start the background load.
func TestPasswordStartup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell")
	}
	dir := t.TempDir()
	t.Setenv("SCOUT_PROFILE", dir)
	t.Setenv("PATH", dir+":/bin:/usr/bin")
	s := settings.Default()
	s.Passwords.Provider = "proton"
	if err := s.Write(filepath.Join(dir, "settings.json")); err != nil {
		t.Fatal(err)
	}
	tool := "#!/bin/sh\necho started > \"$SCOUT_PROFILE/started\"\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(dir, "pass-cli"), []byte(tool), 0o755); err != nil {
		t.Fatal(err)
	}
	started := func() bool { _, err := os.Stat(filepath.Join(dir, "started")); return err == nil }
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a, shutdown := application("", nil)
	defer shutdown()
	server := httptest.NewServer(a)
	defer server.Close()
	c, _, err := websocket.Dial(ctx, server.URL+"/tab", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	c.SetReadLimit(4 << 20)
	if started() {
		t.Fatal("password tool started before the first tab")
	}
	if err := wsjson.Write(ctx, c, input{Type: "open", Width: 240, Height: 160, Scale: 1}); err != nil {
		t.Fatal(err)
	}
	for {
		kind, _, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.MessageBinary {
			break
		}
	}
	for !started() {
		select {
		case <-ctx.Done():
			t.Fatal("no password load after the first frame")
		case <-time.After(time.Millisecond):
		}
	}
	loading := a.prefs.passwords.SearchLogins("").Changed
	if loading == nil {
		t.Fatal("expected a pending password load")
	}
	if err := wsjson.Write(ctx, c, input{Type: "suggest", Text: "example"}); err != nil {
		t.Fatal(err)
	}
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(`"Type":"suggestions"`)) {
			break
		}
	}
	settingsRequest(t, a, "/settings", `{"revision":0}`, 204)
	select {
	case <-loading:
	case <-ctx.Done():
		t.Fatal("disabling autofill left the load pending")
	}
}

func TestTabSocket(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	b := browser.New(browser.Options{})
	defer b.Close()
	a := newApp(ctx, b, nil, nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveTab(a, w, r)
	}))
	defer server.Close()
	_, resp, err := websocket.Dial(ctx, server.URL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://other.example"}}})
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin handshake: response %v, error %v; want HTTP 403", resp, err)
	}
	_, resp, err = websocket.Dial(ctx, server.URL+"/?window=gone", nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusGone {
		t.Fatalf("closed window: response %v, error %v; want HTTP 410", resp, err)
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

// A background tab starts hidden even before the window switches tabs.
// The first script must get the same visibility as later ones.
func TestOpenBackgroundTab(t *testing.T) {
	a, shutdown := application("", nil)
	defer shutdown()
	v := a.openTab("", a.browser, nil, input{
		Width: 400, Height: 260, Scale: 1, Hidden: true,
		Text: "data:text/html,<script>window.initial = document.visibilityState</script><title>Ready</title>",
	}, false)
	defer v.close()
	p := windowPage{t, a.browser.Pages()[0]}
	p.wait("the background page", "document.title", "Ready")
	if got := p.eval(`[window.initial, document.visibilityState].join()`); got != "hidden,hidden" {
		t.Errorf("visibility at script time and after load: %s", got)
	}
	input{Type: "hidden", Hidden: false}.apply(v.tab)
	p.wait("the selected tab", "document.visibilityState", "visible")
}

// The same query in a private tab can offer a web search but must never
// return a page from the profile's history.
func TestTabSuggestions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	h := openHistory("")
	h.Visit("https://example.org/", "Example")
	a := newApp(ctx, browser.New(browser.Options{}), h, nil)
	defer a.close()
	var opened windowLog
	a.open = opened.open
	if err := a.newWindow("", true); err != nil {
		t.Fatal(err)
	}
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
