package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const maxBodySize = 64 << 20

type fetchedDocument struct {
	documentHeaders
	blob        *blobEntry
	url         *url.URL
	status      int
	body        []byte
	pdf         *pdfView
	image       *resourceResponse // of an image document (image_document.go)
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
	// Character encoding (encoding.go): the canonical name, whether the
	// document declared none, and then its non-ASCII original bytes.
	encoding   string
	undeclared bool
	raw        []byte
	askedBy    string // the origin that asked for the document, of a frame's (samesite.go)
	// from is the policy of a document that comes from no server
	// (makerPolicy). An opaque document in place of a refused response
	// has no origin.
	from          *securityPolicy
	opaque        bool
	javascriptURL bool // string completion replacing a document without beforeunload
}

type resourceRequest struct {
	fromElement  bool // report the frame resource to its container
	download     *downloadRequest
	url          *url.URL
	method       string
	headers      http.Header
	body         []byte
	streamUpload bool   // a ReadableStream has no replayable source
	typ          string // Document, Script, XHR, Fetch, Other
	loaderID     string
	// The serialized origin of a script request or form submission, and
	// the referrer after applying the initiator's policy to the first URL.
	origin, referrer, referrerPolicy string
	noCookie                         bool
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
	cors      *corsState
	preflight *preflightKey // permissions to clear on network error at this hop
	// Fetch metadata (fetch_metadata.go): the request's destination
	// (document, iframe, script, style, image, worker; "" sends none), its
	// mode, the URL of the document that made it (nil: the user) and
	// whether it is a navigation the user started.
	dest, mode     string
	initiator      *url.URL
	userNav        bool
	navigationType string // navigation timing type, for the service worker fetch event
	// client is the document (or worker) the request is for: a document a
	// service worker controls sends it through its fetch event
	// (serviceworker.go). controller records the worker chosen for a
	// script's request or for a navigation a worker took.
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
	// A foreground request for the same entry can cancel this speculative load.
	prefetch *prefetchTransfer
	blob     *blobEntry // checked against the initiating realm before dispatch
}

type resourceResponse struct {
	document   *documentHeaders // set for a navigation with Link headers
	download   *Download        // streamed instead of buffering body
	pdfFile    *pdfFile         // seekable PDF or office navigation
	office     bool             // pdfFile is not a PDF
	url        *url.URL
	status     int
	statusText string
	headers    http.Header
	body       []byte
	redirected bool
	urlList    []string // the redirect chain, first to last (netreq.go)
	timing     networkTiming
	controller *swVersion // the service worker that handled a navigation
	workerType string     // the type of a response a service worker gave
	opaqueFile bool       // local image available for display only
	decoded    bool       // body is past its Content-Encoding (the header stays, as in Chrome)
	notes      []consoleNote
}

var requestSeq atomic.Int64

// recoverLoad is deferred at the boundary of background work on a
// resource. A panic in a transport or decoder must settle its waiters
// just like any other failure. Keep diagnostics out of the page.
func (b *Browser) recoverLoad(kind string, failure *error) {
	if v := recover(); v != nil {
		b.log.Error("scout: resource loader failed", "kind", kind, "panic", v, "stack", string(debug.Stack()))
		if failure != nil {
			*failure = fmt.Errorf("could not load %s", kind)
		}
	}
}

// These responses leave the previous document active. A successful file
// handoff has its own result (ErrDownload) before we reach this point.
var errNoDocument = fmt.Errorf("navigation returned no document: %w", context.Canceled)

func (res *resourceResponse) noDocument() bool {
	if res.status == http.StatusNoContent || res.status == http.StatusResetContent {
		return true
	}
	// Keep HTTP error pages navigable even when their response happens
	// to carry a filename.
	if res.status < 200 || res.status >= 300 {
		return false
	}
	if v := res.headers.Get("Content-Disposition"); v != "" {
		disposition, _, _ := mime.ParseMediaType(v)
		return disposition == "attachment"
	}
	return false
}

// A download does not replace the frame's document or give the owner a
// resource timing entry. Unlike a download, a 204 or 205 still has timing.
// Only decide after reading the body, as a file may be a viewable document
// served as generic binary data.
func (res *resourceResponse) frameDownload() bool {
	if res.status < 200 || res.status >= 300 || res.status == 204 || res.status == 205 {
		return false
	}
	if res.download != nil || res.noDocument() {
		return true
	}
	t := mimeOf(res.headers.Get("Content-Type"))
	if t == "" || res.pdfFile != nil || pdfType(t) || t == "application/octet-stream" && hasPDFHeader(res.body) || officeResponse(res, t) {
		return false
	}
	return !textDocumentType(t) && !imageDocumentType(t) && !strings.HasPrefix(t, "audio/") && !strings.HasPrefix(t, "video/")
}

func textDocumentType(t string) bool {
	return strings.HasPrefix(t, "text/") || strings.Contains(t, "json") || strings.Contains(t, "javascript") || isXMLMIME(t)
}

// fetchDocument fetches a navigation's document; dest is its fetch
// destination (document, iframe, frame...) and initiator the URL of the
// document that started it (nil for the user).
func (p *Page) fetchDocument(ctx context.Context, req *navRequest, loaderID string) (doc *fetchedDocument, failure error) {
	defer p.b.recoverLoad("document", &failure)
	method := req.method
	if method == "" {
		method = http.MethodGet
	}
	h := http.Header{}
	h.Set("Accept", p.profile().navigationAccept())
	h.Set("Upgrade-Insecure-Requests", "1")
	if req.nav != nil && req.nav.required != nil {
		h.Set("Sec-Required-CSP", req.nav.required.text)
	}
	if req.contentType != "" {
		h.Set("Content-Type", req.contentType)
	}
	referrer := referrerFor(req.referrer.policy, req.referrer.source, req.url)
	timing := &navTiming{start: time.Now(), typ: "navigate"}
	switch {
	case req.reload:
		timing.typ = "reload"
	case req.histEntry != nil || req.histIndex >= 0:
		timing.typ = "back_forward"
	}
	fetch := resourceRequest{
		blob:     req.blob,
		download: req.download,
		url:      req.url, method: method, headers: h, body: req.body,
		typ: "Document", loaderID: loaderID, origin: req.origin, referrer: referrer, referrerPolicy: req.referrer.policy,
		nav: req.nav, fromElement: req.fromElement, dest: req.dest(), mode: "navigate", navigationType: timing.typ, initiator: req.initiatorURL, userNav: req.userNav(), site: &req.cookies,
		cache: map[bool]string{true: "no-cache"}[req.reload || method == http.MethodPost], // (they revalidate the document)
		onRedirect: func(next *http.Request, via []*http.Request) error {
			referrer = next.Referer()
			timing.redirects++
			timing.redirectEnd = time.Now()
			return nil
		},
	}
	load := func() (*resourceResponse, error) {
		res, err := p.loadNavigation(ctx, fetch)
		if err == nil && (res.noDocument() || req.nested && res.frameDownload()) {
			err = errNoDocument
		}
		if err != nil && res != nil {
			res.pdfFile.close()
			return nil, err
		}
		return res, err
	}
	res, err := load()
	if err == nil && fetch.dest == "document" {
		sent := p.b.acceptedHints(urlOrigin(res.url))
		p.b.acceptHints(res.url, res.headers)
		if method == http.MethodGet && p.b.missesCriticalHints(res.url, res.headers, sent) && p.profile().Chromium {
			fetch.url, fetch.referrer = res.url, referrer
			res.pdfFile.close()
			res, err = load()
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
	var pdf *pdfView
	var img *resourceResponse
	switch {
	case res.pdfFile != nil && !res.office || pdfType(mediaType) ||
		(ct == "" || mediaType == "application/octet-stream") && hasPDFHeader(body):
		pdf = readPDF(ctx, res)
		if err := ctx.Err(); err != nil {
			pdf.file.close()
			return nil, err
		}
		mediaType, body = "application/pdf", nil
	case officeResponse(res, mediaType):
		pdf = readOffice(ctx, res)
		if err := ctx.Err(); err != nil {
			pdf.file.close()
			return nil, err
		}
		if !officeType(mediaType) {
			mediaType = officeExtensions[strings.ToLower(fileExt(res.documentName()))]
		}
		body = nil
	case isXMLMIME(mediaType): // an XML document (xml_nav.go)
		dec = decodeXMLDocument(body, ct) // encoding.go
		body = dec.body
	case mediaType == "text/html" || mediaType == "":
		dec = decodeHTMLDocument(body, ct) // encoding.go
		body = dec.body
	case textDocumentType(mediaType):
		dec = decodeTextDocument(body, ct)
		body = dec.body
	case imageDocumentType(mediaType):
		img, body = res, nil
	default:
		body = []byte("<html><head></head><body></body></html>")
	}
	if mediaType == "" {
		mediaType = "text/html"
	}
	coop, coep := isolationHeaders(res.headers)
	d := res.document
	if d == nil {
		d = readDocumentHeaders(res)
	}
	return &fetchedDocument{documentHeaders: *d, blob: req.blob, url: res.url, status: res.status, body: body, pdf: pdf, image: img, contentType: mediaType, timing: timing,
		encoding: dec.encoding, undeclared: dec.undeclared, raw: dec.raw, coop: coop, coep: coep, controller: res.controller,
		referrer: referrer, refresh: res.headers.Get("Refresh")}, nil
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
			if err == nil {
				err = r.checkRequiredCSP(res)
			}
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
	if r.prefetch == nil || !r.noCookie {
		_, _, extra := p.config()
		for k, vs := range extra {
			headers[k] = vs
		}
	}
	p.setRequestHeaders(&r, headers)
	event := RequestEvent{ID: id, LoaderID: r.loaderID, URL: r.url.String(), Method: r.method, Headers: headers, PostData: string(r.body), Type: r.typ, Time: time.Now()}
	if r.fromElement && r.nav != nil && r.nav.embedder != nil {
		event.frameOwnerID, event.frameDest = r.nav.embedder.loaderID, r.dest
	} else if r.typ == "Image" && (r.dest == "object" || r.dest == "embed") {
		event.frameDest = r.dest
	}
	p.emit(event)

	responded := false
	arrived := func(res *resourceResponse) {
		responded = true
		timing := timingResponse{
			networkTiming: res.timing, chain: res.urlList, cors: r.mode == "cors",
			credentials: r.cors != nil && r.cors.credentials,
			opaque:      res.workerType == "opaque" || res.opaqueFile,
		}
		p.emit(ResponseEvent{
			ID: id, LoaderID: r.loaderID, URL: res.url.String(), Status: res.status,
			StatusText: res.statusText, Headers: res.headers, MimeType: mimeOf(res.headers.Get("Content-Type")),
			Type: r.typ, Time: time.Now(), timing: timing,
		})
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
	if err == nil {
		if err = r.checkRequiredCSP(res); err != nil {
			res.pdfFile.close()
			if res.download != nil {
				res.download.Body.Close()
			}
		}
	}
	if err != nil {
		if r.preflight != nil {
			p.b.preflights.clear(*r.preflight)
		}
		p.emit(RequestFinishedEvent{ID: id, Err: err, Time: time.Now()})
		return nil, err
	}
	if !responded {
		arrived(res)
	}
	if d := res.download; d != nil {
		d.Body = &finishOnClose{ReadCloser: d.Body, done: func() {
			p.emit(RequestFinishedEvent{ID: id, Time: time.Now(), download: true})
		}}
	} else {
		ev := RequestFinishedEvent{ID: id, Size: len(res.body), Body: res.body, Time: time.Now()}
		ev.download = r.fromElement && res.frameDownload()
		if res.pdfFile != nil {
			ev.Size = int(res.pdfFile.size)
		}
		if r.prefetch != nil && r.prefetch.read != 0 {
			ev.Size = int(r.prefetch.read)
		}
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
	setFetchMetadata(r, h)
	if h.Values("Range") != nil && h.Values("Accept-Encoding") == nil {
		h.Set("Accept-Encoding", "identity")
	}
	if r.referrer != "" && h.Get("Referer") == "" {
		h.Set("Referer", r.referrer)
	}
	if r.origin != "" || r.typ == "Document" {
		p.setFetchOrigin(r, h)
	}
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

// An empty Location is a reference to the current URL. A 302 can thus
// turn a POST into a GET at the same URL. net/http would treat it as
// an absent header and never call CheckRedirect.
type redirectTransport struct{ http.RoundTripper }

func (t redirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.RoundTripper.RoundTrip(req)
	if err == nil && redirectStatus(res.StatusCode) && res.Header.Values("Location") != nil && res.Header.Get("Location") == "" {
		res.Header = res.Header.Clone()
		res.Header.Set("Location", req.URL.String())
	}
	return res, err
}

func redirectStatus(status int) bool {
	switch status {
	case 301, 302, 303, 307, 308:
		return true
	}
	return false
}

// roundTrip performs a request. arrived, if set, is called with a response
// whose body is streamed, before it is.
func (p *Page) roundTrip(ctx context.Context, r resourceRequest, headers http.Header, arrived func(*resourceResponse)) (_ *resourceResponse, failure error) {
	defer p.b.recoverLoad("resource", &failure)
	switch r.url.Scheme {
	case "data":
		return fetchDataURL(r.url)
	case "blob":
		if r.blob != nil {
			return r.blob.response(r.url, headers.Values("Range"))
		}
		if r.typ == "Document" {
			return nil, errBlobNotFound
		}
		return p.fetchBlobURL(r.url, headers.Values("Range"))
	case "about":
		return &resourceResponse{url: r.url, status: 200, statusText: "OK", headers: http.Header{"Content-Type": {"text/html"}}}, nil
	case "file":
		if !p.b.localFileAllowed(&r) {
			return r.fileImage()
		}
		path, ok := localFilePath(r.url)
		if !ok {
			return nil, errors.New("invalid local file URL")
		}
		ct := officeExtensions[strings.ToLower(fileExt(r.url.Path))]
		if ct == "" {
			ct = mime.TypeByExtension(fileExt(r.url.Path))
		}
		if r.mode == "navigate" && (possiblePDF(ct) || officeType(ct)) {
			f, err := localPDF(path, ct)
			if err != nil {
				return nil, err
			}
			if f != nil {
				typ := "application/pdf"
				if officeType(ct) {
					typ = ct
				}
				return &resourceResponse{url: r.url, status: 200, statusText: "OK", headers: http.Header{"Content-Type": {typ}}, pdfFile: f, office: officeType(ct)}, nil
			}
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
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
		cr := cacheRequest{partition: cachePartition(r), mode: r.cache, stream: r.stream != nil || r.mode == "navigate" && r.dest == "document"}
		if r.prefetch != nil {
			cr.prefetch = r.prefetch.cancel
		}
		ctx = withCache(ctx, cr)
	} else if r.cache == "only-if-cached" {
		return nil, errCacheMiss
	}
	if rawQuery(r.url.RawQuery) { // as with a redirect below
		u := *r.url
		u.RawQuery = pctEncodeString(u.RawQuery, inSpecialQuerySet)
		r.url = &u
	}
	hreq, err := http.NewRequestWithContext(ctx, r.method, r.url.String(), body)
	if err != nil {
		return nil, err
	}
	hreq.Header = headers
	client := p.b.client
	var timing networkTiming
	var trace responseTrace
	c := *client
	if r.redirect == "" || r.redirect == "follow" {
		c.Transport = redirectTransport{c.Transport}
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if r.redirect == "manual" {
			return http.ErrUseLastResponse
		}
		if r.redirect == "error" {
			return errors.New("redirect not allowed")
		}
		if len(via) > 20 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" || badPort(req.URL) {
			return errors.New("blocked redirect URL")
		}
		prev := via[len(via)-1]
		if r.streamUpload && prev.Method != http.MethodGet && req.Response.StatusCode != http.StatusSeeOther {
			return errors.New("cannot redirect a streaming upload")
		}
		timing.redirectEnd = time.Now()
		trace.take() // the next hop starts its own response
		timing.redirectTAO = append(timing.redirectTAO, req.Response.Header.Values("Timing-Allow-Origin"))
		if !strings.Contains(req.Response.Header.Get("Location"), "#") {
			req.URL.Fragment, req.URL.RawFragment = prev.URL.Fragment, prev.URL.RawFragment
		}
		// net/http leaves spaces and other unescaped characters in a
		// Location query verbatim. Keep existing escapes and separators.
		req.URL.RawQuery = pctEncodeString(req.URL.RawQuery, inSpecialQuerySet)
		var err error
		if req.URL, err = p.admit(&r, req.URL, true); err != nil {
			return err
		}
		// Fetch converts only POST to GET on 301/302. net/http converts
		// every method except HEAD and then stops replaying the body, even
		// on a later 307/308.
		if prev.Method != http.MethodGet && prev.Method != http.MethodHead &&
			prev.Method != http.MethodPost && req.Response.StatusCode != http.StatusSeeOther {
			req.Method = prev.Method
			if req.Body == nil && via[0].GetBody != nil {
				req.Body, err = via[0].GetBody()
				if err != nil {
					return err
				}
				req.ContentLength = via[0].ContentLength
			}
		}
		// The first change of origin strips Authorization for the rest
		// of the chain, even between ports on the same host.
		if prev.Header.Values("Authorization") == nil || urlOrigin(prev.URL) != urlOrigin(req.URL) {
			req.Header.Del("Authorization")
		}
		// Keep the page's headers across redirects (Go drops some by default).
		for k, vs := range via[0].Header {
			if strings.EqualFold(k, "Authorization") || strings.EqualFold(k, "Cookie") {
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
	} else if deadline, ok := ctx.Deadline(); ok && p.b.opts.HTTPClient == nil && time.Until(deadline) <= c.Timeout {
		// The resource already has a deadline. A second timer would
		// also wrap the body, hiding an already buffered response.
		c.Timeout = 0
	}
	resp, err := c.Do(trace.attach(hreq))
	timing.interimStart, timing.responseStart = trace.take()
	if err != nil {
		return nil, err
	}
	decoded := restoreCoding(resp.Header)
	// HTTP/2 and later have no reason phrase.
	var statusText string
	if resp.ProtoMajor < 2 {
		_, statusText, _ = strings.Cut(resp.Status, " ")
		if resp.ProtoMajor == 0 && statusText == "" {
			statusText = http.StatusText(resp.StatusCode)
		}
	}
	res := &resourceResponse{
		url:        resp.Request.URL,
		status:     resp.StatusCode,
		statusText: statusText,
		headers:    resp.Header,
		redirected: !timing.redirectEnd.IsZero(),
		timing:     timing,
		urlList:    redirectChain(resp),
	}
	if asked, ok := ctx.Value(cookieRequestKey{}).(*cookieRequest); ok {
		res.notes = asked.notes.all()
	}
	if r.download != nil && !r.noWorker {
		res.download = r.download.file(res.url, res.status, res.headers, resp.ContentLength, resp.Body)
		if res.download != nil {
			return res, nil // saveDownload owns resp.Body
		}
	}
	defer resp.Body.Close()
	if r.typ == "Preflight" {
		// Only the response status and headers decide a CORS preflight.
		return res, nil
	}
	if s := r.cors; s != nil && !p.b.corsDisabled() && s.cross(resp.Request) {
		if err := s.allowed(resp.Header, resp.Request.Header.Get("Origin")); err != nil {
			return nil, err
		}
	}
	// An authentication challenge at the requesting origin would require
	// replaying the body. A stream has no source from which to do so.
	if resp.StatusCode == http.StatusUnauthorized && r.streamUpload && resp.Request.Method != http.MethodGet &&
		!r.noCookie && (r.cors == nil || !r.cors.cross(resp.Request)) {
		return nil, errors.New("cannot repeat a streaming upload for authentication")
	}
	// Error mode also rejects redirect statuses without a Location.
	if r.redirect == "error" && redirectStatus(resp.StatusCode) {
		return nil, errors.New("redirect not allowed")
	}
	// Skip speculative Link requests, decompression and body buffering
	// when no document can be committed. A worker forwarding a request
	// must still be able to read and transform the original response.
	if r.mode == "navigate" && !r.noWorker && res.noDocument() {
		return res, nil
	}
	if hint := r.prefetch; hint != nil {
		// The cache stores the response as it arrives. Never keep a
		// second copy or interpret an unrequested response body.
		if !storable(resp) {
			return res, nil
		}
		if resp.ContentLength > hint.limit {
			return nil, errPrefetchSize
		}
		hint.read, err = io.Copy(io.Discard, io.LimitReader(resp.Body, hint.limit+1))
		if hint.read > hint.limit {
			return nil, errPrefetchSize
		}
		return res, err
	}
	// a Content-Encoding the transport left in place (not the browser's
	// own, or the request named its codings) is undone here
	coding := contentCoding(resp.Header.Get("Content-Encoding"))
	if r.mode == "navigate" && r.dest == "document" && !r.noWorker {
		res.document = readDocumentHeaders(res)
		res.document.unverifiedTLS = resp.TLS != nil && len(resp.TLS.VerifiedChains) == 0
		p.startResponseLinks(r, res, resp, decoded || resp.Header.Get("Content-Encoding") == "")
	}
	res.decoded = true
	if r.stream != nil && (decoded || coding == "") {
		if arrived != nil {
			arrived(res)
		}
		return res, r.stream.read(res, resp.Body)
	}
	if decoded {
		coding = ""
	}
	if r.mode == "navigate" && !r.noWorker && possiblePDF(mimeOf(res.headers.Get("Content-Type"))) {
		err = res.readDocumentBody(ctx, resp, coding, pdfNetworkBudget)
	} else {
		res.body, err = readResponseBody(resp, maxBodySize)
		if err == nil && coding != "" {
			res.body, err = decodeContent(coding, res.body)
		}
	}
	if err != nil {
		if decoded || coding != "" {
			err = fmt.Errorf("%s: content decoding failed: %w", r.url, err)
		}
		return nil, err
	}
	return res, nil
}

// A cache read or insertion has already produced a private body for
// this response. Keep it readable by HTTP clients and let the page
// take the bytes directly when it needs the entire body.
type bufferedBody struct {
	bytes.Reader
	data []byte
}

func newBufferedBody(data []byte) *bufferedBody {
	return &bufferedBody{Reader: *bytes.NewReader(data), data: data}
}

func (b *bufferedBody) Close() error { return nil }

// take transfers an unread private response to its consumer.
func (b *bufferedBody) take() []byte {
	data := b.data
	*b = bufferedBody{}
	return data[:len(data):len(data)]
}

func readResponseBody(res *http.Response, limit int64) ([]byte, error) {
	if b, ok := res.Body.(*bufferedBody); ok && b.Len() == len(b.data) && int64(b.Len()) <= limit {
		return b.take(), nil
	}
	// A document needs its headers immediately to start preloads.
	// If it then reads the whole response, store those same bytes
	// before handing them to the parser. A capped read isn't EOF.
	if s, ok := res.Body.(*storingBody); ok && s.end != nil && len(s.body) == 0 {
		data, err := readLimitedBody(s.ReadCloser, res.ContentLength, limit)
		s.body = data
		s.finish(err == nil && int64(len(data)) < limit && int64(len(data)) <= s.limit)
		return data, err
	}
	return readLimitedBody(res.Body, res.ContentLength, limit)
}

func readLimitedBody(body io.Reader, length, limit int64) ([]byte, error) {
	r := io.LimitReader(body, limit)
	// Content-Length is a hint, never a reason to trust a large
	// allocation, truncate a response or ignore a read error.
	if length >= 2048 && length <= min(limit, 2<<20) {
		var buf bytes.Buffer
		buf.Grow(int(length) + bytes.MinRead)
		_, err := buf.ReadFrom(r)
		if buf.Len() < buf.Cap()/2 {
			return bytes.Clone(buf.Bytes()), err
		}
		return buf.Bytes(), err
	}
	if length >= 0 && length < 512 {
		return io.ReadAll(r)
	}
	return readBodyChunks(r)
}

// The decoded length of a compressed response is usually unknown. Read
// into reusable blocks, then make one right-sized allocation for the
// parser or cache. Return only privately owned bytes, even on a short read.
type bodyChunk [32 << 10]byte

var bodyChunks = sync.Pool{New: func() any { return new(bodyChunk) }}

func readBodyChunks(r io.Reader) ([]byte, error) {
	var first [8]*bodyChunk
	chunks := first[:0]
	total := 0
	var err error
	for err == nil {
		b := bodyChunks.Get().(*bodyChunk)
		chunks = append(chunks, b)
		used, empty := 0, 0
		for used < len(b) && err == nil {
			var n int
			n, err = r.Read(b[used:])
			used += n
			if n == 0 && err == nil {
				empty++
				if empty == 100 {
					err = io.ErrNoProgress
				}
			} else {
				empty = 0
			}
		}
		total += used
	}
	if err == io.EOF {
		err = nil
	}
	out := make([]byte, total)
	at := 0
	for _, b := range chunks {
		n := copy(out[at:], b[:])
		at += n
		// Limit what a single large response contributes to the pool.
		if at <= 8<<20 {
			clear(b[:])
			bodyChunks.Put(b)
		}
	}
	return out, err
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
