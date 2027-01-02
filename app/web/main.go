//go:build js && wasm

// Command web is Scout in a web page: compiled to WebAssembly, it loads,
// runs and paints pages in a web worker of the page (web/worker.js). The
// page (web/app.js) shows them with the desktop app's page.js, and talks to
// the worker as the desktop app's window talks to its tabs over their
// socket: it posts page.js's input as JSON, and gets back the compositor's
// frames as ArrayBuffers (engine.EncodeFrame) and other events as JSON.
//
// The worker posts "ready" with the search provider once it listens. The
// first message to it is an open input, with the viewport, the address to
// open (Text) and the proxy to fetch through (see package proxy).
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"slices"
	"sync"
	"syscall/js"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/adrianliechti/scout/internal/engine"
	"github.com/adrianliechti/scout/internal/providers/search"
)

func main() {
	v := &view{wake: make(chan struct{}, 1), painted: make(chan struct{}, 1)}
	v.painted <- struct{}{}
	js.Global().Set("onmessage", js.FuncOf(func(_ js.Value, args []js.Value) any {
		v.receive(args[0].Get("data"))
		return nil
	}))
	v.post("ready", struct{ Search string }{search.Default().Name})
	v.run()
}

// newBrowser is a browser that fetches through proxy, with an HTTP cache
// in memory, the host's time zone and languages, and what it tells of the
// computer.
func newBrowser(proxy string) *browser.Browser {
	opts := browser.Options{
		Transport:  &fetchTransport{proxy: proxy},
		Cache:      browser.MemoryCache(),
		CacheSize:  64 << 20,
		LoadImages: true, LoadFonts: true,
		ScriptTimeout: 2 * time.Minute, // (the user can close the tab)
	}
	zone := js.Global().Get("Intl").Get("DateTimeFormat").New().Call("resolvedOptions").Get("timeZone")
	if zone.Type() == js.TypeString && browser.CheckTimeZone(zone.String()) == nil {
		opts.TimeZone = zone.String()
	}
	langs := js.Global().Get("navigator").Get("languages")
	for i := range langs.Length() {
		opts.Languages = append(opts.Languages, langs.Index(i).String())
	}
	opts.Device = &browser.Device{Cores: jsInt(js.Global().Get("navigator").Get("hardwareConcurrency"))}
	if gib := jsInt(js.Global().Get("navigator").Get("deviceMemory")); gib > 0 { // (Chrome's)
		opts.Device.Memory = int64(gib) << 30
	}
	return browser.New(opts)
}

// jsInt is a number's integer part, 0 for other values.
func jsInt(v js.Value) int {
	if v.Type() != js.TypeNumber {
		return 0
	}
	return v.Int()
}

// view shows the tab in the page: it is the engine's View.
type view struct {
	mu    sync.Mutex
	queue []input       // input for the tab, in order
	wake  chan struct{} // there is input
	// painted holds a token while the page may take a frame: it applied
	// the last one (canvas frames are deltas, as on the desktop)
	painted chan struct{}
	visit   int64
	visits  []engine.Suggestion // this page's recent history, in memory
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
	v.enqueue(in)
}

func (v *view) enqueue(in input) {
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
				t = engine.NewTabFrom(newBrowser(in.Proxy), v, in.Window, in.Width, in.Height, in.Scale, in.Dark,
					browser.WindowOpenEvent{URL: in.Text, Background: in.Hidden})
				continue
			}
			switch {
			case in.popup != nil:
				t.OpenHere(*in.popup)
			case in.Type == "suggest":
				v.post("suggestions", v.suggest(in))
			default:
				in.apply(t)
			}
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

// The web app has a single tab. Only the latest visit can receive a
// title or icon update from the engine.
func (v *view) Visit(url, title string) int64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.visit++
	if len(v.visits) == 256 {
		v.visits = slices.Delete(v.visits, 0, 1)
	}
	v.visits = append(v.visits, engine.Suggestion{URL: url, Title: title})
	return v.visit
}

func (v *view) Retitle(id int64, title string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.visit == id {
		v.visits[len(v.visits)-1].Title = title
	}
}

func (v *view) Favicon(id int64, icon *image.RGBA) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.visit == id {
		v.visits[len(v.visits)-1].Icon = iconURL(icon)
	}
}

func (v *view) suggest(in input) engine.Suggestions {
	v.mu.Lock()
	defer v.mu.Unlock()
	return engine.Suggest(in.Seq, in.Text, func(yield func(engine.Suggestion) bool) {
		for _, page := range slices.Backward(v.visits) {
			if !yield(page) {
				break
			}
		}
	})
}

func iconURL(icon *image.RGBA) string {
	if icon != nil {
		var buf bytes.Buffer
		if png.Encode(&buf, icon) == nil {
			return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
		}
	}
	return ""
}

func (v *view) ShowLocation(loc engine.Location) {
	v.post("location", struct {
		URL, Title, Icon       string
		Back, Forward, Loading bool
	}{loc.URL, loc.Title, iconURL(loc.Icon), loc.CanGoBack, loc.CanGoForward, loc.Loading})
}

func (v *view) ShowHover(cursor, link string) {
	v.post("hover", struct{ Cursor, Link string }{cursor, link})
}

// OpenTab opens the window in the tab: there are no others.
func (v *view) OpenTab(w browser.WindowOpenEvent) { v.enqueue(input{popup: &w}) }

// SetClipboard has the page write the text: the worker has no clipboard.
func (v *view) SetClipboard(item browser.ClipboardItem) error {
	text, ok := item["text/plain"]
	if !ok {
		return errors.New("web clipboard requires plain text")
	}
	v.post("clipboard", struct{ Text string }{string(text)})
	return nil
}

// The page has no context menu nor web inspector (yet).
func (v *view) ShowContextMenu(engine.ContextMenu) {}
func (v *view) DevToolsMessages([]byte)            {}
func (v *view) ShowHighlight(*devtools.Highlight)  {}
func (v *view) ShowInspectMode(bool)               {}
