package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// TestSandboxedPopup: the window's page gets the sandbox of a popup with its
// URL, and the tab that it opens with it is sandboxed.
func TestSandboxedPopup(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(sandboxSite))
	defer site.Close()
	handler, shutdown := application("", nil)
	defer shutdown()
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	// open opens a tab, which shows until its messages of a kind are done.
	open := func(msg map[string]any, kind string, done func(data json.RawMessage) bool) {
		t.Helper()
		conn, _, err := websocket.Dial(ctx, server.URL+"/tab", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		conn.SetReadLimit(4 << 20)
		msg["Type"], msg["Width"], msg["Height"], msg["Scale"] = "open", 240, 200, 1
		if err := wsjson.Write(ctx, conn, msg); err != nil {
			t.Fatal(err)
		}
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				t.Fatalf("waiting for %s: %v", kind, err)
			}
			if typ == websocket.MessageBinary {
				if err := wsjson.Write(ctx, conn, input{Type: "painted"}); err != nil {
					t.Fatal(err)
				}
				continue
			}
			var got struct {
				Type string
				Data json.RawMessage
			}
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if got.Type == kind && done(got.Data) {
				return
			}
		}
	}
	var popup struct{ URL, Origin, Sandbox string }
	open(map[string]any{"Text": site.URL}, "open", func(data json.RawMessage) bool {
		return json.Unmarshal(data, &popup) == nil
	})
	if popup.URL != site.URL+"/popup" || popup.Origin != "null" || popup.Sandbox != "sandbox allow-popups allow-scripts" {
		t.Fatalf("%+v", popup)
	}
	for sandbox, origin := range map[string]string{popup.Sandbox: "null", "": site.URL} {
		open(map[string]any{"Text": popup.URL, "Origin": popup.Origin, "Sandbox": sandbox}, "location", func(data json.RawMessage) bool {
			var loc struct{ Title string }
			_ = json.Unmarshal(data, &loc)
			if strings.HasPrefix(loc.Title, "/popup of ") && loc.Title != "/popup of "+origin {
				t.Errorf("sandbox %q: %s, want %s", sandbox, loc.Title, origin)
			}
			return strings.HasPrefix(loc.Title, "/popup of ")
		})
	}
}

// sandboxSite serves pages that say what their origin is, "null" in a
// sandbox. A sandboxed frame of the first one opens /popup.
func sandboxSite(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	page := "<title>.</title><script>document.title = location.pathname + ' of ' + self.origin</script>"
	if r.URL.Path == "/" {
		page += `<iframe sandbox="allow-scripts allow-popups" srcdoc="<script>open('/popup')</script>"></iframe>`
	}
	_, _ = io.WriteString(w, page)
}
