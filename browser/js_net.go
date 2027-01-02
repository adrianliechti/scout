package browser

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html/charset"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
	"github.com/adrianliechti/scout/js"
)

// ---------------------------------------------------------------------------
// URL parsing: the WHATWG parser lives in urlparse.go.

// ParseURL parses input against an optional base like the URL constructor.
func ParseURL(input string, base *url.URL) (*url.URL, error) {
	var b *wURL
	if base != nil {
		bu, err := whatwgParse(base.String(), nil)
		if err != nil {
			return nil, err
		}
		b = bu
	}
	u, err := whatwgParse(input, b)
	if err != nil {
		return nil, err
	}
	return u.toNetURL(), nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func escapeStrayPercents(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && !(i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2])) {
			sb.WriteString("%25")
			continue
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

func isHex(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}

// ---------------------------------------------------------------------------
// Native helpers for polyfill.js

func (c *Context) installNetwork() {
	vm := c.realm()
	n := vm.NewObject()
	c.nativeIfMade = n

	c.installURLNatives(n)
	c.installFormNatives(n)
	c.installPerfNatives(n)
	c.installNavTimingNatives(n) // perf_nav.go
	c.installNavNatives(n)
	c.installRTCNatives(n) // rtc.go
	c.installWebCrypto(n)
	c.installCanvasNatives(n)
	c.installCanvas2D(n)       // canvas2d.go
	c.installCanvasText(n)     // canvas_text.go
	c.installFontNatives(n)    // fonts.go
	c.installImageBitmap(n)    // imagebitmap.go
	c.installWebGL(n)          // webgl.go
	c.installWebGPU(n)         // webgpu.go
	c.installVideoFrame(n)     // videoframe.go
	c.installWebCodecs(n)      // webcodecs.go
	c.installBlobURLNatives(n) // blob_urls.go
	_ = n.Set("documentURL", newFn(vm, "documentURL", func(*js.Call) (js.Value, error) { return js.Str(c.baseURLText()), nil }))
	_ = n.Set("arrayBufferTransferable", newFn(vm, "arrayBufferTransferable", func(call *js.Call) (js.Value, error) {
		return js.Bool(call.Object(0) != nil && call.Object(0).Transferable()), nil
	}))
	// N.viewRange(view) -> [offset, length, whether it tracks the buffer's], or
	// undefined for one that is out of bounds.
	_ = n.Set("viewRange", newFn(vm, "viewRange", func(call *js.Call) (js.Value, error) {
		if o := call.Object(0); o != nil {
			if offset, length, tracking, ok := o.ViewRange(); ok {
				return toValue(vm, []any{offset, length, tracking}), nil
			}
		}
		return js.Undefined, nil
	}))
	_ = n.Set("domExceptionClass", newFn(vm, "domExceptionClass", func(call *js.Call) (js.Value, error) {
		vm.SetDOMExceptionClass(call.String(0), call.Object(1))
		return js.Undefined, nil
	}))
	// N.clonePlain(value, transfer, forStorage) -> [clone, moved buffers], or
	// undefined for what serializeWithTransfer has to do itself.
	_ = n.Set("clonePlain", newFn(vm, "clonePlain", func(call *js.Call) (js.Value, error) {
		shared := c.isolated && !call.Bool(2)
		from := c
		if shared {
			if src, o := c.foreignTarget(call.Arg(0)); o != nil {
				from = src
				shared = src.sharesWith(c)
			}
		}
		m, ok := c.pack(call.Arg(0), call.Arg(1), shared)
		if !ok {
			return js.Undefined, nil
		}
		if s := c.page.sharing; s != nil && m.Shared() {
			s.from = from
		}
		v, moved := m.Unpack(vm)
		return vm.NewArray(v, vm.NewArrayOf(moved).Value()).Value(), nil
	}))
	_ = n.Set("isSharedMemory", newFn(vm, "isSharedMemory", func(call *js.Call) (js.Value, error) {
		o := call.Object(0)
		return js.Bool(o != nil && o.IsSharedArrayBuffer()), nil
	}))
	// N.shareMemory(v) -> another SharedArrayBuffer, or view of one, on v's
	// memory; undefined if v is none.
	_ = n.Set("shareMemory", newFn(vm, "shareMemory", func(call *js.Call) (js.Value, error) {
		return c.shareMemory(call.Arg(0)) // shared_memory.go
	}))
	_ = n.Set("utf8Encode", newFn(vm, "utf8Encode", func(call *js.Call) (js.Value, error) {
		return vm.NewArrayBuffer([]byte(call.String(0))).Value(), nil
	}))
	_ = n.Set("decode", newFn(vm, "decode", func(call *js.Call) (js.Value, error) {
		b := bytesOf(call.Arg(0))
		label := strings.ToLower(call.String(1))
		fatal := call.Bool(2)
		if label == "utf-8" || label == "utf8" || label == "" || label == "undefined" {
			if fatal && !utf8.Valid(b) {
				return js.Undefined, js.TypeError("The encoded data was not valid for encoding utf-8")
			}
			return js.Str(strings.ToValidUTF8(string(b), "�")), nil
		}
		enc, _ := charset.Lookup(label)
		if enc == nil {
			return js.Str(string(b)), nil
		}
		out, err := io.ReadAll(enc.NewDecoder().Reader(bytes.NewReader(b)))
		if err != nil {
			return js.Str(string(b)), nil
		}
		return js.Str(string(out)), nil
	}))
	_ = n.Set("validEncoding", newFn(vm, "validEncoding", func(call *js.Call) (js.Value, error) {
		label := strings.ToLower(strings.TrimSpace(call.String(0)))
		if label == "utf-8" || label == "utf8" || label == "unicode-1-1-utf-8" {
			return js.Str("utf-8"), nil
		}
		if _, name := charset.Lookup(label); name != "" {
			return js.Str(name), nil
		}
		return js.Null, nil
	}))
	_ = n.Set("randomBytes", newFn(vm, "randomBytes", func(call *js.Call) (js.Value, error) {
		return vm.NewArrayBuffer(randomBytes(int(toInt(call.Arg(0))))).Value(), nil
	}))
	_ = n.Set("digest", newFn(vm, "digest", func(call *js.Call) (js.Value, error) {
		alg := strings.ToUpper(strings.ReplaceAll(call.String(0), "-", ""))
		data := bytesOf(call.Arg(1))
		var sum []byte
		switch alg {
		case "SHA1":
			s := sha1.Sum(data)
			sum = s[:]
		case "SHA256":
			s := sha256.Sum256(data)
			sum = s[:]
		case "SHA384":
			s := sha512.Sum384(data)
			sum = s[:]
		case "SHA512":
			s := sha512.Sum512(data)
			sum = s[:]
		default:
			return js.Null, nil
		}
		return vm.NewArrayBuffer(sum).Value(), nil
	}))
	_ = n.Set("formData", newFn(vm, "formData", func(call *js.Call) (js.Value, error) {
		form := c.nodeArg(call.Arg(0))
		if src, t := c.foreignTarget(call.Arg(0)); t != nil && src.nativeIfMade != nil {
			// Another realm's form: its entry list is built there (membrane.go).
			if v, err := c.foreignCall(src, jsGet(src.native(), "formData"), call.Args()); err == nil {
				return v, nil
			}
		}
		if form == nil || !isTag(form, "form") {
			return js.Undefined, js.TypeError("Failed to construct 'FormData': parameter 1 is not of type 'HTMLFormElement'.")
		}
		submitter := c.nodeArg(call.Arg(1))
		charset := encUTF8
		if v := call.Arg(2); !isNullish(v) {
			charset = toStr(v)
		}
		var items []any
		for _, e := range c.formEntryList(form, submitter, charset) {
			if e.obj != nil {
				items = append(items, vm.NewArray(js.Str(e.name), e.obj.Value(), js.Bool(false)))
				continue
			}
			items = append(items, vm.NewArray(js.Str(e.name), js.Str(e.value), js.Bool(e.file)))
		}
		return toValue(vm, items).Object().Value(), nil
	}))
	_ = n.Set("fetch", newFn(vm, "fetch", c.nativeFetch))
	_ = n.Set("parseHTMLDocument", newFn(vm, "parseHTMLDocument", func(call *js.Call) (js.Value, error) {
		d, err := htmlparse.ParseWithOptions(strings.NewReader(call.String(0)), htmlparse.ParseOptionEnableScripting(false))
		if err != nil {
			return js.Null, nil
		}
		c.extractTemplates(d)
		c.finishParsedNodes([]*html.Node{d})
		c.setDocURL(d, call.Arg(1))
		return c.wrap(d), nil
	}))
	_ = n.Set("parseXMLDocument", newFn(vm, "parseXMLDocument", func(call *js.Call) (js.Value, error) {
		typ := ""
		if t := call.Arg(1); !isNullish(t) {
			typ = toStr(t)
		}
		d := c.parseXMLDocument(call.String(0), typ)
		c.setDocURL(d, call.Arg(2))
		return c.wrap(d), nil
	}))
	_ = n.Set("createDocument", newFn(vm, "createDocument", func(call *js.Call) (js.Value, error) {
		d := &html.Node{Type: html.DocumentNode}
		if call.Bool(0) {
			c.xmlDocs.set(d, true)
			if t := call.Arg(1); !isNullish(t) {
				c.setDocContentType(d, toStr(t))
			}
		}
		return c.wrap(d), nil
	}))
	_ = n.Set("serialize", newFn(vm, "serialize", func(call *js.Call) (js.Value, error) {
		nd := c.nodeArg(call.Arg(0))
		if nd == nil {
			return js.Undefined, js.TypeError("Failed to execute 'serializeToString' on 'XMLSerializer': parameter 1 is not of type 'Node'.")
		}
		out, err := c.xmlSerialize(nd, false)
		if err != nil {
			return js.Undefined, js.DOMException("InvalidStateError", err.Error())
		}
		return js.Str(out), nil
	}))
	_ = n.Set("setHelpers", newFn(vm, "setHelpers", func(call *js.Call) (js.Value, error) {
		o := toObj(call.Arg(0))
		fn := func(k string) callable { f, _ := assertFunction(jsGet(o, k)); return f }
		c.helpers.queueMicrotask = fn("queueMicrotask")
		c.helpers.domException = fn("domException")
		c.helpers.structuredClone = fn("structuredClone")
		return js.Undefined, nil
	}))
	// userActivation() is 0 without activation, 1 for sticky activation
	// only, 3 for sticky and transient (navigator.userActivation).
	_ = n.Set("userActivation", newFn(vm, "userActivation", func(call *js.Call) (js.Value, error) {
		sticky, transient := c.activationState()
		switch {
		case transient:
			return js.Number(3), nil
		case sticky:
			return js.Number(1), nil
		}
		return js.Number(0), nil
	}))
	// codeLike(o) marks o code-like: eval compiles its string value
	// (Blink's TrustedScript).
	_ = n.Set("codeLike", newFn(vm, "codeLike", func(call *js.Call) (js.Value, error) {
		if o := call.Arg(0).Object(); o != nil {
			o.SetCodeLike()
		}
		return js.Undefined, nil
	}))
	_ = n.Set("isNode", newFn(vm, "isNode", func(call *js.Call) (js.Value, error) { return js.Bool(c.nodeArg(call.Arg(0)) != nil), nil }))
	// The request body can be a document from another frame, whose
	// HTMLDocument constructor and XML document table are its own.
	_ = n.Set("xhrDocumentType", newFn(vm, "xhrDocumentType", func(call *js.Call) (js.Value, error) {
		doc := c.nodeArg(call.Arg(0))
		if doc == nil || doc.Type != html.DocumentNode {
			return js.Null, nil
		}
		owner := c.wrappers.get(doc).c
		if owner == nil || owner.fragments.get(doc) {
			return js.Null, nil
		}
		if owner.xmlDocs.get(doc) {
			return js.Str("application/xml;charset=UTF-8"), nil
		}
		return js.Str("text/html;charset=UTF-8"), nil
	}))
	// hiddenSymbol keys the polyfills' internal hooks (structured clone,
	// transfer) on platform prototypes without pages seeing them.
	_ = n.Set("hiddenSymbol", newFn(vm, "hiddenSymbol", func(call *js.Call) (js.Value, error) {
		return c.realm().NewHiddenSymbol(call.Arg(0).String()), nil
	}))
	// proxyKind is undefined for an object that is not a Proxy, else "array"
	// or "object" by its innermost target, found without running traps.
	// callbackInterface(name) is the interface object of a callback
	// interface that has constants (NodeFilter): a function, but no
	// constructor, that throws when called.
	_ = n.Set("callbackInterface", newFn(vm, "callbackInterface", func(call *js.Call) (js.Value, error) {
		return newFn(vm, call.String(0), func(*js.Call) (js.Value, error) {
			return js.Undefined, js.TypeError("Illegal constructor")
		}), nil
	}))
	// indexedList(proto, length, item, set) is a collection with indexed
	// properties, which the polyfill's functions provide (the SVG lists).
	_ = n.Set("indexedList", newFn(vm, "indexedList", func(call *js.Call) (js.Value, error) {
		proto, length, item, set := call.Arg(0).Object(), call.Arg(1).Object(), call.Arg(2).Object(), call.Arg(3).Object()
		if proto == nil || length == nil || item == nil || set == nil {
			return js.Undefined, js.TypeError("indexedList: bad arguments")
		}
		l := &jsIndexed{length: length, item: item, set: set}
		l.o = c.newDynamic(dynKindSetList, l, proto)
		return l.o.Value(), nil
	}))
	_ = n.Set("proxyKind", newFn(vm, "proxyKind", func(call *js.Call) (js.Value, error) {
		o := call.Arg(0).Object()
		if o == nil || !o.IsProxy() {
			return js.Undefined, nil
		}
		for o.IsProxy() {
			t, _, ok := o.ProxyTarget()
			if !ok || t == nil {
				return js.Str("object"), nil
			}
			o = t
		}
		if o.IsArray() {
			return js.Str("array"), nil
		}
		return js.Str("object"), nil
	}))
	_ = n.Set("textOf", newFn(vm, "textOf", func(call *js.Call) (js.Value, error) {
		nd := c.nodeArg(call.Arg(0))
		if nd == nil {
			return js.Str(""), nil
		}
		return js.Str(textContent(nd)), nil
	}))
	_ = n.Set("visible", newFn(vm, "visible", func(call *js.Call) (js.Value, error) {
		nd := c.nodeArg(call.Arg(0))
		return js.Bool(nd != nil && c.isRendered(nd)), nil
	}))
	_ = n.Set("evalMedia", newFn(vm, "evalMedia", func(call *js.Call) (js.Value, error) { return js.Bool(c.evalMediaQuery(call.String(0))), nil }))
	_ = n.Set("now", newFn(vm, "now", func(*js.Call) (js.Value, error) { return js.Number(c.now()), nil }))

	c.installSVGGeometry(n)
	c.installCodec(n)
	c.installNetRequest(n)
	c.installWebSocket(n)
}

// submittableElements lists the controls whose form owner is form, in tree
// order: the listed elements plus image buttons (which form.elements omits
// but which do take part in constructing the form data set).
func (c *Context) submittableElements(form *html.Node) []*html.Node {
	return findAll(rootOf(form), func(n *html.Node) bool {
		if !isTag(n, "button", "fieldset", "input", "object", "output", "select", "textarea") && !c.isFACE(n) {
			return false
		}
		return c.formOwner(n) == form
	})
}

func bytesOf(v js.Value) []byte {
	if isNullish(v) {
		return nil
	}
	if v.IsString() {
		s, _ := v.AsString()
		return []byte(s)
	}
	if o, ok := asObj(v); ok {
		if b, ok := o.Bytes(); ok {
			return b
		}
	}
	return []byte(toStr(v))
}

// nativeFetch(method, url, headers [[k,v]], body ArrayBuffer|string|null, redirect) -> Promise
func (c *Context) nativeFetch(call *js.Call) (js.Value, error) {
	vm := c.realm()
	method := strings.ToUpper(call.String(0))
	u, err := c.resolve(call.String(1))
	if err != nil {
		return js.Undefined, js.TypeError("Failed to fetch: invalid URL")
	}
	u = c.page.b.hsts.upgrade(c.upgraded(u))
	headers := http.Header{}
	if arr, ok := asObj(call.Arg(2)); ok {
		var pairs [][]string
		_ = exportTo(arr.Value(), &pairs)
		for _, p := range pairs {
			if len(p) == 2 {
				headers.Add(p[0], p[1])
			}
		}
	}
	var body []byte
	if b := call.Arg(3); !isNullish(b) {
		body = bytesOf(b)
	}
	redirect := "follow"
	if r := call.Arg(4); !isNullish(r) {
		redirect = toStr(r)
	}
	typ := "Fetch"
	if t := call.Arg(5); !isNullish(t) {
		typ = toStr(t)
	}
	if headers.Get("Accept") == "" {
		headers.Set("Accept", "*/*")
	}
	p := c.page
	req := resourceRequest{url: u, method: method, headers: headers, body: body,
		typ: typ, loaderID: c.loaderID, origin: c.origin(), referrer: c.referrerTo(u), referrerPolicy: c.referrerPolicy(),
		redirect: redirect, client: c,
		dest: "empty", mode: "no-cors", initiator: c.siteURL()}
	if ct := headers.Get("Content-Type"); ct != "" && !safelistedHeader("content-type", ct) {
		// (a beacon: what a form can't send needs the server's consent)
		req.mode = "cors"
		req.cors = &corsState{origin: c.origin(), partition: c.preflightPartition(), credentials: true, names: []string{"content-type"}}
	}
	c.bindBlob(&req)
	if typ == "Ping" && (c.policy().secure && insecureURL(c.upgraded(u)) || !c.reserveKeepalive(len(body))) {
		return js.Bool(false), nil
	}
	promise, resolve, reject := vm.NewPromise()
	requests := p.requestStarted()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), p.b.opts.NavigationTimeout)
		defer cancel()
		res, err := p.doRequest(ctx, req)
		c.post(func() {
			if typ == "Ping" {
				c.keepaliveBytes -= len(body)
			}
			requests.finished()
			if c.disposed {
				return
			}
			if err != nil {
				te := newTypeError(vm, "Failed to fetch")
				reject(te.Value())
				return
			}
			o := vm.NewObject()
			_ = o.Set("status", js.Int(int64(res.status)))
			_ = o.Set("statusText", js.Str(res.statusText))
			_ = o.Set("url", js.Str(res.url.String()))
			_ = o.Set("redirected", js.Bool(res.redirected))
			var hs []any
			for k, vs := range res.headers {
				for _, v := range vs {
					hs = append(hs, vm.NewArray(js.Str(strings.ToLower(k)), js.Str(v)))
				}
			}
			_ = o.Set("headers", toValue(vm, hs).Object().Value())
			_ = o.Set("body", toValue(vm, vm.NewArrayBuffer(res.body)))
			resolve(o.Value())
		})
	}()
	return promise.Value(), nil
}

var _ = mime.ParseMediaType
