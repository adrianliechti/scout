package browser

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/js"
	"golang.org/x/net/publicsuffix"
)

// The network primitive behind fetch(), XMLHttpRequest and EventSource:
//
//	N.request(spec[, callback[, onHead, onData]]) -> result (sync) or request id (async)
//	N.requestAbort(id)
//	N.requestStream(spec, onResponse, onChunk, onEnd) -> request id
//
// spec: {method, url, headers: [[name, value]...], body, type, redirect,
// credentials, referrer, referrerPolicy, timeout}. A result is {status, statusText, url, urlList,
// redirected, headers: [[lowercase name, value]...], body: ArrayBuffer,
// bodyError} or {error: "network" | "timeout" | "abort", message}.
//
// With onHead and onData, a response that takes its time is given as it
// arrives: onHead(result without its body), onData(ArrayBuffer) for each
// part, and at the end callback(null), or callback(error result).

// A Request or XMLHttpRequest keeps its own resolved Blob URL, including
// across cloning. Keep the native reference on a private JS object so it
// is collected with the last request that uses it.
type requestBlob struct {
	url   string
	entry *blobEntry
}

type netRequests struct {
	blobs    js.ObjectMap[requestBlob]
	seq      int
	inflight map[int]context.CancelFunc
	onStop   map[int]func() // window.stop(): ends a request as aborted (navigation.go)
}

// Fetch limits the combined body size of outstanding keepalive requests
// in a fetch group to 64 KiB. Account on the owning event loop.
func (c *Context) reserveKeepalive(size int) bool {
	if size > (64<<10)-c.keepaliveBytes {
		return false
	}
	c.keepaliveBytes += size
	return true
}

// redirectChain lists the URLs a response went through, first to last.
func redirectChain(resp *http.Response) []string {
	var out []string
	for r := resp.Request; r != nil; {
		out = append(out, r.URL.String())
		if r.Response == nil {
			break
		}
		r = r.Response.Request
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// secCHUA derives a Sec-CH-UA brand list from a User-Agent string.
func secCHUA(ua string) string {
	major := func(v string) string {
		if i := strings.IndexAny(v, ". "); i > 0 {
			return v[:i]
		}
		return v
	}
	if i := strings.Index(ua, "Chrome/"); i >= 0 && strings.HasPrefix(ua, "Mozilla/") {
		v := major(ua[i+len("Chrome/"):])
		return `"Chromium";v="` + v + `", "Not_A Brand";v="24"`
	}
	tok := strings.Fields(ua)
	if len(tok) == 0 {
		return ""
	}
	name, ver, ok := strings.Cut(tok[0], "/")
	if !ok || name == "Mozilla" {
		return ""
	}
	return `"` + name + `";v="` + major(ver) + `"`
}

// decodeBody undoes a Content-Encoding the transport left in place,
// unless the loader did; true when it cannot be decoded.
func decodeBody(res *resourceResponse) ([]byte, bool) {
	if res.decoded {
		return res.body, false
	}
	b, err := decodeContent(res.headers.Get("Content-Encoding"), res.body)
	return b, err != nil
}

func (c *Context) requestResult(res *resourceResponse, err error) js.Value {
	vm := c.realm()
	o := vm.NewObject()
	if err != nil {
		kind := "network"
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			kind = "timeout"
		case errors.Is(err, context.Canceled):
			kind = "abort"
		}
		_ = o.Set("error", js.Str(kind))
		_ = o.Set("message", js.Str(err.Error()))
		return o.Value()
	}
	body, bodyErr := decodeBody(res)
	if res.url.Scheme == "blob" {
		// A mutable ArrayBuffer cannot share the URL store's bytes.
		body = slices.Clone(body)
	}
	_ = o.Set("status", js.Int(int64(res.status)))
	_ = o.Set("statusText", js.Str(headerByteString(res.statusText)))
	_ = o.Set("url", js.Str(res.url.String()))
	_ = o.Set("redirected", js.Bool(res.redirected))
	_ = o.Set("workerType", js.Str(res.workerType))
	list := res.urlList
	if len(list) == 0 {
		list = []string{res.url.String()}
	}
	items := make([]any, len(list))
	for i, u := range list {
		items[i] = u
	}
	_ = o.Set("urlList", toValue(vm, items).Object().Value())
	_ = o.Set("headers", c.headerPairs(res.headers))
	_ = o.Set("body", toValue(vm, vm.NewArrayBuffer(body)))
	_ = o.Set("bodyError", js.Bool(bodyErr))
	return o.Value()
}

// Headers uses Web IDL ByteString. Preserve each byte, including bytes
// which together would be valid UTF-8, as one JS code unit and vice versa.
func headerByteString(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			var out strings.Builder
			out.WriteString(s[:i])
			for ; i < len(s); i++ {
				out.WriteRune(rune(s[i]))
			}
			return out.String()
		}
	}
	return s
}

func headerBytes(s string) string {
	for i, r := range s {
		if r >= 0x80 {
			out := make([]byte, 0, len(s))
			out = append(out, s[:i]...)
			for _, v := range s[i:] {
				if v > 255 {
					return s // browser-generated UTF-8
				}
				out = append(out, byte(v))
			}
			return string(out)
		}
	}
	return s
}

func (c *Context) headerPairs(h http.Header) js.Value {
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var pairs []any
	for _, k := range keys {
		for _, v := range h[k] {
			pairs = append(pairs, c.realm().NewArray(js.Str(strings.ToLower(k)), js.Str(headerByteString(v))))
		}
	}
	return toValue(c.realm(), pairs).Object().Value()
}

// buildRequest turns a JS request spec into a resourceRequest.
func (c *Context) buildRequest(spec *js.Object, reqs *netRequests) (resourceRequest, time.Duration) {
	str := func(k, def string) string {
		v := jsGet(spec, k)
		if isNullish(v) {
			return def
		}
		return toStr(v)
	}
	u, err := url.Parse(str("url", ""))
	if err != nil || !u.IsAbs() {
		c.throwType("Failed to fetch: invalid URL")
	}
	u = c.page.b.hsts.upgrade(c.upgraded(u)) // what follows compares its origin
	typ := str("type", "Fetch")
	headers := http.Header{}
	var names []string
	if arr, ok := asObj(jsGet(spec, "headers")); ok {
		var pairs [][]string
		_ = exportTo(arr.Value(), &pairs)
		for _, p := range pairs {
			if len(p) == 2 {
				value := p[1]
				if typ != "EventSource" { // Last-Event-ID is UTF-8
					value = headerBytes(value)
				}
				headers.Add(p[0], value)
				names = append(names, strings.ToLower(p[0]))
			}
		}
	}
	// The browser's own User-Agent and client hints win over authored ones.
	headers.Del("User-Agent")
	names = slices.DeleteFunc(names, func(n string) bool { return n == "user-agent" })
	if headers.Values("Accept") == nil {
		headers.Set("Accept", "*/*")
	}
	if u.Scheme == "http" || u.Scheme == "https" {
		if ch := secCHUA(c.page.userAgentProducts()); ch != "" {
			headers.Set("Sec-Ch-Ua", ch)
		}
	}
	var body []byte
	if b := jsGet(spec, "body"); !isNullish(b) {
		body = bytesOf(b)
	}
	origin := c.origin()
	creds := str("credentials", "same-origin")
	policy := str("referrerPolicy", "")
	if policy == "" {
		policy = c.referrerPolicy()
	}
	var source *url.URL
	switch ref := str("referrer", "about:client"); ref {
	case "about:client":
		source = c.referrerSource()
	case "":
		// An explicitly empty referrer suppresses the header on every hop.
	default:
		// Request has already resolved and checked this URL.
		u, _ := url.Parse(ref)
		source = referrerURL(u)
	}
	mode := str("mode", "cors")
	streamUpload := jsGet(spec, "streaming").Truthy()
	var cors *corsState
	if mode == "cors" {
		cors = &corsState{origin: origin, partition: c.preflightPartition(), credentials: creds == "include", names: names, force: streamUpload || jsGet(spec, "preflight").Truthy()}
		if typ == "EventSource" {
			cors.names = nil // (its headers are the browser's own)
		}
	}
	request := resourceRequest{
		url: u, method: str("method", "GET"), headers: headers, body: body,
		typ: typ, streamUpload: streamUpload, loaderID: c.loaderID, client: c, initiator: c.siteURL(), dest: "empty",
		origin: origin, referrer: referrerFor(policy, source, u), referrerPolicy: policy,
		// Fetches from a service worker bypass interception, even when
		// fetch(event.request) preserves the original "navigate" mode.
		noWorker: c.worker != nil && c.worker.service != nil,
		noCookie: creds == "omit",
		redirect: str("redirect", "follow"), cors: cors, mode: mode,
		cache: strings.TrimPrefix(str("cache", "default"), "default"),
	}
	// Bind the controller before handing the request to a network
	// goroutine. A later Clear-Site-Data must fail a pending fetch,
	// even if it is still waiting in a request filter.
	if !request.noWorker {
		request.controller = c.page.b.swControllerOf(c)
		request.noWorker = request.controller == nil
	}
	if creds == "same-origin" {
		request.sameOriginCookies(origin)
	}
	if a := jsGet(spec, "asker"); !isNullish(a) { // a service worker's fetch of a page's navigation
		request.site = &cookieSite{top: true, asker: toStr(a)}
	}
	if u.Scheme == "blob" && request.method == http.MethodGet {
		if ref := jsGet(spec, "blob"); ref.IsUndefined() {
			c.bindBlob(&request)
		} else if b := reqs.blobs.Get(ref.Object()); b.entry != nil && b.url == u.String() && b.entry.originKey == c.originKey() {
			request.blob = b.entry
		}
	}
	timeout := c.page.b.opts.NavigationTimeout
	if t := jsGet(spec, "timeout"); !isNullish(t) && toInt(t) > 0 {
		timeout = time.Duration(toInt(t)) * time.Millisecond
	}
	return request, timeout
}

// setFetchOrigin adds the network Origin header after service worker
// interception. On every redirect net/http starts from the original
// headers, but Fetch uses the current method, origin and referrer policy.
func (p *Page) setFetchOrigin(r *resourceRequest, h http.Header) {
	origin, policy := r.origin, r.referrerPolicy
	apply := func(h http.Header, u *url.URL, method string) {
		if origin == "" || u.Scheme != "http" && u.Scheme != "https" {
			return
		}
		if v := requestOrigin(origin, policy, u, r.mode, method); v != "" {
			h.Set("Origin", v)
		} else {
			h.Del("Origin")
		}
	}
	apply(h, r.url, r.method)
	redirect := r.onRedirect
	r.onRedirect = func(next *http.Request, via []*http.Request) error {
		prev := via[len(via)-1]
		if r.cors != nil && !p.b.corsDisabled() {
			if err := r.cors.redirected(next, via); err != nil {
				return err
			}
		}
		if r.mode == "same-origin" && urlOrigin(next.URL) != origin {
			return errors.New("cross-origin redirect in same-origin mode")
		}
		// Once a foreign origin redirects elsewhere, the origin remains
		// opaque even on a return to the initial site.
		if from := urlOrigin(prev.URL); origin != "" && from != origin && from != urlOrigin(next.URL) {
			origin = "null"
		}
		policy = redirectReferrer(next, prev, policy)
		apply(next.Header, next.URL, next.Method)
		if redirect != nil {
			if err := redirect(next, via); err != nil {
				return err
			}
		}
		if r.cors != nil {
			return p.checkCORS(next.Context(), r, next.URL, next.Method, next.Header, origin)
		}
		return nil
	}
}

// metadataTarget reports whether fetch metadata headers go to u.
func metadataTarget(u *url.URL) bool {
	if u.Scheme == "https" || u.Scheme == "wss" {
		return true
	}
	if u.Scheme != "http" && u.Scheme != "ws" {
		return false
	}
	h := u.Hostname()
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || h == "::1" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// fetchSite computes Sec-Fetch-Site for target given the chain so far
// (prev, "" at the start): same-origin, same-site, cross-site or none.
func fetchSite(initiator, target *url.URL, prev string) string {
	site := "cross-site"
	switch {
	case initiator == nil || initiator.Scheme == "about" && initiator.Opaque == "blank":
		site = "cross-site"
	case urlOrigin(initiator) == urlOrigin(target):
		site = "same-origin"
	case initiator.Scheme == target.Scheme && registrable(initiator.Hostname()) == registrable(target.Hostname()):
		site = "same-site"
	}
	rank := map[string]int{"": 0, "same-origin": 1, "same-site": 2, "cross-site": 3}
	if rank[prev] > rank[site] {
		return prev
	}
	return site
}

// sameSiteOrigins reports whether two serialized origins are of one site.
func sameSiteOrigins(a, b string) bool {
	if a == b {
		return true
	}
	u, err := url.Parse(a)
	v, err2 := url.Parse(b)
	return err == nil && err2 == nil && u.Scheme == v.Scheme && registrable(u.Hostname()) == registrable(v.Hostname())
}

// registrable is the registrable domain of a host, by the public suffix
// list. IP addresses and hosts that are a suffix themselves stand alone.
func registrable(host string) string {
	if net.ParseIP(host) != nil {
		return host
	}
	if d, err := publicsuffix.EffectiveTLDPlusOne(strings.ToLower(host)); err == nil {
		return d
	}
	return host
}

func (c *Context) installNetRequest(n *js.Object) {
	vm := c.realm()
	reqs := &netRequests{inflight: map[int]context.CancelFunc{}, onStop: map[int]func(){}}
	c.onDispose = append(c.onDispose, func() {
		for id, cancel := range reqs.inflight {
			delete(reqs.inflight, id)
			cancel()
		}
	})
	// finish reports whether id was still live (not aborted).
	finish := func(id int) bool {
		delete(reqs.onStop, id)
		cancel, ok := reqs.inflight[id]
		if ok {
			delete(reqs.inflight, id)
			cancel()
		}
		return ok && !c.disposed
	}
	call := func(fn callable, args ...js.Value) {
		if _, err := fn(js.Undefined, args...); err != nil {
			c.reportException(err)
		}
	}
	// documentOrigin is the origin requests are made with: the document's,
	// which its URL does not tell for srcdoc, blank and sandboxed ones.
	_ = n.Set("documentOrigin", newFn(vm, "documentOrigin", func(*js.Call) (js.Value, error) { return js.Str(c.origin()), nil }))
	_ = n.Set("corsDisabled", newFn(vm, "corsDisabled", func(*js.Call) (js.Value, error) { return js.Bool(c.page.b.corsDisabled()), nil }))
	_ = n.Set("requestBlob", newFn(vm, "requestBlob", func(fc *js.Call) (js.Value, error) {
		raw := fc.String(0)
		entry, ok := c.localBlob(raw)
		if !ok {
			return js.Null, nil
		}
		ref := vm.NewObject()
		reqs.blobs.Set(ref, requestBlob{url: raw, entry: entry})
		return ref.Value(), nil
	}))
	_ = n.Set("request", newFn(vm, "request", func(fc *js.Call) (js.Value, error) {
		spec := toObj(fc.Arg(0))
		req, timeout := c.buildRequest(spec, reqs)
		p := c.page
		origin, integrity := c.origin(), ""
		if v := jsGet(spec, "integrity"); !isNullish(v) {
			integrity = toStr(v)
		}
		cb, async := assertFunction(fc.Arg(1))
		do := func(ctx context.Context) (*resourceResponse, error) {
			if badPort(req.url) {
				return nil, errors.New("port blocked: " + req.url.Port())
			}
			// Main fetch rejects these before any HTTP request is sent.
			if req.url.Scheme == "http" || req.url.Scheme == "https" {
				if urlOrigin(req.url) != origin && (req.mode == "same-origin" || req.mode == "no-cors" && req.redirect != "follow") {
					return nil, errors.New("cross-origin request not allowed in this mode")
				}
			} else if req.url.Scheme == "about" && (req.mode != "no-cors" || req.url.Opaque != "blank") {
				return nil, errors.New("unsupported about URL")
			}
			res, err := p.doRequest(ctx, req)
			if err == nil && integrity != "" {
				body, _ := decodeBody(res)
				if err = checkIntegrity(integrity, res.url, body, req.mode == "no-cors" && responseCrossOrigin(origin, res)); err != nil {
					c.post(func() { c.consoleError(err.Error()) })
					return nil, err
				}
			}
			return res, err
		}
		if !async {
			ctx, cancel := context.WithTimeout(p.lifetime, timeout)
			res, err := do(ctx)
			cancel()
			return c.requestResult(res, err), nil
		}
		keepalive := jsGet(spec, "keepalive").Truthy()
		if keepalive && !c.reserveKeepalive(len(req.body)) {
			return js.Undefined, js.TypeError("Failed to fetch")
		}
		reqs.seq++
		id := reqs.seq
		onHead, _ := assertFunction(fc.Arg(2))
		onData, _ := assertFunction(fc.Arg(3))
		if onHead == nil || onData == nil {
			// Integrity needs all bytes before exposing a response.
			// A detached keepalive upload keeps its original deadline.
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			reqs.inflight[id] = cancel
			if keepalive {
				size := len(req.body)
				reqs.inflight[id] = func() {
					c.keepaliveBytes -= size
					if !c.disposed {
						cancel()
					}
				}
			}
			reqs.onStop[id] = func() { call(cb, c.requestResult(nil, context.Canceled)) }
			requests := p.requestStarted()
			go func() {
				defer cancel()
				res, err := do(ctx)
				c.post(func() {
					requests.finished()
					if finish(id) {
						call(cb, c.requestResult(res, err))
					}
				})
			}()
			return js.Int(int64(id)), nil
		}
		ctx, cancel := context.WithCancelCause(context.Background())
		reqs.onStop[id] = func() { call(cb, c.requestResult(nil, context.Canceled)) }
		live := func() bool { _, ok := reqs.inflight[id]; return ok && !c.disposed }
		requests := p.requestStarted()
		counted := true // (on the loop) the page waits for the request
		uncount := func() {
			if counted {
				counted = false
				requests.finished()
			}
		}
		// The deadline is for the response; its body may take longer.
		deadline := time.AfterFunc(timeout, func() { cancel(context.DeadlineExceeded) })
		s := &responseStream{arrived: func() { deadline.Stop() }}
		if keepalive {
			// Disposal and the response headers race. Once both have
			// happened there is no consumer for the body. Until then a
			// detached upload still has the original network deadline.
			var detachedOrArrived atomic.Bool
			s.arrived = func() {
				deadline.Stop()
				if detachedOrArrived.Swap(true) {
					cancel(nil)
				}
			}
			size := len(req.body)
			reqs.inflight[id] = func() {
				c.keepaliveBytes -= size
				if !c.disposed || detachedOrArrived.Swap(true) {
					cancel(nil)
				}
			}
		} else {
			reqs.inflight[id] = func() { cancel(nil) }
		}
		s.ready = func() {
			c.post(func() {
				head, data := s.take()
				if head != nil {
					time.AfterFunc(streamSettled, func() { c.post(uncount) })
					if live() {
						call(onHead, c.requestResult(head, nil))
					}
				}
				if len(data) > 0 && live() {
					call(onData, vm.NewArrayBuffer(data).Value())
				}
			})
		}
		req.stream = s
		go func() {
			res, err := do(ctx)
			deadline.Stop()
			if err != nil && errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
				err = context.DeadlineExceeded
			}
			c.post(func() {
				uncount()
				head, data := s.rest()
				if head != nil && err == nil { // whole
					if finish(id) {
						whole := *head
						whole.body = data
						call(cb, c.requestResult(&whole, nil))
					}
					return
				}
				if head != nil && live() {
					call(onHead, c.requestResult(head, nil))
				}
				if len(data) > 0 && live() {
					call(onData, vm.NewArrayBuffer(data).Value())
				}
				switch {
				case !finish(id):
				case err != nil || !s.started:
					call(cb, c.requestResult(res, err))
				default:
					call(cb, js.Null)
				}
			})
		}()
		return js.Int(int64(id)), nil
	}))
	// stopRequests ends the requests in flight as aborted, as window.stop()
	// does (requests their callbacks start are spared).
	_ = n.Set("stopRequests", newFn(vm, "stopRequests", func(*js.Call) (js.Value, error) {
		ids := make([]int, 0, len(reqs.onStop))
		for id := range reqs.onStop {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		stops := make([]func(), 0, len(ids))
		for _, id := range ids {
			stops = append(stops, reqs.onStop[id])
		}
		for i, id := range ids {
			if !finish(id) {
				continue
			}
			stops[i]()
		}
		return js.Undefined, nil
	}))
	_ = n.Set("requestAbort", newFn(vm, "requestAbort", func(fc *js.Call) (js.Value, error) {
		id := int(toInt(fc.Arg(0)))
		delete(reqs.onStop, id)
		if cancel, ok := reqs.inflight[id]; ok {
			delete(reqs.inflight, id)
			cancel()
		}
		return js.Undefined, nil
	}))
	// requestStream delivers the response head, then body chunks as they
	// arrive (EventSource). onEnd(errorKind or null) ends it.
	_ = n.Set("requestStream", newFn(vm, "requestStream", func(fc *js.Call) (js.Value, error) {
		spec := toObj(fc.Arg(0))
		req, _ := c.buildRequest(spec, reqs)
		onResponse, _ := assertFunction(fc.Arg(1))
		onChunk, _ := assertFunction(fc.Arg(2))
		onEnd, _ := assertFunction(fc.Arg(3))
		if onResponse == nil || onChunk == nil || onEnd == nil {
			return js.Undefined, js.TypeError("requestStream: callbacks required")
		}
		reqs.seq++
		id := reqs.seq
		ctx, cancel := context.WithCancel(context.Background())
		reqs.inflight[id] = cancel
		p := c.page
		live := func() bool { _, ok := reqs.inflight[id]; return ok && !c.disposed }
		go func() {
			end := func(kind string) {
				c.post(func() {
					if finish(id) {
						v := js.Null
						if kind != "" {
							v = js.Str(kind)
						}
						call(onEnd, v)
					}
				})
			}
			resp, err := p.streamRequest(ctx, req)
			if err != nil {
				end("network")
				return
			}
			defer resp.Body.Close()
			head := make(chan struct{})
			c.post(func() {
				defer close(head)
				if !live() {
					return
				}
				o := vm.NewObject()
				_ = o.Set("status", js.Int(int64(resp.StatusCode)))
				_ = o.Set("url", js.Str(resp.Request.URL.String()))
				_ = o.Set("headers", c.headerPairs(resp.Header))
				call(onResponse, o.Value())
			})
			select {
			case <-head:
			case <-ctx.Done():
				return
			}
			buf := make([]byte, 32<<10)
			for {
				n, err := resp.Body.Read(buf)
				if n > 0 {
					chunk := append([]byte(nil), buf[:n]...)
					c.post(func() {
						if live() {
							call(onChunk, vm.NewArrayBuffer(chunk).Value())
						}
					})
				}
				if err == io.EOF {
					end("")
					return
				}
				if err != nil {
					end("network")
					return
				}
			}
		}()
		return js.Int(int64(id)), nil
	}))
}

// streamRequest performs a request whose body the caller reads as it
// arrives. It reports the request through page events like doRequest.
func (p *Page) streamRequest(ctx context.Context, r resourceRequest) (*http.Response, error) {
	id := "s" + strconv.FormatInt(requestSeq.Add(1), 10)
	headers := r.headers.Clone()
	if headers == nil {
		headers = http.Header{}
	}
	_, _, extra := p.config()
	for k, vs := range extra {
		headers[k] = vs
	}
	u, refused := p.admit(&r, r.url, false) // security_policy.go
	r.url = u
	p.setRequestHeaders(&r, headers)
	p.emit(RequestEvent{ID: id, LoaderID: r.loaderID, URL: r.url.String(), Method: r.method, Headers: headers, Type: r.typ, Time: time.Now()})
	if refused != nil {
		p.emit(RequestFinishedEvent{ID: id, Err: refused, Time: time.Now()})
		return nil, refused
	}
	if r.url.Scheme != "http" && r.url.Scheme != "https" {
		err := errors.New("unsupported URL scheme " + r.url.Scheme)
		p.emit(RequestFinishedEvent{ID: id, Err: err, Time: time.Now()})
		return nil, err
	}
	var body io.Reader
	if r.body != nil {
		body = bytes.NewReader(r.body)
	}
	ctx = r.cookies(ctx)
	hreq, err := http.NewRequestWithContext(ctx, r.method, r.url.String(), body)
	if err != nil {
		return nil, err
	}
	hreq.Header = headers
	client := *p.b.client
	client.Transport = redirectTransport{client.Transport}
	client.Timeout = 0 // a stream lives until ctx is cancelled
	redirect := client.CheckRedirect
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		var err error
		if next.URL, err = p.admit(&r, next.URL, true); err != nil {
			return err
		}
		if len(via) > 20 || badPort(next.URL) {
			return errors.New("blocked event stream redirect")
		}
		if r.onRedirect != nil {
			if err := r.onRedirect(next, via); err != nil {
				return err
			}
		}
		if redirect != nil {
			return redirect(next, via)
		}
		return nil
	}
	if r.noCookie {
		client.Jar = nil
	}
	resp, err := client.Do(hreq)
	if err != nil {
		p.emit(RequestFinishedEvent{ID: id, Err: err, Time: time.Now()})
		return nil, err
	}
	if s := r.cors; s != nil && !p.b.corsDisabled() && s.cross(resp.Request) {
		if err := s.allowed(resp.Header, resp.Request.Header.Get("Origin")); err != nil {
			resp.Body.Close()
			p.emit(RequestFinishedEvent{ID: id, Err: err, Time: time.Now()})
			return nil, err
		}
	}
	restoreCoding(resp.Header)
	p.emit(ResponseEvent{ID: id, LoaderID: r.loaderID, URL: resp.Request.URL.String(), Status: resp.StatusCode, StatusText: http.StatusText(resp.StatusCode), Headers: resp.Header, MimeType: mimeOf(resp.Header.Get("Content-Type")), Type: r.typ, Time: time.Now()})
	resp.Body = &finishOnClose{ReadCloser: resp.Body, done: func() {
		p.emit(RequestFinishedEvent{ID: id, Time: time.Now()})
	}}
	return resp, nil
}

type finishOnClose struct {
	io.ReadCloser
	done func()
	once bool
}

func (f *finishOnClose) Close() error {
	if !f.once {
		f.once = true
		f.done()
	}
	return f.ReadCloser.Close()
}

// badPorts is the Fetch Standard's port blocking list.
var badPorts = map[string]bool{}

func init() {
	for _, p := range []int{0, 1, 7, 9, 11, 13, 15, 17, 19, 20, 21, 22, 23, 25, 37, 42, 43, 53, 69, 77, 79,
		87, 95, 101, 102, 103, 104, 109, 110, 111, 113, 115, 117, 119, 123, 135, 137, 139, 143, 161, 179,
		389, 427, 465, 512, 513, 514, 515, 526, 530, 531, 532, 540, 548, 554, 556, 563, 587, 601, 636,
		989, 990, 993, 995, 1719, 1720, 1723, 2049, 3659, 4045, 4190, 5060, 5061, 6000, 6566, 6665, 6666,
		6667, 6668, 6669, 6679, 6697, 10080} {
		badPorts[strconv.Itoa(p)] = true
	}
}

// badPort reports whether a request to u is refused by port blocking.
func badPort(u *url.URL) bool {
	return (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "ws" || u.Scheme == "wss") && badPorts[u.Port()]
}

// requestOrigin implements Fetch's "append a request Origin header".
// In CORS mode, crossing origins determines whether GET and HEAD send
// Origin. Other methods send it even when the policy suppresses Referer.
func requestOrigin(origin, policy string, target *url.URL, mode, method string) string {
	if method == http.MethodGet || method == http.MethodHead {
		if mode == "cors" && urlOrigin(target) != origin {
			return origin
		}
		return ""
	}
	if mode == "cors" {
		return origin
	}
	switch policy {
	case "no-referrer":
		return "null"
	case "no-referrer-when-downgrade", "strict-origin", "strict-origin-when-cross-origin", "":
		if strings.HasPrefix(origin, "https:") && target.Scheme != "https" {
			return "null"
		}
	case "same-origin":
		if urlOrigin(target) != origin {
			return "null"
		}
	}
	return origin
}
