package browser

import (
	"context"
	"image"
	"net/url"
	"slices"
	"sync"
	"time"
)

// imageLoader fetches the images a document shows for a Renderer or a
// Compositor, in the background, and adds them to the document as they
// arrive: a frame merges those that arrived since the frame before
// (merge), and the loader calls onChange when one has, for a frame to show
// it. It fetches the images nearest the viewport first, as Chrome raises
// the priority of the images in view after layout, and keeps that order
// as the viewport scrolls (update). A slow image holds back none of the
// others.
type imageLoader struct {
	page     *Page
	onChange func()

	mu       sync.Mutex // the fetches, from their goroutines
	doc      *Context   // the document the images are for
	gen      int        // bumped for another document: older fetches are dropped
	want     map[string]*imageWant
	queue    []string // the URLs to fetch, nearest the viewport first
	workers  int      // the goroutines fetching them
	ready    map[string]image.Image
	failed   map[string]bool // (for good: painting shows them as broken)
	lost     []string        // failed since the last merge
	merged   bool            // images were added to the document since takeMerged
	fontWait bool            // waiting for the document's fonts (watchFonts)
}

// imageWant is an image the document shows that is not loaded.
type imageWant struct {
	ctxs    []*Context // the documents that show it (the page's and its frames')
	req     resourceRequest
	use     imageUse // how they show it, nearest the viewport
	started bool     // a goroutine fetches it
	// shared is the download of an img element or of the speculative
	// parser, which painting takes when it can decode it
	shared *imgPrefetch
}

// imageWorkers is how many images a loader fetches at once.
const imageWorkers = 12

// lazyImageMargin is how near the viewport an img with loading=lazy comes
// before painting fetches it, in CSS px: Chrome's margin for images on a
// fast connection (lazyLoadingImageMarginPx4G).
const lazyImageMargin = 1250

// imageTimeout bounds the download of one image.
const imageTimeout = 30 * time.Second

func newImageLoader(p *Page, onChange func()) imageLoader {
	return imageLoader{page: p, onChange: onChange}
}

// watchFonts starts loading the fonts c's document asked for and calls
// onChange once they have loaded.
func (l *imageLoader) watchFonts(c *Context) {
	waits := c.fontsPending()
	if len(waits) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fontWait {
		return // (a watch is on: it will ask for the frame that shows them)
	}
	l.fontWait = true
	go func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-l.page.closed:
				cancel()
			case <-ctx.Done():
			}
		}()
		waitFonts(ctx, waits)
		l.mu.Lock()
		l.fontWait = false
		l.mu.Unlock()
		if ctx.Err() == nil && l.onChange != nil {
			l.onChange()
		}
	}()
}

// takeMerged reports whether images were added to the document since it
// was called before.
func (l *imageLoader) takeMerged() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.merged
	l.merged = false
	return m
}

// reset forgets the fetches for another document, c (they are dropped).
// l.mu is held.
func (l *imageLoader) reset(c *Context) {
	l.doc = c
	l.gen++
	l.want, l.queue, l.workers = map[string]*imageWant{}, nil, 0
	l.ready, l.failed, l.lost = map[string]image.Image{}, map[string]bool{}, nil
}

// update brings the fetches up to date with what c's document and its
// frames show, on the event loop: the images they show that are not loaded
// are fetched, nearest the viewport first. changed is false when neither
// the layout nor the scroll position changed in the document or its
// frames since the last update.
func (l *imageLoader) update(c *Context, changed bool) {
	l.mu.Lock()
	if c != l.doc {
		l.reset(c)
		changed = true
	}
	idle := len(l.queue) == 0
	l.mu.Unlock()
	if !changed && idle {
		return
	}
	l.watchFonts(c)

	shown := map[string]*imageWant{}
	var order []string // (document order, among equals)
	var walk func(c *Context, off float64, depth int)
	walk = func(c *Context, off float64, depth int) {
		c.missingImages(func(u string, use imageUse) {
			use.dist += off
			if use.lazy && use.dist > lazyImageMargin {
				return // (until the viewport comes near)
			}
			w := shown[u]
			if w == nil {
				w = &imageWant{use: use}
				shown[u] = w
				order = append(order, u)
			}
			w.ctxs = append(w.ctxs, c)
			w.use.layout = w.use.layout || use.layout
			w.use.img = w.use.img || use.img
			w.use.dist = min(w.use.dist, use.dist)
			w.use.lazy = w.use.lazy && use.lazy
		})
		if depth+1 >= maxPaintedFrameDepth {
			return
		}
		vw, vh := c.viewport()
		for _, f := range c.childFrames() {
			if f.ctx == nil || f.ctx.disposed {
				continue
			}
			if b := c.lyBox(f.element); b != nil {
				r := c.toViewport(b, b.BorderBox())
				walk(f.ctx, off+max(0, -(r.x+r.w), r.x-vw)+max(0, -(r.y+r.h), r.y-vh), depth+1)
			}
		}
	}
	walk(c, 0, 0)

	l.mu.Lock()
	defer l.mu.Unlock()
	if c != l.doc {
		return
	}
	for _, u := range order {
		w := shown[u]
		if l.failed[u] {
			continue
		}
		if cur := l.want[u]; cur != nil {
			// (one fetching keeps its documents: they get it all the same)
			if !cur.started {
				cur.ctxs, cur.use = w.ctxs, w.use
			}
			continue
		}
		pu, ok := paintableURL(u)
		if !ok {
			l.failed[u] = true
			continue
		}
		w.req = w.ctxs[0].paintRequest(pu, w.use.node)
		for _, c := range w.ctxs {
			if f := c.imgShared[u]; f != nil {
				w.shared = f
				delete(c.imgShared, u)
				break
			}
		}
		l.want[u] = w
		l.queue = append(l.queue, u)
	}
	// what is no longer shown waits until it is again
	l.queue = slices.DeleteFunc(l.queue, func(u string) bool {
		if shown[u] == nil {
			delete(l.want, u)
			return true
		}
		return false
	})
	slices.SortStableFunc(l.queue, func(a, b string) int {
		da, db := l.want[a].use.dist, l.want[b].use.dist
		switch {
		case da < db:
			return -1
		case da > db:
			return 1
		}
		return 0
	})
	for l.workers < imageWorkers && l.workers < len(l.queue) {
		l.workers++
		go l.work(l.gen)
	}
}

// paintableURL parses the URL of an image to paint, and reports whether
// painting fetches it.
func paintableURL(u string) (*url.URL, bool) {
	pu, err := url.Parse(u)
	if err != nil {
		return nil, false
	}
	switch pu.Scheme {
	case "data", "http", "https", "file", "blob":
		return pu, true
	}
	return nil, false
}

// work fetches the images queued for generation gen, one after the other,
// until none is left.
func (l *imageLoader) work(gen int) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-l.page.closed:
			cancel()
		case <-ctx.Done():
		}
	}()
	for {
		l.mu.Lock()
		if gen != l.gen || len(l.queue) == 0 || ctx.Err() != nil {
			if gen == l.gen {
				l.workers--
			}
			l.mu.Unlock()
			return
		}
		u := l.queue[0]
		l.queue = l.queue[1:]
		w := l.want[u]
		w.started = true
		l.mu.Unlock()

		var im image.Image
		fctx, fcancel := context.WithTimeout(ctx, imageTimeout)
		if w.shared != nil {
			im = sharedImage(fctx, u, w.shared)
		}
		if im == nil {
			im = l.page.fetchImage(fctx, w.req)
		}
		fcancel()

		l.mu.Lock()
		if gen == l.gen {
			if im != nil {
				l.ready[u] = im
			} else if ctx.Err() == nil {
				l.lost = append(l.lost, u)
			}
		}
		l.mu.Unlock()
		if gen == l.gen && l.onChange != nil {
			l.onChange()
		}
	}
}

// merge adds the images that arrived since the frame before to the
// documents that show them, on the event loop, as a frame starts: a
// layout that their sizes change is updated (the img elements that show
// them, or the whole layout when something else does). The documents of
// images that failed paint them as broken.
func (l *imageLoader) merge(c *Context) {
	l.mu.Lock()
	if c != l.doc || len(l.ready) == 0 && len(l.lost) == 0 {
		l.mu.Unlock()
		return
	}
	type arrival struct {
		u  string
		im image.Image
		w  *imageWant
	}
	var got []arrival
	for u, im := range l.ready {
		got = append(got, arrival{u, im, l.want[u]})
		delete(l.want, u)
	}
	clear(l.ready)
	failed := map[string]bool{}
	var failedIn []*Context
	for _, u := range l.lost {
		failed[u] = true
		l.failed[u] = true
		if w := l.want[u]; w != nil {
			failedIn = append(failedIn, w.ctxs...)
		}
		delete(l.want, u)
	}
	l.lost = nil
	l.mu.Unlock()

	now := time.Now()
	touched := map[*Context]bool{}
	for _, a := range got {
		for _, c := range a.w.ctxs {
			if c.disposed {
				continue
			}
			ly := c.lyState()
			if _, ok := ly.images[a.u]; ok {
				continue
			}
			if ly.images == nil {
				ly.images = map[string]image.Image{}
			}
			ly.installImage(a.u, a.im, now)
			ly.imageRevision++
			touched[c] = true
			c.imageSized(a.u, a.w.use)
		}
	}
	added := len(touched) > 0
	for _, c := range failedIn {
		touched[c] = true
	}
	for c := range touched {
		if !c.disposed {
			c.settleKeptImages(failed)
		}
	}
	if added {
		l.mu.Lock()
		l.merged = true
		l.mu.Unlock()
	}
}

// imageSized updates the layout for image u, loaded for painting, by how
// the document uses it: the img elements that show it are laid out again
// with its natural size, and the whole layout when something else lays a
// box out with it (a background only paints).
func (c *Context) imageSized(u string, use imageUse) {
	if use.img {
		found := false
		hs := c.hstate()
		for _, n := range hs.imgs.all() {
			if st := hs.img.get(n); st != nil && st.url == u {
				c.lyImageChanged(n)
				found = true
			}
		}
		if !found {
			use.layout = true
		}
	}
	if use.layout {
		c.layoutChanged()
	}
}

// sharedImage waits for the download of an img element or of the
// speculative parser, and decodes it to paint. It gives nil for one that
// failed, or that painting would rather download itself: AVIF, which
// those ask for as Chrome does and painting does not decode in full.
func sharedImage(ctx context.Context, u string, f *imgPrefetch) image.Image {
	select {
	case <-f.done:
	case <-ctx.Done():
		return nil
	}
	res := f.res
	if f.err != nil || res == nil || res.status == 0 || res.status >= 400 || len(res.body) == 0 {
		return nil
	}
	typ := res.headers.Get("Content-Type")
	if isAVIFType(typ) {
		return nil
	}
	im := decodePaintImage(u, res.body, typ)
	if _, undecoded := im.(undecodedImage); undecoded {
		return nil
	}
	return im
}
