package browser

import (
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/js"
)

// Resource Timing: the requests a document makes (scripts, fetch, XHR,
// beacons) are recorded from the page's network events and handed to
// perf.js, which turns them into PerformanceResourceTiming entries.

type resourceTimingRec struct {
	name, initiator string
	start, resp     time.Time
	end             time.Time
	status          int
	headers         http.Header
	finalURL        string
	size            int
	failed          bool
}

func resourceInitiator(typ string) string {
	switch typ {
	case "Script":
		return "script"
	case "Fetch":
		return "fetch"
	case "XHR":
		return "xmlhttprequest"
	case "Ping":
		return "beacon"
	case "Stylesheet", "Prefetch":
		return "link"
	case "Font":
		return "css"
	case "Image":
		return "img"
	}
	return ""
}

// minimizedMIME implements "minimize a supported MIME type" (MIME Sniffing).
func minimizedMIME(ct string) string {
	if ct == "" {
		return ""
	}
	essence, _, err := mime.ParseMediaType(ct)
	if err != nil {
		essence = strings.ToLower(strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))
	}
	switch essence {
	case "application/ecmascript", "application/javascript", "application/x-ecmascript", "application/x-javascript",
		"text/ecmascript", "text/javascript", "text/javascript1.0", "text/javascript1.1", "text/javascript1.2",
		"text/javascript1.3", "text/javascript1.4", "text/javascript1.5", "text/jscript", "text/livescript",
		"text/x-ecmascript", "text/x-javascript":
		return "text/javascript"
	case "application/json", "text/json":
		return "application/json"
	case "image/svg+xml":
		return essence
	case "text/xml", "application/xml":
		return "application/xml"
	}
	if strings.HasSuffix(essence, "+json") {
		return "application/json"
	}
	if strings.HasSuffix(essence, "+xml") {
		return "application/xml"
	}
	return essence
}

func timingAllowed(page *url.URL, final string, h http.Header) bool {
	u, err := url.Parse(final)
	if err != nil {
		return false
	}
	origin := urlOrigin(page)
	if urlOrigin(u) == origin {
		return true
	}
	for _, v := range h.Values("Timing-Allow-Origin") {
		for _, item := range strings.Split(v, ",") {
			item = strings.TrimSpace(item)
			if item == "*" || item == origin {
				return true
			}
		}
	}
	return false
}

// resourceTimings are the finished requests of a document that perf.js has
// not taken yet.
type resourceTimings struct {
	mu   sync.Mutex
	done []*resourceTimingRec
}

// recordResources records c's requests for its resource timing entries. It
// calls N.resourceTimingsReady() (set by perf.js) from a task when new ones
// are available.
func (c *Context) recordResources() {
	if c.resources != nil {
		return
	}
	rt := &resourceTimings{}
	c.resources = rt
	p := c.page
	loader := c.loaderID
	mu := &rt.mu
	inflight := map[string]*resourceTimingRec{}
	unsub := p.Subscribe(func(ev Event) {
		switch e := ev.(type) {
		case RequestEvent:
			in := resourceInitiator(e.Type)
			if e.LoaderID != loader {
				// A nested frame's document fetch (perf_nav.go).
				if o, ok := frameLoadOwners.Load(e.LoaderID); ok && o == c && e.Type == "Document" {
					in = "iframe"
				} else {
					return
				}
			}
			if in == "" {
				return
			}
			mu.Lock()
			inflight[e.ID] = &resourceTimingRec{name: e.URL, initiator: in, start: e.Time}
			mu.Unlock()
		case ResponseEvent:
			mu.Lock()
			if r := inflight[e.ID]; r != nil {
				r.resp, r.status, r.headers, r.finalURL = e.Time, e.Status, e.Headers, e.URL
			}
			mu.Unlock()
		case RequestFinishedEvent:
			mu.Lock()
			r := inflight[e.ID]
			if r != nil {
				delete(inflight, e.ID)
				r.end, r.size, r.failed = e.Time, e.Size, e.Err != nil
				rt.done = append(rt.done, r)
			}
			mu.Unlock()
			if r != nil {
				c.post(func() {
					if c.disposed || c.nativeIfMade == nil {
						return
					}
					if fn, ok := assertFunction(jsGet(c.nativeIfMade, "resourceTimingsReady")); ok {
						if _, err := fn(js.Undefined); err != nil {
							c.reportException(err)
						}
					}
				})
			}
		}
	})
	c.onDispose = append(c.onDispose, unsub)
}

// installPerfNatives provides N.takeResourceTimings().
func (c *Context) installPerfNatives(n *js.Object) {
	vm := c.realm()
	c.recordResources()
	rt := c.resources

	rel := func(t time.Time) float64 {
		if t.IsZero() {
			return 0
		}
		d := float64(t.Sub(c.timeOrigin).Microseconds()/100) / 10 // coarsened like now()
		if d < 0 {
			return 0
		}
		return d
	}
	_ = n.Set("takeResourceTimings", newFn(vm, "takeResourceTimings", func(*js.Call) (js.Value, error) {
		rt.mu.Lock()
		list := rt.done
		rt.done = nil
		rt.mu.Unlock()
		out := make([]any, 0, len(list))
		for _, r := range list {
			o := vm.NewObject()
			_ = o.Set("name", js.Str(r.name))
			_ = o.Set("initiatorType", js.Str(r.initiator))
			_ = o.Set("startTime", js.Number(rel(r.start)))
			_ = o.Set("responseEnd", js.Number(rel(r.end)))
			if r.failed || r.resp.IsZero() {
				_ = o.Set("failed", js.Bool(true))
				out = append(out, o)
				continue
			}
			_ = o.Set("responseStart", js.Number(rel(r.resp)))
			_ = o.Set("redirected", js.Bool(r.finalURL != "" && r.finalURL != r.name))
			_ = o.Set("allowed", js.Bool(timingAllowed(c.url, r.finalURL, r.headers)))
			_ = o.Set("status", js.Int(int64(r.status)))
			_ = o.Set("contentType", js.Str(minimizedMIME(r.headers.Get("Content-Type"))))
			_ = o.Set("contentEncoding", js.Str(strings.ToLower(r.headers.Get("Content-Encoding"))))
			hdr := len("HTTP/1.1 200 OK\r\n\r\n")
			for k, vs := range r.headers {
				for _, v := range vs {
					hdr += len(k) + len(v) + 4
				}
			}
			_ = o.Set("headerSize", js.Int(int64(hdr)))
			_ = o.Set("bodySize", js.Int(int64(r.size)))
			encoded := int64(r.size) // as the server says, if it is encoded
			if n, err := strconv.ParseInt(r.headers.Get("Content-Length"), 10, 64); err == nil && n > 0 && r.headers.Get("Content-Encoding") != "" {
				encoded = n
			}
			_ = o.Set("encodedSize", js.Int(encoded))
			_ = o.Set("secure", js.Bool(strings.HasPrefix(r.name, "https:")))
			out = append(out, o)
		}
		return toValue(vm, out).Object().Value(), nil
	}))
	_ = n.Set("documentContentType", newFn(vm, "documentContentType", func(*js.Call) (js.Value, error) { return js.Str(c.mimeType), nil }))
}
