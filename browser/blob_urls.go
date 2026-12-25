package browser

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/js"
)

// Blob URL store (File API "blob URL store"): URL.createObjectURL registers
// a Blob's bytes with the Browser so that navigations and subresource loads
// of blob: URLs (frames, scripts...) can be served from Go.

type blobEntry struct {
	data      []byte
	typ       string
	originKey string
}

func (b *Browser) lookupBlob(id string) *blobEntry {
	key, _, _ := strings.Cut(id, "#")
	v, _ := b.blobs.Load(key)
	entry, _ := v.(*blobEntry)
	return entry
}

func (c *Context) localBlob(id string) (*blobEntry, bool) {
	entry := c.page.b.lookupBlob(id)
	if entry == nil || entry.originKey != c.originKey() {
		return nil, false
	}
	return entry, true
}

// Resolve before returning to script. Revoking the URL prevents new
// navigations but does not cancel one that has already started. A reload
// reuses the active document's URL entry, even after revocation.
func (req *navRequest) bindBlob(b *Browser, cur, src *Context) {
	if req.url.Scheme != "blob" || req.content != nil || req.blob != nil || req.method != "" && req.method != http.MethodGet {
		return
	}
	if req.reload && cur != nil && cur.fr != nil && sameDocumentURL(cur.url, req.url) {
		req.blob = cur.fr.blob
		return
	}
	if req.initiator != nil {
		src = req.initiator
	} else if req.nav != nil && req.nav.initiator != nil {
		src = req.nav.initiator
	}
	if src != nil {
		req.blob, _ = src.localBlob(req.url.String())
	} else if req.browserUI {
		entry := b.lookupBlob(req.url.String())
		if entry != nil && (req.askedBy == "" || req.askedBy == entry.originKey) {
			req.blob = entry
		}
	}
}

func (c *Context) setDocumentBlob(entry *blobEntry) {
	r := c.fx()
	r.blob = entry
	if !c.sandboxed(sandboxOrigin) {
		r.originKey = entry.originKey
	}
}

// Bind the blob on the event loop. Two distinct opaque origins both
// serialize as "null", and revocation after dispatch must not affect the
// request. admit refuses a subresource with no matching entry.
func (c *Context) bindBlob(req *resourceRequest) {
	if req.url.Scheme == "blob" && (req.method == "" || req.method == http.MethodGet) {
		req.blob, _ = c.localBlob(req.url.String())
	}
}

func (c *Context) installBlobURLNatives(n *js.Object) {
	// Blob and File eagerly materialize their bytes in memory. Use the
	// same bound as a streamed response until we can spill to disk.
	_ = n.Set("maxBlobBytes", js.Int(maxStreamSize))
	_ = n.Set("blobURLRegister", newFn(c.realm(), "blobURLRegister", func(call *js.Call) (js.Value, error) {
		data := append([]byte(nil), bytesOf(call.Arg(1))...)
		c.page.b.blobs.Store(call.String(0), &blobEntry{data: data, typ: call.String(2), originKey: c.originKey()})
		return js.Undefined, nil
	}))
	_ = n.Set("blobURLLookup", newFn(c.realm(), "blobURLLookup", func(call *js.Call) (js.Value, error) {
		e, ok := c.localBlob(call.String(0))
		if !ok {
			return js.Null, nil
		}
		o := c.realm().NewObject()
		_ = o.Set("bytes", toValue(c.realm(), c.realm().NewArrayBuffer(append([]byte(nil), e.data...))))
		_ = o.Set("type", js.Str(e.typ))
		return o.Value(), nil
	}))
	_ = n.Set("blobURLRevoke", newFn(c.realm(), "blobURLRevoke", func(call *js.Call) (js.Value, error) {
		id := call.String(0)
		if _, ok := c.localBlob(id); ok {
			c.page.b.blobs.Delete(id)
		}
		delete(c.hstate().msURLs, id)
		return js.Undefined, nil
	}))
	// mediaSourceURL registers the object URL of a MediaSource (for a
	// media element's src), and reports whether obj is one.
	_ = n.Set("mediaSourceURL", newFn(c.realm(), "mediaSourceURL", func(call *js.Call) (js.Value, error) {
		o, ok := asObj(call.Arg(1))
		if !ok {
			return js.Bool(false), nil
		}
		ms := c.hstate().mediaSources.Get(o)
		if ms == nil {
			return js.Bool(false), nil
		}
		hs := c.hstate()
		if hs.msURLs == nil {
			hs.msURLs = map[string]*msObj{}
		}
		hs.msURLs[call.String(0)] = ms
		return js.Bool(true), nil
	}))
}

// fetchBlobURL serves a blob: URL from the store.
func (p *Page) fetchBlobURL(u *url.URL) (*resourceResponse, error) {
	entry := p.b.lookupBlob(u.String())
	if entry == nil {
		return nil, errBlobNotFound
	}
	return entry.response(u), nil
}

func (e *blobEntry) response(u *url.URL) *resourceResponse {
	// Fetch exposes a Content-Type header even for a Blob with no type.
	typ := e.typ
	if mimeEssence(typ) == "" {
		typ = ""
	}
	h := http.Header{"Content-Length": {strconv.Itoa(len(e.data))}, "Content-Type": {typ}}
	return &resourceResponse{url: u, status: 200, statusText: "OK", headers: h, body: e.data}
}

type blobError struct{}

func (blobError) Error() string { return "blob URL not found" }

var errBlobNotFound error = blobError{}
