package browser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/adrianliechti/scout/html"
)

// mediaResource is a media element's media resource, read like a file:
// ReadAt fetches the ranges it needs with HTTP range requests, a chunk at
// a time, through the page (its cookies, headers and network events), and
// keeps the chunks read last. A server that ignores ranges sends the whole
// resource, which is kept in memory; so are data: and blob: URLs.
type mediaResource struct {
	p      *Page
	req    resourceRequest
	ctx    context.Context
	cancel context.CancelFunc

	size  int64
	mime  string
	whole []byte // the whole resource, when it isn't read in ranges
	first []byte // its first bytes, read in ranges

	mu     sync.Mutex
	chunks map[int64][]byte
	lru    []int64
	read   int64 // the end of the furthest chunk read (buffered)
}

// The ranges read: the first, which has the file's header (an MP4 file's
// movie box when it comes first), then chunks; how many chunks are kept;
// the size of a resource read whole (a response without ranges).
var (
	mediaFirst  int64 = 64 << 10
	mediaChunk  int64 = 1 << 20
	mediaChunks       = 24
	mediaWhole  int64 = 512 << 20
)

var errMediaFetch = errors.New("media: the resource could not be fetched")

// mediaRequest is the request for the media resource u of element n: a
// CORS request when n has a crossorigin attribute.
func (c *Context) mediaRequest(n *html.Node, u *url.URL) resourceRequest {
	dest := "video"
	if n != nil && n.Data == "audio" {
		dest = "audio"
	}
	r := resourceRequest{url: u, method: http.MethodGet, typ: "Media", loaderID: c.loaderID, referrer: c.referrerTo(u),
		dest: dest, mode: "no-cors", initiator: c.siteURL(), client: c,
		headers: http.Header{"Accept": {"*/*"}, "Accept-Encoding": {"identity;q=1, *;q=0"}}}
	if n != nil {
		if v, ok := getAttr(n, "crossorigin"); ok {
			c.corsRequest(&r, v) // (a CORS request, as an image's)
		}
	}
	setFetchMetadata(&r, r.headers)
	c.bindBlob(&r)
	return r
}

// openMediaResource fetches the start of a media resource: its size and
// type, and the first chunk. ctx bounds the resource's life.
func openMediaResource(ctx context.Context, p *Page, req resourceRequest) (*mediaResource, error) {
	ctx, cancel := context.WithCancel(ctx)
	r := &mediaResource{p: p, req: req, ctx: ctx, cancel: cancel, chunks: map[int64][]byte{}}
	if s := req.url.Scheme; s != "http" && s != "https" {
		res, err := p.doRequest(ctx, req)
		if err != nil {
			cancel()
			return nil, err
		}
		if res.status >= 400 {
			cancel()
			return nil, errMediaFetch
		}
		r.whole, r.mime = res.body, res.headers.Get("Content-Type")
		r.size, r.read = int64(len(res.body)), int64(len(res.body))
		return r, nil
	}
	resp, err := r.fetch(0, mediaFirst)
	if err != nil {
		cancel()
		return nil, err
	}
	defer resp.Body.Close()
	r.mime = resp.Header.Get("Content-Type")
	if u := resp.Request; u != nil && u.URL != nil {
		r.req.url = u.URL // (later ranges skip the redirects)
	}
	switch resp.StatusCode {
	case http.StatusPartialContent:
		start, size, ok := contentRange(resp.Header.Get("Content-Range"))
		if ok && start == 0 && size >= 0 {
			b, err := io.ReadAll(io.LimitReader(resp.Body, mediaFirst))
			if err != nil {
				cancel()
				return nil, err
			}
			// A server may expand URLs in a playlist after computing its
			// Content-Range. Never truncate bytes we actually received.
			r.size = max(size, int64(len(b)), resp.ContentLength)
			r.first, r.read = b, int64(len(b))
			return r, nil
		}
		// a range of unknown size: read it all
		resp.Body.Close()
		resp, err = r.fetchWhole()
		if err != nil {
			cancel()
			return nil, err
		}
		defer resp.Body.Close()
		fallthrough
	case http.StatusOK:
		if resp.ContentLength > mediaWhole {
			cancel()
			return nil, fmt.Errorf("media: a resource of %d bytes without ranges", resp.ContentLength)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, mediaWhole))
		if err != nil {
			cancel()
			return nil, err
		}
		r.whole, r.size, r.read = b, int64(len(b)), int64(len(b))
		return r, nil
	}
	cancel()
	return nil, errMediaFetch
}

// fetch requests n bytes at offset off.
func (r *mediaResource) fetch(off, n int64) (*http.Response, error) {
	req := r.req
	req.headers = req.headers.Clone()
	req.headers.Set("Range", "bytes="+strconv.FormatInt(off, 10)+"-"+strconv.FormatInt(off+n-1, 10))
	resp, err := r.p.streamRequest(r.ctx, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		resp.Body.Close()
		return nil, errMediaFetch
	}
	return resp, nil
}

func (r *mediaResource) fetchWhole() (*http.Response, error) {
	req := r.req
	resp, err := r.p.streamRequest(r.ctx, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, errMediaFetch
	}
	return resp, nil
}

// contentRange parses a Content-Range header: the first byte and the
// resource's size (-1: unknown).
func contentRange(v string) (start, size int64, ok bool) {
	v, ok = strings.CutPrefix(strings.TrimSpace(v), "bytes ")
	if !ok {
		return 0, 0, false
	}
	rng, total, ok := strings.Cut(v, "/")
	if !ok {
		return 0, 0, false
	}
	first, _, ok := strings.Cut(rng, "-")
	if !ok {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	if total == "*" {
		return start, -1, true
	}
	size, err = strconv.ParseInt(total, 10, 64)
	return start, size, err == nil
}

// keep records a chunk, and drops the one used longest ago when there are
// too many.
func (r *mediaResource) keep(k int64, b []byte) {
	r.chunks[k] = b
	r.touch(k)
	if len(r.lru) > mediaChunks {
		old := r.lru[0]
		r.lru = r.lru[1:]
		delete(r.chunks, old)
	}
	r.read = max(r.read, k*mediaChunk+int64(len(b)))
}

func (r *mediaResource) touch(k int64) {
	for i, v := range r.lru {
		if v == k {
			r.lru = append(r.lru[:i], r.lru[i+1:]...)
			break
		}
	}
	r.lru = append(r.lru, k)
}

// chunk returns chunk k, fetching it when it isn't kept.
func (r *mediaResource) chunk(k int64) ([]byte, error) {
	if b, ok := r.chunks[k]; ok {
		r.touch(k)
		return b, nil
	}
	resp, err := r.fetch(k*mediaChunk, mediaChunk)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return nil, errMediaFetch // (the server stopped serving ranges)
	}
	if start, _, ok := contentRange(resp.Header.Get("Content-Range")); !ok || start != k*mediaChunk {
		return nil, errMediaFetch
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, mediaChunk))
	if err != nil {
		return nil, err
	}
	r.keep(k, b)
	return b, nil
}

// ReadAt reads len(p) bytes at off. It blocks while it fetches.
func (r *mediaResource) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("media: negative offset")
	}
	if r.whole != nil || r.size == 0 {
		if off >= int64(len(r.whole)) {
			return 0, io.EOF
		}
		n := copy(p, r.whole[off:])
		if n < len(p) {
			return n, io.EOF
		}
		return n, nil
	}
	if end := off + int64(len(p)); end <= int64(len(r.first)) {
		return copy(p, r.first[off:end]), nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for n < len(p) {
		at := off + int64(n)
		if at >= r.size {
			return n, io.EOF
		}
		k := at / mediaChunk
		b, err := r.chunk(k)
		if err != nil {
			return n, err
		}
		i := int(at - k*mediaChunk)
		if i >= len(b) {
			return n, io.ErrUnexpectedEOF
		}
		n += copy(p[n:], b[i:])
	}
	return n, nil
}

// buffered returns how much of the resource has been read: the end of the
// furthest range.
func (r *mediaResource) buffered() int64 {
	if r.whole != nil {
		return r.size
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.read
}

// head returns the resource's first bytes (for sniffing).
func (r *mediaResource) head(n int) []byte {
	// A range response can already contain the entire resource (in
	// particular a short playlist). Do not request it a second time.
	if r.size >= 0 && int64(n) > r.size {
		n = int(r.size)
	}
	b := make([]byte, n)
	k, _ := r.ReadAt(b, 0)
	return b[:k]
}

// close stops the resource's requests.
func (r *mediaResource) close() { r.cancel() }
