package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

const maxBodySize = 64 << 20

type fetchedDocument struct {
	url         *url.URL
	status      int
	body        []byte
	contentType string
	timing      *navTiming // fetch timing for the navigation entry (perf.go)
	// coop and coep report a Cross-Origin-Opener-Policy of same-origin and
	// a Cross-Origin-Embedder-Policy that enables cross-origin isolation
	// (window_surface.go).
	coop, coep bool
	controller *swVersion // the service worker that controls the document
	loaderID   string     // the navigation, for documents of child frames and popups
	referrer   string     // the referrer it was requested with: document.referrer
	refresh    string     // HTTP Refresh, processed before the document's meta elements
	hints      hintPolicy // where the document's client hints go (client_hints.go)
	// Character encoding (encoding.go): the canonical name, whether the
	// document declared none, and then its non-ASCII original bytes.
	encoding   string
	undeclared bool
	raw        []byte
	askedBy    string // the origin that asked for the document, of a frame's (samesite.go)
	// policy is what the response says about security, from that of a
	// document that comes from no server (makerPolicy). An opaque document,
	// instead of a response that is refused, has no origin.
	policy *responsePolicy
	from   *securityPolicy
	opaque bool
}

type resourceRequest struct {
	download *downloadRequest
	url      *url.URL
	method   string
	headers  http.Header
	body     []byte
	typ      string // Document, Script, XHR, Fetch, Other
	loaderID string
	referrer string
	noCookie bool
	// ownCookies is set in credentials mode "same-origin": the origin that
	// gets cookies, until a redirect leaves it
	ownCookies string
	// site says how close to its site the request is (samesite.go); nil:
	// as the client's requests
	site     *cookieSite
	redirect string // follow (default), manual, error
	// onRedirect, if set, adjusts each redirected request (netreq.go:
	// per-hop Referer and Sec-Fetch-Site), or fails the request.
	onRedirect func(req *http.Request, via []*http.Request) error
	// cors is set for a script's request in cors mode (cors.go)
	cors *corsState
	// Fetch metadata (fetch_metadata.go): the request's destination
	// (document, iframe, script, style, image, worker; "" sends none), its
	// mode, the URL of the document that made it (nil: the user) and
	// whether it is a navigation the user started.
	dest, mode string
	initiator  *url.URL
	userNav    bool
	// client is the document (or worker) the request is for: a document a
	// service worker controls sends it through its fetch event
	// (serviceworker.go). controller is set for a navigation a worker took.
	client     *Context
	controller *swVersion
	noWorker   bool // goes to the network (a navigation preload)
	// owner is the document whose security policy limits the request, when
	// client is not set (a worker's script); nav is set for a navigation.
	// csp is what a script or style sheet element says to the policy, and
	// is set once that allowed the first URL (security_policy.go).
	owner *Context
	nav   *navLimits
	csp   cspSubject
	// stream, if set, gets a network response as it arrives; the request
	// may last as long as its body then (fetch_stream.go)
	stream *responseStream
	// cache is the request's fetch cache mode for the HTTP cache
	// (httpcache.go): "" (default), no-store, reload, no-cache,
	// force-cache or only-if-cached
	cache string
}

type resourceResponse struct {
	download   *Download // streamed instead of buffering body
	url        *url.URL
	status     int
	statusText string
	headers    http.Header
	body       []byte
	redirected bool
	urlList    []string   // the redirect chain, first to last (netreq.go)
	controller *swVersion // the service worker that handled a navigation
	workerType string     // the type of a response a service worker gave
	decoded    bool       // body is past its Content-Encoding (the header stays, as in Chrome)
}

var requestSeq atomic.Int64

// fetchDocument fetches a navigation's document; dest is its fetch
// destination (document, iframe, frame...) and initiator the URL of the
// document that started it (nil for the user).
func (p *Page) fetchDocument(req *navRequest, loaderID string) (*fetchedDocument, error) {
	method := req.method
	if method == "" {
		method = http.MethodGet
	}
	h := http.Header{}
	h.Set("Accept", p.profile().navigationAccept())
	h.Set("Upgrade-Insecure-Requests", "1")
	if req.contentType != "" {
		h.Set("Content-Type", req.contentType)
	}
	origin := req.origin
	if origin != "" {
		h.Set("Origin", requestOrigin(origin, req.referrer.policy, req.url, false, method))
	}
	timing := &navTiming{start: time.Now(), typ: "navigate"}
	switch {
	case req.reload:
		timing.typ = "reload"
	case req.histEntry != nil || req.histIndex >= 0:
		timing.typ = "back_forward"
	}
	fetch := resourceRequest{
		download: req.download,
		url:      req.url, method: method, headers: h, body: req.body,
		typ: "Document", loaderID: loaderID, referrer: referrerFor(req.referrer.policy, req.referrer.source, req.url),
		nav: req.nav, dest: req.dest(), mode: "navigate", initiator: req.initiatorURL, userNav: req.userNav(), site: &req.cookies,
		cache: map[bool]string{true: "no-cache"}[req.reload || method == http.MethodPost], // (they revalidate the document)
		onRedirect: func(next *http.Request, via []*http.Request) error {
			prev := via[len(via)-1]
			if origin != "" {
				// A 307/308 can carry the POST across origins. Once a
				// foreign origin redirects it elsewhere its origin is opaque.
				if urlOrigin(prev.URL) != origin && urlOrigin(prev.URL) != urlOrigin(next.URL) {
					origin = "null"
				}
				if o := requestOrigin(origin, req.referrer.policy, next.URL, false, next.Method); o != "" {
					next.Header.Set("Origin", o)
				} else {
					next.Header.Del("Origin")
				}
			}
			// net/http otherwise uses the previous hop's URL, even for
			// noreferrer or a navigation from an embedded data: page.
			source, _ := url.Parse(prev.Referer())
			if ref := referrerFor(req.referrer.policy, referrerURL(source), next.URL); ref != "" {
				next.Header.Set("Referer", ref)
			} else {
				next.Header.Del("Referer")
			}
			timing.redirects++
			timing.redirectEnd = time.Now()
			return nil
		},
	}
	res, err := p.loadNavigation(fetch)
	if err == nil && fetch.dest == "document" {
		sent := p.b.acceptedHints(urlOrigin(res.url))
		p.b.acceptHints(res.url, res.headers)
		if method == http.MethodGet && p.b.missesCriticalHints(res.url, res.headers, sent) && p.profile().Chromium {
			fetch.url = res.url
			res, err = p.loadNavigation(fetch)
		}
	}
	if err != nil {
		return nil, err
	}
	timing.responseEnd = time.Now()
	if res.controller == nil {
		res.controller = p.b.swNavigationControllerFor(req.url, req.dest(), req.initiatorURL)
	}
	ct := res.headers.Get("Content-Type")
	body := res.body
	mediaType, _, _ := mime.ParseMediaType(ct)
	if ct == "" {
		mediaType = http.DetectContentType(body)
		mediaType, _, _ = mime.ParseMediaType(mediaType)
	}
	var dec docDecoding
	switch {
	case isXMLMIME(mediaType): // an XML document (xml_nav.go)
		dec = decodeXMLDocument(body, ct) // encoding.go
		body = dec.body
	case mediaType == "text/html" || mediaType == "":
		dec = decodeHTMLDocument(body, ct) // encoding.go
		body = dec.body
	case strings.HasPrefix(mediaType, "text/") || strings.Contains(mediaType, "json") || strings.Contains(mediaType, "javascript") || strings.HasSuffix(mediaType, "+xml") || mediaType == "application/xml":
		// Show textual documents the way browsers do: inside a <pre>.
		var buf bytes.Buffer
		buf.WriteString("<html><head></head><body><pre>")
		buf.WriteString(htmlEscape(string(body)))
		buf.WriteString("</pre></body></html>")
		body = buf.Bytes()
	default:
		body = []byte("<html><head></head><body></body></html>")
	}
	if mediaType == "" {
		mediaType = "text/html"
	}
	coop, coep := isolationHeaders(res.headers)
	return &fetchedDocument{url: res.url, status: res.status, body: body, contentType: mediaType, timing: timing,
		encoding: dec.encoding, undeclared: dec.undeclared, raw: dec.raw, coop: coop, coep: coep, controller: res.controller,
		referrer: referrerFor(req.referrer.policy, req.referrer.source, res.url), refresh: res.headers.Get("Refresh"),
		hints: parseHintPolicy(res.headers, urlOrigin(res.url)), policy: parseResponsePolicy(res.url, res.headers)}, nil
}

// doRequest performs a request on behalf of the page and reports it through
// page events. It is safe to call from any goroutine.
func (p *Page) doRequest(ctx context.Context, r resourceRequest) (*resourceResponse, error) {
	// Filter before a service worker, a CORS preflight or the cache can
	// handle the request. Report blocked requests to the inspector too.
	var refused error
	if r.url != nil {
		r.url, refused = p.admit(&r, r.url, false) // security_policy.go
	}
	if refused == nil {
		if res, ok, err := p.swIntercept(&r); ok { // serviceworker.go
			if err == nil && r.download != nil {
				res.download = r.download.file(res.url, res.status, res.headers, int64(len(res.body)), io.NopCloser(bytes.NewReader(res.body)))
			}
			return res, err
		}
	}
	id := fmt.Sprintf("%d", requestSeq.Add(1))
	if r.method == "" {
		r.method = http.MethodGet
	}
	headers := r.headers.Clone()
	if headers == nil {
		headers = http.Header{}
	}
	_, _, extra := p.config()
	for k, vs := range extra {
		headers[k] = vs
	}
	p.setRequestHeaders(&r, headers)
	setFetchMetadata(&r, headers)
	if r.referrer != "" && headers.Get("Referer") == "" {
		headers.Set("Referer", r.referrer)
	}
	p.emit(RequestEvent{ID: id, LoaderID: r.loaderID, URL: r.url.String(), Method: r.method, Headers: headers, PostData: string(r.body), Type: r.typ, Time: time.Now()})

	responded := false
	arrived := func(res *resourceResponse) {
		responded = true
		p.emit(ResponseEvent{ID: id, LoaderID: r.loaderID, URL: res.url.String(), Status: res.status, StatusText: res.statusText, Headers: res.headers, MimeType: mimeOf(res.headers.Get("Content-Type")), Type: r.typ, Time: time.Now()})
	}
	var res *resourceResponse
	var err error
	if refused != nil {
		err = refused
	} else if r.cors != nil {
		err = p.checkCORS(ctx, &r, r.url, r.method, headers, r.cors.origin)
	}
	if err == nil {
		res, err = p.roundTrip(ctx, r, headers, arrived)
	}
	if err != nil {
		p.emit(RequestFinishedEvent{ID: id, Err: err, Time: time.Now()})
		return nil, err
	}
	if !responded {
		arrived(res)
	}
	if d := res.download; d != nil {
		d.Body = &finishOnClose{ReadCloser: d.Body, done: func() {
			p.emit(RequestFinishedEvent{ID: id, Time: time.Now()})
		}}
	} else {
		ev := RequestFinishedEvent{ID: id, Size: len(res.body), Body: res.body, Time: time.Now()}
		if r.stream != nil && r.stream.started {
			ev.Size, ev.Body = r.stream.size, r.stream.whole
		}
		p.emit(ev)
	}
	return res, nil
}

// setRequestHeaders sets what the browser itself says in a request: who it
// is, and how caches are to treat it.
func (p *Page) setRequestHeaders(r *resourceRequest, h http.Header) {
	p.identify(r.url, h)
	if r.byWorker() || r.method == http.MethodOptions && r.typ == "Preflight" {
		for _, k := range []string{"Sec-Ch-Ua", "Sec-Ch-Ua-Mobile", "Sec-Ch-Ua-Platform"} {
			h.Del(k)
		}
	} else {
		p.setClientHints(r, h)
	}
	// Fetch's HTTP-network-or-cache fetch, for the caches on the way
	setDefault := func(k, v string) {
		if h.Get(k) == "" {
			h.Set(k, v)
		}
	}
	switch r.cache {
	case "no-cache":
		setDefault("Cache-Control", "max-age=0")
	case "no-store", "reload":
		setDefault("Pragma", "no-cache")
		setDefault("Cache-Control", "no-cache")
	}
}

// byWorker reports whether r is for a worker: its script, or what it
// requests. Chrome sends no client hints with those.
func (r *resourceRequest) byWorker() bool {
	switch r.dest {
	case "worker", "sharedworker", "serviceworker":
		return true
	}
	return r.client != nil && r.client.worker != nil
}

// roundTrip performs a request. arrived, if set, is called with a response
// whose body is streamed, before it is.
func (p *Page) roundTrip(ctx context.Context, r resourceRequest, headers http.Header, arrived func(*resourceResponse)) (*resourceResponse, error) {
	switch r.url.Scheme {
	case "data":
		return fetchDataURL(r.url)
	case "blob":
		return p.fetchBlobURL(r.url)
	case "about":
		return &resourceResponse{url: r.url, status: 200, statusText: "OK", headers: http.Header{"Content-Type": {"text/html"}}}, nil
	case "file":
		if !p.b.localFileAllowed(&r) {
			return nil, errors.New("file URLs are disabled")
		}
		path, ok := localFilePath(r.url)
		if !ok {
			return nil, errors.New("invalid local file URL")
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		ct := mime.TypeByExtension(fileExt(r.url.Path))
		if ct == "" {
			ct = http.DetectContentType(b)
		}
		return &resourceResponse{url: r.url, status: 200, statusText: "OK", headers: http.Header{"Content-Type": {ct}}, body: b}, nil
	case "http", "https":
	default:
		return nil, fmt.Errorf("unsupported URL scheme %q", r.url.Scheme)
	}

	var body io.Reader
	if r.body != nil {
		body = bytes.NewReader(r.body)
	}
	ctx = r.cookies(ctx)
	if p.b.cache != nil {
		ctx = withCache(ctx, cacheRequest{partition: cachePartition(r), mode: r.cache, stream: r.stream != nil})
	}
	hreq, err := http.NewRequestWithContext(ctx, r.method, r.url.String(), body)
	if err != nil {
		return nil, err
	}
	hreq.Header = headers
	client := p.b.client
	redirected := false
	c := *client
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if r.redirect == "manual" {
			return http.ErrUseLastResponse
		}
		if r.redirect == "error" {
			return errors.New("redirect not allowed")
		}
		if len(via) >= 20 {
			return errors.New("too many redirects")
		}
		redirected = true
		// net/http leaves spaces and other unescaped characters in a
		// Location query verbatim. Keep existing escapes and separators.
		req.URL.RawQuery = pctEncodeString(req.URL.RawQuery, inSpecialQuerySet)
		var err error
		if req.URL, err = p.admit(&r, req.URL, true); err != nil {
			return err
		}
		// Keep the page's headers across redirects (Go drops some by default).
		for k, vs := range via[0].Header {
			if k == "Authorization" || k == "Cookie" {
				continue
			}
			if _, ok := req.Header[k]; !ok {
				req.Header[k] = vs
			}
		}
		// Do not restore the body's headers when a redirect changed a
		// POST to a GET, including on later hops (Fetch, HTTP-redirect fetch).
		if req.Method == http.MethodGet && via[0].Method != http.MethodGet {
			for _, k := range []string{"Content-Encoding", "Content-Language", "Content-Location", "Content-Type"} {
				req.Header.Del(k)
			}
		}
		if r.onRedirect != nil {
			return r.onRedirect(req, via)
		}
		return nil
	}
	if r.noCookie {
		c.Jar = nil
	}
	if (r.download != nil && !r.noWorker || r.stream != nil) && p.b.opts.HTTPClient == nil {
		c.Timeout = 0 // loadNavigation (or the stream) owns the deadline until handoff
	}
	resp, err := c.Do(hreq)
	if err != nil {
		return nil, err
	}
	decoded := restoreCoding(resp.Header)
	statusText := http.StatusText(resp.StatusCode)
	if i := strings.IndexByte(resp.Status, ' '); i > 0 {
		statusText = resp.Status[i+1:]
	}
	res := &resourceResponse{
		url:        resp.Request.URL,
		status:     resp.StatusCode,
		statusText: statusText,
		headers:    resp.Header,
		redirected: redirected,
		urlList:    redirectChain(resp),
	}
	if r.download != nil && !r.noWorker {
		res.download = r.download.file(res.url, res.status, res.headers, resp.ContentLength, resp.Body)
		if res.download != nil {
			return res, nil // saveDownload owns resp.Body
		}
	}
	defer resp.Body.Close()
	// a Content-Encoding the transport left in place (not the browser's
	// own, or the request named its codings) is undone here
	coding := contentCoding(resp.Header.Get("Content-Encoding"))
	res.decoded = true
	if r.stream != nil && (decoded || coding == "") {
		if arrived != nil {
			arrived(res)
		}
		return res, r.stream.read(res, resp.Body)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
	if err == nil && !decoded {
		b, err = decodeContent(coding, b)
	}
	if err != nil {
		if decoded || coding != "" {
			err = fmt.Errorf("%s: content decoding failed: %w", r.url, err)
		}
		return nil, err
	}
	res.body = b
	return res, nil
}

func fetchDataURL(u *url.URL) (*resourceResponse, error) {
	// A fragment selects a view of the resource after decoding.
	raw, _, _ := strings.Cut(u.String(), "#")
	rest := strings.TrimPrefix(raw, "data:")
	comma := strings.IndexByte(rest, ',')
	if comma < 0 {
		return nil, errors.New("invalid data URL")
	}
	meta, data := rest[:comma], rest[comma+1:]
	isB64 := strings.HasSuffix(meta, ";base64")
	meta = strings.TrimSuffix(meta, ";base64")
	if meta == "" {
		meta = "text/plain;charset=US-ASCII"
	}
	var body []byte
	if isB64 {
		d, _ := url.PathUnescape(data)
		d = strings.Map(func(r rune) rune {
			if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
				return -1
			}
			return r
		}, d)
		b, err := base64.StdEncoding.DecodeString(d)
		if err != nil {
			b, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(d, "="))
			if err != nil {
				return nil, err
			}
		}
		body = b
	} else {
		d, err := url.PathUnescape(data)
		if err != nil {
			d = data
		}
		body = []byte(d)
	}
	return &resourceResponse{url: u, status: 200, statusText: "OK", headers: http.Header{"Content-Type": {meta}}, body: body}, nil
}

func mimeOf(ct string) string {
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return ct
	}
	return mt
}

func fileExt(p string) string {
	if i := strings.LastIndexByte(p, '.'); i >= 0 && !strings.Contains(p[i:], "/") {
		return p[i:]
	}
	return ""
}

func htmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}
