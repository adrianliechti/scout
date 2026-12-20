//go:build js && wasm

// Command web is Scout in a web page: compiled to WebAssembly, it loads,
// runs and paints pages in a web worker of the page (web/worker.js). The
// page (web/app.js) shows them with the desktop app's page.js, and talks to
// the worker as the desktop app's window talks to its tabs over their
// socket: it posts page.js's input as JSON, and gets back the compositor's
// frames as ArrayBuffers (engine.EncodeFrame) and other events as JSON.
//
// The worker posts {"Type":"ready"} once it listens. The first message to
// it is an open input, with the viewport, the address to open (Text) and
// the proxy to fetch through (see package proxy).
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"sync"
	"syscall/js"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/adrianliechti/scout/internal/engine"
)

func main() {
	v := &view{wake: make(chan struct{}, 1), painted: make(chan struct{}, 1)}
	v.painted <- struct{}{}
	js.Global().Set("onmessage", js.FuncOf(func(_ js.Value, args []js.Value) any {
		v.receive(args[0].Get("data"))
		return nil
	}))
	v.post("ready", nil)
	v.run()
}

// newBrowser is a browser that fetches through proxy, with an HTTP cache
// in memory, the host's time zone and languages.
func newBrowser(proxy string) *browser.Browser {
	opts := browser.Options{
		Transport: &fetchTransport{proxy: proxy},
		Cache:     browser.MemoryCache(),
		CacheSize: 64 << 20,
	}
	zone := js.Global().Get("Intl").Get("DateTimeFormat").New().Call("resolvedOptions").Get("timeZone")
	if zone.Type() == js.TypeString && browser.CheckTimeZone(zone.String()) == nil {
		opts.TimeZone = zone.String()
	}
	langs := js.Global().Get("navigator").Get("languages")
	for i := range langs.Length() {
		opts.Languages = append(opts.Languages, langs.Index(i).String())
	}
	return browser.New(opts)
}

// view shows the tab in the page: it is the engine's View.
type view struct {
	mu    sync.Mutex
	queue []input       // input for the tab, in order
	wake  chan struct{} // there is input
	// painted holds a token while the page may take a frame: it applied
	// the last one (canvas frames are deltas, as on the desktop)
	painted chan struct{}
}

// receive queues a message of the page for run. It must not block: it
// runs on the worker's event loop.
func (v *view) receive(data js.Value) {
	var in input
	if data.Type() != js.TypeString || json.Unmarshal([]byte(data.String()), &in) != nil {
		return
	}
	if in.Type == "painted" {
		signal(v.painted)
		return
	}
	v.mu.Lock()
	v.queue = append(v.queue, in)
	v.mu.Unlock()
	signal(v.wake)
}

// run opens the tab with the first message and gives it the input of the
// others. The tab's methods never block.
func (v *view) run() {
	var t *engine.Tab
	for range v.wake {
		v.mu.Lock()
		queue := v.queue
		v.queue = nil
		v.mu.Unlock()
		for _, in := range queue {
			if t == nil {
				if in.Type != "open" || !in.validSize() {
					continue
				}
				t = engine.NewTab(newBrowser(in.Proxy), v, in.Width, in.Height, in.Scale, in.Dark, in.Text)
				t.SetHidden(in.Hidden)
				continue
			}
			in.apply(t)
		}
	}
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// post posts an event to the page: {"Type": kind, "Data": data}.
func (v *view) post(kind string, data any) {
	msg, err := json.Marshal(struct {
		Type string
		Data any
	}{kind, data})
	if err == nil {
		js.Global().Call("postMessage", string(msg))
	}
}

// ShowFrame posts a frame once the page has applied the last, handing it
// the frame's buffer.
func (v *view) ShowFrame(f browser.CompositorFrame, s engine.ScrollState) {
	<-v.painted
	packet, err := engine.EncodeFrame(f, s, false)
	if err != nil {
		signal(v.painted)
		return
	}
	data := jsUint8Array.New(len(packet))
	js.CopyBytesToJS(data, packet)
	buf := data.Get("buffer")
	js.Global().Call("postMessage", buf, []any{buf})
}

func (v *view) ShowLocation(loc engine.Location) {
	var icon string
	if loc.Icon != nil {
		var buf bytes.Buffer
		if png.Encode(&buf, loc.Icon) == nil {
			icon = "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
		}
	}
	v.post("location", struct {
		URL, Title, Icon       string
		Back, Forward, Loading bool
	}{loc.URL, loc.Title, icon, loc.CanGoBack, loc.CanGoForward, loc.Loading})
}

func (v *view) ShowHover(cursor, link string) {
	v.post("hover", struct{ Cursor, Link string }{cursor, link})
}

// OpenTab asks for a new tab: the page has one, which opens the URL.
func (v *view) OpenTab(url string) { v.post("open", struct{ URL string }{url}) }

// SetClipboard has the page write the text: the worker has no clipboard.
func (v *view) SetClipboard(item browser.ClipboardItem) {
	if text, ok := item["text/plain"]; ok {
		v.post("clipboard", struct{ Text string }{string(text)})
	}
}

// The page has no context menu nor web inspector (yet).
func (v *view) ShowContextMenu(engine.ContextMenu) {}
func (v *view) DevToolsMessages([]byte)            {}
func (v *view) ShowHighlight(*devtools.Highlight)  {}
func (v *view) ShowInspectMode(bool)               {}
