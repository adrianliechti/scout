package browser

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/adrianliechti/scout/js"
)

// Blob URL store (File API "blob URL store"): URL.createObjectURL registers
// a Blob's bytes with the Browser so that navigations and subresource loads
// of blob: URLs (frames, scripts...) can be served from Go.

type blobStore struct {
	mu   sync.Mutex
	urls map[string]*blobEntry
}

type blobEntry struct {
	data      []byte
	typ       string
	originKey string
	// The creator's set of outstanding URL strings. Never retain a
	// Context here. A request can outlive the document that started it.
	owner map[string]struct{} // under blobStore.mu
}

func (b *Browser) lookupBlob(id string) *blobEntry {
	key, _, _ := strings.Cut(id, "#")
	b.blobs.mu.Lock()
	entry := b.blobs.urls[key]
	b.blobs.mu.Unlock()
	return entry
}

func (c *Context) registerBlob(id string, data []byte, typ string) {
	if c.disposed {
		return
	}
	store, hs := &c.page.b.blobs, c.hstate()
	if hs.blobURLs == nil {
		owned := make(map[string]struct{})
		hs.blobURLs = owned
		c.onDispose = append(c.onDispose, func() {
			store.mu.Lock()
			for key := range owned {
				delete(store.urls, key)
			}
			clear(owned)
			store.mu.Unlock()
		})
	}
	entry := &blobEntry{data: data, typ: typ, originKey: c.originKey(), owner: hs.blobURLs}
	store.mu.Lock()
	if store.urls == nil {
		store.urls = make(map[string]*blobEntry)
	}
	if store.urls[id] == nil {
		store.urls[id] = entry
		hs.blobURLs[id] = struct{}{}
	}
	store.mu.Unlock()
}

func (c *Context) revokeBlob(id string) {
	store, key := &c.page.b.blobs, c.originKey()
	store.mu.Lock()
	if e := store.urls[id]; e != nil && e.originKey == key {
		delete(store.urls, id)
		delete(e.owner, id)
	}
	store.mu.Unlock()
}

func (c *Context) localBlob(id string) (*blobEntry, bool) {
	entry := c.page.b.lookupBlob(id)
	if entry == nil || entry.originKey != c.originKey() {
		return nil, false
	}
	return entry, true
}

// Resolve before returning to script. Revoking the URL prevents new
// navigations but does not cancel one that has already started. Reload
// and history traversal reuse the entry of the original URL record.
func (req *navRequest) bindBlob(b *Browser, cur, src *Context) {
	if req.url.Scheme != "blob" || req.content != nil || req.blob != nil || req.method != "" && req.method != http.MethodGet {
		return
	}
	if e := req.histEntry; e != nil && e.url != nil && sameDocumentURL(e.url, req.url) {
		req.blob = e.blob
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
		c.registerBlob(call.String(0), data, call.String(2))
		return js.Undefined, nil
	}))
	_ = n.Set("blobURLRevoke", newFn(c.realm(), "blobURLRevoke", func(call *js.Call) (js.Value, error) {
		id := call.String(0)
		c.revokeBlob(id)
		if c.hs != nil {
			delete(c.hs.msURLs, id)
		}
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
