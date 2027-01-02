package browser

import (
	"errors"
	"mime"
	"net/http"
	"net/http/httptrace"
	"net/textproto"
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
	timingResponse
	name, initiator string
	start, end      time.Time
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

// Capture the headers as they arrive. For buffered responses, the
// response event itself waits until the entire body has been read.
type networkTiming struct {
	redirectEnd, interimStart, responseStart time.Time
	redirectTAO                              [][]string // Timing-Allow-Origin at each intermediate response
}

// The HTTP transport can signal the first byte before the status and
// headers are complete. An informational response uses that timestamp
// itself. In that case, fall back to the arrival of the final headers
// when the transport doesn't signal their first byte separately.
type responseTrace struct {
	mu                         sync.Mutex
	first, interim             time.Time
	interimCount, interimBytes int
}

func (t *responseTrace) attach(req *http.Request) *http.Request {
	trace := &httptrace.ClientTrace{
		GotFirstResponseByte: func() {
			t.mu.Lock()
			t.first = time.Now()
			t.mu.Unlock()
		},
		Got1xxResponse: func(_ int, h textproto.MIMEHeader) error {
			t.mu.Lock()
			defer t.mu.Unlock()
			// net/http resets its header limit after each successful
			// callback. Bound the sequence and its aggregate size here.
			t.interimCount++
			for name, values := range h {
				for _, value := range values {
					t.interimBytes += len(name) + len(value) + 4
				}
			}
			if t.interimCount > 100 || t.interimBytes > 10<<20 {
				return errors.New("too many informational response headers")
			}
			if t.interim.IsZero() {
				t.interim = t.first
				if t.interim.IsZero() {
					t.interim = time.Now()
				}
			}
			t.first = time.Time{}
			return nil
		},
	}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
}

func (t *responseTrace) take() (interim, final time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	interim, final = t.interim, t.first
	t.interim, t.first = time.Time{}, time.Time{}
	t.interimCount, t.interimBytes = 0, 0
	if final.IsZero() {
		final = time.Now()
	}
	return interim, final
}

// Timing-Allow-Origin controls network timings. The response's status
// and MIME type separately depend on its visibility to the requester.
// Keep the redirects, since a trip through another origin matters even
// when the final URL is back on the original server.
type timingResponse struct {
	networkTiming
	chain               []string
	cors                bool
	credentials, opaque bool
}

func allowsTiming(origin string, values []string) bool {
	for _, v := range values {
		for item := range strings.SplitSeq(v, ",") {
			item = strings.TrimSpace(item)
			if item == "*" || item == origin {
				return true
			}
		}
	}
	return false
}

// https://fetch.spec.whatwg.org/#concept-tao-check
func (r *resourceTimingRec) access(origin string) (timing, response bool) {
	timing = true
	cross := false
	prev, requestOrigin := origin, origin
	chain := r.chain
	if len(chain) == 0 {
		chain = []string{r.finalURL}
	}
	for i, raw := range chain {
		u, err := url.Parse(raw)
		if err != nil {
			return false, false
		}
		current := documentURLOrigin(u)
		if prev != origin && current != prev {
			requestOrigin = "null"
		}
		prev = current
		same := current == origin && origin != "null"
		cross = cross || !same
		if cross {
			var values []string
			if i == len(chain)-1 {
				values = r.headers.Values("Timing-Allow-Origin")
			} else if i < len(r.redirectTAO) {
				values = r.redirectTAO[i]
			}
			timing = timing && allowsTiming(requestOrigin, values)
		}
	}
	if r.opaque {
		return timing, false
	}
	if !cross {
		return timing, true
	}
	cors := corsState{credentials: r.credentials}
	return timing, r.cors && cors.allowed(r.headers, requestOrigin) == nil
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
				if e.Type != "Document" || e.frameOwnerID == "" || e.frameOwnerID != loader {
					return
				}
				in = e.frameDest
			} else if e.Type == "Image" && e.frameDest != "" {
				in = e.frameDest
			}
			// Resource Timing includes only HTTP(S) fetches. Local data
			// and blob URLs do not create entries, even for frames.
			if in == "" || !(strings.HasPrefix(e.URL, "https:") || strings.HasPrefix(e.URL, "http:")) {
				return
			}
			mu.Lock()
			inflight[e.ID] = &resourceTimingRec{name: e.URL, initiator: in, start: e.Time}
			mu.Unlock()
		case ResponseEvent:
			mu.Lock()
			if r := inflight[e.ID]; r != nil {
				r.status, r.headers, r.finalURL = e.Status, e.Headers, e.URL
				r.timingResponse = e.timing
				if r.responseStart.IsZero() {
					r.responseStart = e.Time
				}
			}
			mu.Unlock()
		case RequestFinishedEvent:
			mu.Lock()
			r := inflight[e.ID]
			if r == nil {
				mu.Unlock()
				return
			}
			delete(inflight, e.ID)
			if e.download {
				mu.Unlock()
				return
			}
			r.end, r.size, r.failed = e.Time, e.Size, e.Err != nil
			rt.done = append(rt.done, r)
			mu.Unlock()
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
	})
	c.onDispose = append(c.onDispose, unsub)
}

// installPerfNatives provides N.takeResourceTimings().
func (c *Context) installPerfNatives(n *js.Object) {
	vm := c.realm()
	c.recordResources()
	rt := c.resources

	rel := c.relativeTime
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
			if r.failed || r.responseStart.IsZero() {
				_ = o.Set("failed", js.Bool(true))
				out = append(out, o)
				continue
			}
			_ = o.Set("responseStart", js.Number(rel(r.responseStart)))
			if !r.interimStart.IsZero() {
				_ = o.Set("interimStart", js.Number(rel(r.interimStart)))
			}
			if !r.redirectEnd.IsZero() {
				_ = o.Set("redirectEnd", js.Number(rel(r.redirectEnd)))
			}
			allowed, visible := r.access(c.origin())
			_ = o.Set("allowed", js.Bool(allowed))
			if visible {
				_ = o.Set("status", js.Int(int64(r.status)))
				_ = o.Set("contentType", js.Str(minimizedMIME(r.headers.Get("Content-Type"))))
				_ = o.Set("contentEncoding", js.Str(strings.ToLower(r.headers.Get("Content-Encoding"))))
			}
			_ = o.Set("bodySize", js.Int(int64(r.size)))
			encoded := int64(r.size) // as the server says, if it is encoded
			if n, err := strconv.ParseInt(r.headers.Get("Content-Length"), 10, 64); err == nil && n > 0 && r.headers.Get("Content-Encoding") != "" {
				encoded = n
			}
			_ = o.Set("encodedSize", js.Int(encoded))
			_ = o.Set("secure", js.Bool(strings.HasPrefix(r.finalURL, "https:")))
			out = append(out, o)
		}
		return toValue(vm, out).Object().Value(), nil
	}))
	_ = n.Set("documentContentType", newFn(vm, "documentContentType", func(*js.Call) (js.Value, error) { return js.Str(c.mimeType), nil }))
}
