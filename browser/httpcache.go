package browser

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The HTTP cache (Options.Cache): a private cache, as a browser's (RFC
// 9111), which keeps the responses to GET requests that may be reused and
// answers later requests with them while they are fresh, or after the
// server confirmed them (a conditional request answered 304 Not
// Modified). It sits below the page's loaders, so documents, scripts,
// style sheets, images, fonts, fetch() and XHR all go through it, and
// above the cookies: a response from the cache sets none, as Chrome
// stores responses without their cookies.
//
// As in Chrome:
//   - entries are partitioned by the site of the document that makes the
//     request (Chrome keys them by the top frame's and the frame's sites),
//     so a page can't tell from timing what another site loaded;
//   - a response without explicit freshness that has a Last-Modified date
//     stays fresh for a tenth of its age then (heuristic freshness), and
//     permanent redirects (301, 308) and 300, 410 stay fresh indefinitely;
//   - concurrent requests for the same entry wait for the first one (the
//     cache lock), so an image the page and the painter ask for at once
//     is downloaded once;
//   - a stale response with stale-while-revalidate (RFC 5861) answers
//     at once while it is within that window, and the cache revalidates
//     it in the background, once at a time, for the next request;
//   - fetch()'s cache modes are honored, and a reload revalidates the
//     document;
//   - the cache has a size, beyond which the entries used least recently
//     go (Options.CacheSize), and an entry takes at most an eighth of it.
type httpCache struct {
	log   *slog.Logger
	fsys  CacheFS
	limit int64

	mu           sync.Mutex
	index        map[string]cacheIndexEntry // by file name, changes only while scanning
	scanning     chan struct{}              // non-nil until the first disk index has been merged
	size         int64
	inflight     map[string]cacheFlight // the requests that fetch an entry
	revalidating map[string]bool        // the entries revalidated in the background
	forgotten    map[string]time.Time   // when forget was called, by cacheWhere

	ctx    context.Context // canceled when the browser closes (close)
	cancel context.CancelFunc
	bg     sync.WaitGroup // the background revalidations
}

type cacheFlight struct {
	done     chan struct{}
	prefetch context.CancelFunc
}

type cacheIndexEntry struct {
	size  int64
	used  time.Time
	where string // cacheWhere, "" for a file of an earlier run until forget needs it
}

// defaultCacheSize is the size of the HTTP cache unless
// Options.CacheSize says otherwise.
const defaultCacheSize = 256 << 20

// revalidateTimeout bounds a background revalidation.
const revalidateTimeout = 30 * time.Second

func newHTTPCache(fsys CacheFS, limit int64) *httpCache {
	if limit <= 0 {
		limit = defaultCacheSize
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &httpCache{fsys: fsys, limit: limit, inflight: map[string]cacheFlight{}, revalidating: map[string]bool{},
		ctx: ctx, cancel: cancel}
}

// close stops the background revalidations.
func (c *httpCache) close() {
	c.cancel()
	c.mu.Lock()
	done := c.scanning
	c.mu.Unlock()
	if done != nil {
		<-done // release the directory before its owner closes it
	}
}

// cacheRequest is how a request uses the cache: its partition, and the
// fetch cache mode ("" is "default").
type cacheRequest struct {
	partition string
	mode      string
	stream    bool // the body is read as it arrives
	prefetch  context.CancelFunc
}

type cacheCtxKey struct{}

// withCache marks a request's context for the cache: requests without the
// mark (WebSockets, event streams, downloads) pass it by.
func withCache(ctx context.Context, cr cacheRequest) context.Context {
	return context.WithValue(ctx, cacheCtxKey{}, cr)
}

// cachePartition is the partition of request r's entries: the site of the
// document that makes it, or for a top-level navigation the site it goes
// to ("" when there is none: the request passes the cache by), and
// whether it goes without cookies, whose responses Chrome keeps apart.
func cachePartition(r resourceRequest) string {
	var u *url.URL
	switch {
	case r.dest == "document":
		u = r.url
	case r.initiator != nil:
		u = r.initiator
	case r.client != nil && r.client.url != nil:
		u = r.client.url
	}
	if u == nil || u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	site := u.Scheme + "://" + registrable(u.Hostname())
	if r.noCookie {
		site += credentialless
	}
	return site
}

// credentialless ends the partition of responses to requests without cookies.
const credentialless = " _cn"

var errCacheMiss = errors.New("only-if-cached: not in the cache")

// only-if-cached also forbids network access for requests that bypass
// storage (for example ranges and requests without a cache partition).
func (cr cacheRequest) bypass(req *http.Request, next http.RoundTripper) (*http.Response, error) {
	if cr.mode == "only-if-cached" {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, errCacheMiss
	}
	return next.RoundTrip(req)
}

// cacheTransport is the round tripper with the cache in front of next.
type cacheTransport struct {
	cache *httpCache
	next  http.RoundTripper
}

func (t *cacheTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cr, ok := req.Context().Value(cacheCtxKey{}).(cacheRequest)
	if !ok || cr.partition == "" || req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return cr.bypass(req, t.next)
	}
	return t.cache.roundTrip(req, cr, t.next)
}

// storedResponse is an entry: the response and what it was stored for.
type storedResponse struct {
	Key          string      `json:"key"`
	Status       string      `json:"status"`
	StatusCode   int         `json:"code"`
	Header       http.Header `json:"header"`
	Vary         http.Header `json:"vary,omitempty"` // the request's values of the headers Vary names
	RequestTime  time.Time   `json:"requested"`
	ResponseTime time.Time   `json:"responded"`
	BodySize     int         `json:"size"`
	body         []byte
	fileSize     int64 // encoded size on a hit, including metadata
}

const cacheMagic = "scouthc1"

// write stores the same format on disk and in memory. A disk write can
// send the immutable body straight to the temporary file.
func (s *storedResponse) write(fsys CacheFS, name string) (int64, error) {
	meta, err := json.Marshal(s)
	if err != nil {
		return 0, err
	}
	n := len(cacheMagic) + 4 + len(meta)
	size := int64(n) + int64(len(s.body))
	disk, ok := fsys.(*dirCache)
	if !ok {
		n += len(s.body)
	}
	b := make([]byte, 0, n)
	b = append(b, cacheMagic...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(meta)))
	b = append(b, meta...)
	if ok {
		return size, disk.writeParts(name, 0o600, b, s.body)
	}
	b = append(b, s.body...)
	if m, ok := fsys.(*memCache); ok {
		return size, m.writeOwned(name, b, 0o600)
	}
	return size, fsys.WriteFile(name, b, 0o600)
}

func decodeStored(b []byte) (*storedResponse, error) {
	if len(b) < len(cacheMagic)+4 || string(b[:len(cacheMagic)]) != cacheMagic {
		return nil, errors.New("not a cache entry")
	}
	b = b[len(cacheMagic):]
	n := int(binary.BigEndian.Uint32(b))
	b = b[4:]
	if n < 0 || n > len(b) {
		return nil, errors.New("truncated cache entry")
	}
	s := &storedResponse{fileSize: int64(len(cacheMagic) + 4 + len(b))}
	if err := json.Unmarshal(b[:n], s); err != nil {
		return nil, err
	}
	s.body = b[n:]
	if len(s.body) != s.BodySize {
		return nil, errors.New("truncated cache entry")
	}
	return s, nil
}

// cacheKey is the key of a request's entry, and the name of its file.
func cacheKey(req *http.Request, partition string) (key, name string) {
	u := *req.URL
	u.Fragment, u.RawFragment = "", ""
	key = partition + " " + u.String()
	sum := sha256.Sum256([]byte(key))
	return key, hex.EncodeToString(sum[:])
}

func (c *httpCache) roundTrip(req *http.Request, cr cacheRequest, next http.RoundTripper) (*http.Response, error) {
	key, name := cacheKey(req, cr.partition)
	if req.Method != http.MethodGet {
		res, err := cr.bypass(req, next)
		if err == nil && req.Method != http.MethodHead && res.StatusCode < 400 {
			c.remove(name) // (an unsafe method changed what the URL has)
		}
		return res, err
	}
	reqCC := parseCacheControl(req.Header.Values("Cache-Control"))
	_, noStore := reqCC["no-store"]
	if noStore || cr.mode == "no-store" || bypassesCache(req) {
		return cr.bypass(req, next)
	}
	// the cache lock: one request at a time fetches an entry
	if err := c.lock(req.Context(), name, cr.prefetch); err != nil {
		return nil, err
	}
	unlock := sync.OnceFunc(func() { c.unlock(name) })
	streaming := false // the body's end unlocks
	defer func() {
		if !streaming {
			unlock()
		}
	}()

	var stored *storedResponse
	if cr.mode != "reload" && !pragmaNoCache(req.Header, reqCC) {
		stored = c.load(name, key, req)
	}
	now := time.Now()
	if stored != nil {
		_, noCache := reqCC["no-cache"]
		fresh := !noCache && cr.mode != "no-cache" && stored.fresh(now, reqCC)
		if fresh || cr.mode == "force-cache" || cr.mode == "only-if-cached" {
			c.remember(name, stored, stored.fileSize)
			return stored.response(req), nil
		}
		if cr.prefetch == nil && cr.mode == "" && len(reqCC) == 0 && stored.staleWhileRevalidate(now) {
			c.remember(name, stored, stored.fileSize)
			res := stored.response(req)
			c.revalidate(req, name, key, stored, next)
			return res, nil
		}
	}
	if cr.mode == "only-if-cached" {
		return nil, errCacheMiss
	}
	out := req
	if stored != nil && stored.validatable() {
		// a conditional request: the server answers 304 if it is unchanged
		out = req.Clone(req.Context())
		if etag := stored.Header.Get("ETag"); etag != "" {
			out.Header.Set("If-None-Match", etag)
		}
		if lm := stored.Header.Get("Last-Modified"); lm != "" {
			out.Header.Set("If-Modified-Since", lm)
		}
	}
	sent := time.Now()
	res, err := next.RoundTrip(out)
	if err != nil {
		return nil, err
	}
	received := time.Now()
	if stored != nil && out != req && res.StatusCode == http.StatusNotModified {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		res.Body.Close()
		stored.update(res.Header, sent, received)
		c.store(name, stored)
		return stored.response(req), nil
	}
	if (cr.prefetch != nil || cr.stream && (res.StatusCode < 300 || res.StatusCode > 399)) && storable(res) {
		// the page gets the body as it comes; it is stored at its end
		streaming = true
		timer := time.AfterFunc(cacheLockTimeout, unlock)
		head := *res
		head.Header = res.Header.Clone() // (the page's may change)
		limit := c.limit / 8
		if cr.prefetch != nil {
			limit = min(limit, maxPrefetchBytes)
		}
		res.Body = &storingBody{ReadCloser: res.Body, limit: limit, end: func(body []byte, complete bool) {
			defer unlock()
			timer.Stop()
			if complete {
				c.storeBody(name, key, req, &head, body, sent, received)
			}
		}}
		return res, nil
	}
	return c.maybeStore(name, key, req, res, sent, received), nil
}

// cacheLockTimeout is how long a response that is still arriving keeps
// other requests for it waiting (Chrome's is as long).
const cacheLockTimeout = 20 * time.Second

// storingBody is a response body that is kept while it is read. end is
// called once: with all of it, or when it is closed before, or turns out
// too large.
type storingBody struct {
	io.ReadCloser
	limit int64
	body  []byte
	end   func(body []byte, complete bool)
}

func (s *storingBody) Read(p []byte) (int, error) {
	n, err := s.ReadCloser.Read(p)
	if s.end != nil {
		if s.body = append(s.body, p[:n]...); int64(len(s.body)) > s.limit || err != nil && err != io.EOF {
			s.finish(false)
		} else if err == io.EOF {
			s.finish(true)
		}
	}
	return n, err
}

func (s *storingBody) Close() error {
	s.finish(false)
	return s.ReadCloser.Close()
}

func (s *storingBody) finish(complete bool) {
	if s.end != nil {
		end, body := s.end, s.body
		s.end, s.body = nil, nil
		end(body, complete)
	}
}

// revalidate revalidates a stale entry in the background, unless that is
// under way: it is updated (a 304), replaced (a response that may be
// stored), or removed (one that may not); a server error leaves it.
func (c *httpCache) revalidate(req *http.Request, name, key string, stored *storedResponse, next http.RoundTripper) {
	c.mu.Lock()
	if c.revalidating[name] || c.ctx.Err() != nil {
		c.mu.Unlock()
		return
	}
	c.revalidating[name] = true
	c.bg.Add(1)
	c.mu.Unlock()
	// (the request's cookie settings, not its cancellation: the page may
	// go before the answer comes)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), revalidateTimeout)
	stop := context.AfterFunc(c.ctx, cancel)
	out := req.Clone(ctx)
	conditional := stored.validatable()
	if etag := stored.Header.Get("ETag"); etag != "" {
		out.Header.Set("If-None-Match", etag)
	}
	if lm := stored.Header.Get("Last-Modified"); lm != "" {
		out.Header.Set("If-Modified-Since", lm)
	}
	s := *stored
	s.Header = stored.Header.Clone()
	// A 304 stores the original bytes again. The page can already
	// be using its private copy as a mutable ArrayBuffer by then.
	if conditional {
		s.body = slices.Clone(s.body)
	} else {
		s.body = nil
	}
	go func() {
		defer c.bg.Done()
		defer func() {
			if v := recover(); v != nil && c.log != nil {
				c.log.Error("scout: cache revalidation failed", "panic", v, "stack", string(debug.Stack()))
			}
		}()
		defer func() {
			c.mu.Lock()
			delete(c.revalidating, name)
			c.mu.Unlock()
		}()
		defer cancel()
		defer stop()
		sent := time.Now()
		res, err := next.RoundTrip(out)
		if err != nil {
			return
		}
		received := time.Now()
		if conditional && res.StatusCode == http.StatusNotModified {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
			res.Body.Close()
			s.update(res.Header, sent, received)
			c.store(name, &s)
			return
		}
		if !storable(res) {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
			res.Body.Close()
			if res.StatusCode < 500 {
				c.remove(name)
			}
			return
		}
		res = c.maybeStore(name, key, out, res, sent, received)
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}()
}

// bypassesCache reports whether a request passes the cache by: one the
// page made conditional itself, a range request, or one with credentials
// of its own.
func bypassesCache(req *http.Request) bool {
	for _, h := range []string{"If-None-Match", "If-Modified-Since", "If-Match", "If-Unmodified-Since", "If-Range", "Range", "Authorization"} {
		if req.Header.Get(h) != "" {
			return true
		}
	}
	return false
}

func pragmaNoCache(h http.Header, cc map[string]string) bool {
	if _, ok := cc["no-cache"]; ok {
		return true
	}
	return len(cc) == 0 && strings.EqualFold(strings.TrimSpace(h.Get("Pragma")), "no-cache")
}

func (c *httpCache) lock(ctx context.Context, name string, prefetch context.CancelFunc) error {
	for {
		c.mu.Lock()
		f := c.inflight[name]
		if f.done == nil {
			c.inflight[name] = cacheFlight{make(chan struct{}), prefetch}
			c.mu.Unlock()
			return nil
		}
		c.mu.Unlock()
		if prefetch == nil && f.prefetch != nil {
			// The page needs this resource now. A low priority hint
			// must not keep a foreground request waiting for its body.
			f.prefetch()
		}
		select {
		case <-f.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (c *httpCache) unlock(name string) {
	c.mu.Lock()
	ch := c.inflight[name].done
	delete(c.inflight, name)
	c.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

// load reads the entry of a request, nil when there is none that matches
// it (its Vary headers).
func (c *httpCache) load(name, key string, req *http.Request) *storedResponse {
	b, err := fs.ReadFile(c.fsys, name)
	if err != nil {
		return nil
	}
	s, err := decodeStored(b)
	if err != nil || s.Key != key {
		c.remove(name)
		return nil
	}
	for h, vs := range s.Vary {
		if h == "*" || !slices.Equal(req.Header.Values(h), vs) {
			return nil
		}
	}
	return s
}

// maybeStore stores res if it may be reused, and returns the response to
// give the page (its body read, when stored).
func (c *httpCache) maybeStore(name, key string, req *http.Request, res *http.Response, sent, received time.Time) *http.Response {
	if !storable(res) {
		return res
	}
	limit := c.limit / 8
	body, err := readResponseBody(res, limit+1)
	if err != nil || int64(len(body)) > limit {
		// Replay the prefix and any terminal error. A second read
		// of a cut-off response may only report a clean EOF.
		var rest io.Reader = res.Body
		if err != nil {
			rest = readFailure{err}
		}
		res.Body = readCloser{io.MultiReader(bytes.NewReader(body), rest), res.Body}
		return res
	}
	res.Body.Close()
	c.storeBody(name, key, req, res, body, sent, received)
	res.Body = newBufferedBody(body)
	return res
}

// storeBody stores res, whose body is body.
func (c *httpCache) storeBody(name, key string, req *http.Request, res *http.Response, body []byte, sent, received time.Time) {
	h := res.Header.Clone()
	for _, k := range []string{"Set-Cookie", "Set-Cookie2", "Connection", "Keep-Alive", "Transfer-Encoding", "Trailer", "Upgrade", "Proxy-Connection"} {
		h.Del(k)
	}
	var vary http.Header
	for _, v := range res.Header.Values("Vary") {
		for f := range strings.SplitSeq(v, ",") {
			f = http.CanonicalHeaderKey(strings.TrimSpace(f))
			if f == "" {
				continue
			}
			if vary == nil {
				vary = http.Header{}
			}
			vary[f] = req.Header.Values(f)
		}
	}
	c.store(name, &storedResponse{Key: key, Status: res.Status, StatusCode: res.StatusCode, Header: h, Vary: vary,
		RequestTime: sent, ResponseTime: received, BodySize: len(body), body: body})
}

type readCloser struct {
	io.Reader
	io.Closer
}

type readFailure struct{ err error }

func (f readFailure) Read([]byte) (int, error) { return 0, f.err }

// storable reports whether a response to a GET may be stored: one whose
// status a cache understands, that it may reuse for some time or
// revalidate, and that does not forbid it.
func storable(res *http.Response) bool {
	cc := parseCacheControl(res.Header.Values("Cache-Control"))
	if _, ok := cc["no-store"]; ok {
		return false
	}
	for _, v := range res.Header.Values("Vary") {
		if strings.TrimSpace(v) == "*" {
			return false
		}
	}
	explicit := cc["max-age"] != "" || res.Header.Get("Expires") != ""
	switch res.StatusCode {
	case 200, 203, 204, 300, 301, 308, 404, 405, 410, 414, 501:
		return explicit || res.Header.Get("ETag") != "" || res.Header.Get("Last-Modified") != "" ||
			res.StatusCode == 300 || res.StatusCode == 301 || res.StatusCode == 308 || res.StatusCode == 410
	case 302, 307:
		return explicit
	}
	return false
}

// store writes an entry, and evicts the entries used least recently while
// the cache is over its size.
func (c *httpCache) store(name string, s *storedResponse) {
	size, err := s.write(c.fsys, name)
	if err == nil {
		c.remember(name, s, size)
	}
}

// remember accounts for a hit or replacement. Both paths know the file
// size, even if the directory scan has yet to reach this entry.
func (c *httpCache) remember(name string, s *storedResponse, size int64) {
	c.mu.Lock()
	c.loadIndex()
	e := c.index[name]
	if e.where == "" {
		e.where = cacheWhere(s.Key)
	}
	if at, ok := c.forgotten[e.where]; ok && !s.RequestTime.After(at) {
		c.mu.Unlock()
		c.remove(name) // (asked for before)
		return
	}
	defer c.mu.Unlock()
	c.size += size - e.size
	e.size, e.used = size, time.Now()
	c.index[name] = e
	if c.scanning == nil {
		c.evict(name)
	}
}

// cacheWhere is the partition and origin of the entry with a key, with or
// without cookies.
func cacheWhere(key string) string {
	if i := strings.LastIndexByte(key, ' '); i >= 0 {
		if u, err := url.Parse(key[i+1:]); err == nil {
			return strings.TrimSuffix(key[:i], credentialless) + " " + urlOrigin(u)
		}
	}
	return "-"
}

// forget removes an origin's entries in the partitions. A response to a
// request that is on its way is not stored (Clear-Site-Data).
func (c *httpCache) forget(origin string, partitions ...string) {
	where := make([]string, 0, len(partitions))
	for _, p := range partitions {
		where = append(where, strings.TrimSuffix(p, credentialless)+" "+origin)
	}
	c.mu.Lock()
	if c.forgotten == nil {
		c.forgotten = map[string]time.Time{}
	}
	now := time.Now()
	for _, w := range where {
		c.forgotten[w] = now
	}
	c.loadIndex()
	for c.scanning != nil {
		done := c.scanning
		c.mu.Unlock()
		<-done
		c.mu.Lock()
	}
	var old []string
	for name, e := range c.index {
		if e.where == "" {
			old = append(old, name)
		}
	}
	c.mu.Unlock()
	found := make([]string, len(old))
	for i, name := range old {
		found[i] = cacheWhere(c.readKey(name))
	}
	c.mu.Lock()
	for i, name := range old {
		if e, ok := c.index[name]; ok {
			e.where = found[i]
			c.index[name] = e
		}
	}
	var gone []string
	for name, e := range c.index {
		if slices.Contains(where, e.where) {
			gone = append(gone, name)
		}
	}
	c.mu.Unlock()
	for _, name := range gone {
		c.remove(name)
	}
}

// readKey is the key of the entry in a file ("" if it has none), read without
// the body.
func (c *httpCache) readKey(name string) string {
	f, err := c.fsys.Open(name)
	if err != nil {
		return ""
	}
	defer f.Close()
	head := make([]byte, len(cacheMagic)+4)
	if _, err := io.ReadFull(f, head); err != nil || string(head[:len(cacheMagic)]) != cacheMagic {
		return ""
	}
	n := binary.BigEndian.Uint32(head[len(cacheMagic):])
	if n > 1<<20 {
		return ""
	}
	meta := make([]byte, n)
	if _, err := io.ReadFull(f, meta); err != nil {
		return ""
	}
	var s struct{ Key string }
	_ = json.Unmarshal(meta, &s)
	return s.Key
}

func (c *httpCache) evict(name string) {
	if c.size <= c.limit {
		return
	}
	// down to nine tenths, the entries used least recently first
	names := make([]string, 0, len(c.index))
	for n := range c.index {
		names = append(names, n)
	}
	slices.SortFunc(names, func(a, b string) int { return c.index[a].used.Compare(c.index[b].used) })
	for _, n := range names {
		if c.size <= c.limit/10*9 {
			break
		}
		if _, busy := c.inflight[n]; busy || n == name {
			continue
		}
		if err := c.fsys.Remove(n); err == nil || errors.Is(err, fs.ErrNotExist) {
			c.size -= c.index[n].size
			delete(c.index, n)
		}
	}
}

// loadIndex starts on first use. Only eviction needs the full directory.
// A hit or a new response can be returned while the disk scan runs.
func (c *httpCache) loadIndex() {
	if c.index != nil {
		return
	}
	if _, disk := c.fsys.(*dirCache); !disk {
		c.index, c.size = c.readIndex()
		return
	}
	c.index = map[string]cacheIndexEntry{}
	if c.ctx.Err() != nil {
		return
	}
	c.scanning = make(chan struct{})
	go c.scanDisk()
}

func (c *httpCache) scanDisk() {
	index, size := c.readIndex()
	c.mu.Lock()
	defer func() {
		close(c.scanning)
		c.scanning = nil
		c.mu.Unlock()
	}()
	if c.ctx.Err() != nil {
		return
	}
	// A request made during the scan has newer information than the
	// directory snapshot, including the last-use time of a cache hit.
	for name, e := range c.index {
		size -= index[name].size
		if e.size == 0 {
			delete(index, name)
		} else {
			index[name] = e
		}
	}
	c.index, c.size = index, size+c.size
	c.evict("")
}

func (c *httpCache) readIndex() (map[string]cacheIndexEntry, int64) {
	entries, _ := fs.ReadDir(c.fsys, ".")
	index := make(map[string]cacheIndexEntry, len(entries))
	var size int64
	for _, e := range entries {
		if c.ctx.Err() != nil {
			break
		}
		if e.IsDir() || len(e.Name()) != 64 {
			continue
		}
		info, err := e.Info()
		if err != nil || info.Size() <= 0 {
			continue
		}
		index[e.Name()] = cacheIndexEntry{size: info.Size(), used: info.ModTime()}
		size += info.Size()
	}
	return index, size
}

func (c *httpCache) remove(name string) {
	_ = c.fsys.Remove(name)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.size -= c.index[name].size
	if c.scanning != nil {
		c.index[name] = cacheIndexEntry{} // invalidate the pending directory entry
	} else {
		delete(c.index, name)
	}
}

// response is the stored response as the answer to req.
func (s *storedResponse) response(req *http.Request) *http.Response {
	return &http.Response{
		Status: s.Status, StatusCode: s.StatusCode, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: s.Header.Clone(), Body: newBufferedBody(s.body), ContentLength: int64(len(s.body)),
		Request: req,
	}
}

// update takes the headers of a 304 answer to a revalidation.
func (s *storedResponse) update(h http.Header, sent, received time.Time) {
	for k, vs := range h {
		switch http.CanonicalHeaderKey(k) {
		case "Content-Length", "Content-Encoding", "Transfer-Encoding", "Content-Range", "Set-Cookie", "Set-Cookie2", "Connection", "Keep-Alive":
			continue
		}
		s.Header[k] = slices.Clone(vs)
	}
	s.RequestTime, s.ResponseTime = sent, received
}

// validatable reports whether the server can confirm the stored response.
func (s *storedResponse) validatable() bool {
	return s.Header.Get("ETag") != "" || s.Header.Get("Last-Modified") != ""
}

// fresh reports whether the stored response may answer a request with
// Cache-Control directives reqCC without the server (RFC 9111 §4.2).
func (s *storedResponse) fresh(now time.Time, reqCC map[string]string) bool {
	cc := parseCacheControl(s.Header.Values("Cache-Control"))
	if _, ok := cc["no-cache"]; ok {
		return false
	}
	lifetime := s.lifetime(cc)
	age := s.age(now)
	if v, ok := reqCC["max-age"]; ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			lifetime = min(lifetime, time.Duration(n)*time.Second)
		}
	}
	if v, ok := reqCC["min-fresh"]; ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			age += time.Duration(n) * time.Second
		}
	}
	return age < lifetime
}

// staleWhileRevalidate reports whether the stale response may answer a
// request while the cache revalidates it (RFC 5861): its age is within its
// stale-while-revalidate window past its lifetime, and nothing asks for a
// revalidation first (no-cache, must-revalidate).
func (s *storedResponse) staleWhileRevalidate(now time.Time) bool {
	cc := parseCacheControl(s.Header.Values("Cache-Control"))
	v, ok := cc["stale-while-revalidate"]
	if !ok {
		return false
	}
	for _, d := range []string{"no-cache", "must-revalidate", "proxy-revalidate"} {
		if _, ok := cc[d]; ok {
			return false
		}
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return false
	}
	return s.age(now) < s.lifetime(cc)+time.Duration(min(n, 1<<31))*time.Second
}

// lifetime is the freshness lifetime of the stored response.
func (s *storedResponse) lifetime(cc map[string]string) time.Duration {
	if v, ok := cc["max-age"]; ok {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return 0
		}
		return time.Duration(min(n, 1<<31)) * time.Second
	}
	date := s.date()
	if v := s.Header.Get("Expires"); v != "" {
		exp, err := http.ParseTime(v)
		if err != nil {
			return 0 // (an invalid date, "0" often: expired)
		}
		return max(0, exp.Sub(date))
	}
	if _, ok := cc["must-revalidate"]; ok {
		return 0
	}
	switch s.StatusCode {
	case 300, 301, 308, 410:
		return 1 << 62 // implicitly fresh (Chrome)
	case 200, 203, 206:
		if lm, err := http.ParseTime(s.Header.Get("Last-Modified")); err == nil && date.After(lm) {
			return date.Sub(lm) / 10 // heuristic freshness
		}
	}
	return 0
}

// date is the response's Date, else when it was received.
func (s *storedResponse) date() time.Time {
	if d, err := http.ParseTime(s.Header.Get("Date")); err == nil {
		return d
	}
	return s.ResponseTime
}

// age is the current age of the stored response (RFC 9111 §4.2.3).
func (s *storedResponse) age(now time.Time) time.Duration {
	apparent := max(0, s.ResponseTime.Sub(s.date()))
	var ageValue time.Duration
	if n, err := strconv.ParseInt(strings.TrimSpace(s.Header.Get("Age")), 10, 64); err == nil && n > 0 {
		ageValue = time.Duration(n) * time.Second
	}
	corrected := ageValue + s.ResponseTime.Sub(s.RequestTime)
	return max(apparent, corrected) + now.Sub(s.ResponseTime)
}

// parseCacheControl parses Cache-Control directives: lowercase names, and
// their values unquoted.
func parseCacheControl(values []string) map[string]string {
	out := map[string]string{}
	for _, v := range values {
		for d := range strings.SplitSeq(v, ",") {
			d = strings.TrimSpace(d)
			if d == "" {
				continue
			}
			name, val, _ := strings.Cut(d, "=")
			name = strings.ToLower(strings.TrimSpace(name))
			val = strings.Trim(strings.TrimSpace(val), `"`)
			if _, ok := out[name]; !ok {
				out[name] = val
			}
		}
	}
	return out
}
