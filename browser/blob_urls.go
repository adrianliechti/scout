package browser

import (
	"errors"
	"fmt"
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
func (p *Page) fetchBlobURL(u *url.URL, ranges []string) (*resourceResponse, error) {
	entry := p.b.lookupBlob(u.String())
	if entry == nil {
		return nil, errBlobNotFound
	}
	return entry.response(u, ranges)
}

func (e *blobEntry) response(u *url.URL, ranges []string) (*resourceResponse, error) {
	// Fetch exposes a Content-Type header even for a Blob with no type.
	typ := e.typ
	if mimeEssence(typ) == "" {
		typ = ""
	}
	h := http.Header{"Content-Type": {typ}}
	body, status := e.data, http.StatusOK
	if len(ranges) > 0 {
		first, last, ok := singleRange(ranges[0], true)
		n := len(body)
		if !ok || len(ranges) != 1 || n == 0 || first >= n || first < 0 && last == 0 {
			return nil, errors.New("invalid blob byte range")
		}
		if first < 0 {
			first, last = max(0, n-last), n-1
		} else if last < 0 || last >= n {
			last = n - 1
		}
		status = http.StatusPartialContent
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", first, last, n))
		body = body[first : last+1]
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	return &resourceResponse{url: u, status: status, statusText: http.StatusText(status), headers: h, body: body}, nil
}

type blobError struct{}

func (blobError) Error() string { return "blob URL not found" }

var errBlobNotFound error = blobError{}

// singleRange parses Fetch's single byte range. Blob requests allow HTTP
// whitespace where the CORS safelist does not. A missing position is -1.
func singleRange(value string, whitespace bool) (first, last int, ok bool) {
	unit, positions, equals := strings.Cut(value, "=")
	from, to, dash := strings.Cut(positions, "-")
	if whitespace {
		unit = strings.TrimRight(unit, " \t")
		from = strings.Trim(from, " \t")
		to = strings.TrimLeft(to, " \t")
	}
	if unit != "bytes" || !equals || !dash || from == "" && to == "" ||
		from != "" && !asciiDigits(from) || to != "" && !asciiDigits(to) {
		return 0, 0, false
	}
	// Compare before converting. Range positions can exceed machine
	// integers. Saturation is then sufficient for indexing a blob.
	if from != "" && to != "" {
		a, b := strings.TrimLeft(from, "0"), strings.TrimLeft(to, "0")
		if len(a) > len(b) || len(a) == len(b) && a > b {
			return 0, 0, false
		}
	}
	position := func(s string) int {
		if s == "" {
			return -1
		}
		n, _ := strconv.ParseUint(s, 10, strconv.IntSize-1)
		return int(n)
	}
	return position(from), position(to), true
}

func asciiDigits(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return !isASCIIDigit(r) })
}
