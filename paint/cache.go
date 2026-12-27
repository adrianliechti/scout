package paint

import (
	"container/list"
	"image"
	"math"
	"reflect"
	"sync"
	"sync/atomic"

	"github.com/adrianliechti/scout/layout"
)

// A Cache keeps what painters derive from images and gradients: SVG images
// rendered at a size, images scaled down, background tiles. A compositor
// gives the painters of its tiles one, from frame to frame (Options.Cache):
// an image in several tiles is scaled once, and not again when the page
// repaints. It is safe for concurrent use.
type Cache struct {
	mu      sync.Mutex
	entries map[cacheKey]*list.Element // of *cacheEntry
	used    list.List                  // the entry used last first
	size    int                        // bytes of the entries made
	limit   int
	// the signatures repeated was asked for last, and where the next goes
	recent [64]uint64
	next   int
}

// repeated reports whether sig was asked for lately: something painted
// over and over, worth keeping. What differs in every frame would only
// drop other entries.
func (c *Cache) repeated(sig uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.recent {
		if s == sig {
			return true
		}
	}
	c.recent[c.next] = sig
	c.next = (c.next + 1) % len(c.recent)
	return false
}

// cacheKey identifies an image derived at a size in device pixels.
type cacheKey struct {
	from any    // the image or gradient: a pointer; nil with a sig
	sig  uint64 // SVG.Sig, or a gradient's device scale
	w, h int
}

type cacheEntry struct {
	key  cacheKey
	keep any // what sig was made of: its pointers must not be reused
	once sync.Once
	img  *image.RGBA
	alph *image.Alpha // (of a mask, in place of img)
	size int          // set once the image is made (Cache.mu)
}

// cacheLimit is the default size of a Cache. Images of a screen at two
// device pixels per CSS pixel take about 20 MB.
const cacheLimit = 64 << 20

// A compositor can reuse a gradient or scaled image across tiles and
// frames. Limit the extra work for a small visible slice to 4 MiB per
// image. Larger ones are still painted just where they show.
const repaintLimit = 1 << 20 // pixels

// NewCache returns a cache of up to limit bytes of pixels (0: 64 MiB).
func NewCache(limit int) *Cache {
	if limit <= 0 {
		limit = cacheLimit
	}
	return &Cache{limit: limit}
}

// Clear drops all entries.
func (c *Cache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries, c.size = nil, 0
	clear(c.recent[:])
	c.used.Init()
}

// Len is the number of entries.
func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// get returns the image of k, made by mk the first time: painters that ask
// meanwhile wait for it. The image must not be changed.
func (c *Cache) get(k cacheKey, keep any, mk func() *image.RGBA) *image.RGBA {
	e := c.entry(k, keep, func(e *cacheEntry) int {
		e.img = mk()
		return len(e.img.Pix)
	})
	if e.img == nil { // (mk panicked in another painter)
		return mk()
	}
	return e.img
}

// mask is get for a mask.
func (c *Cache) mask(k cacheKey, mk func() *image.Alpha) *image.Alpha {
	e := c.entry(k, nil, func(e *cacheEntry) int {
		e.alph = mk()
		return len(e.alph.Pix)
	})
	if e.alph == nil {
		return mk()
	}
	return e.alph
}

// entry returns the entry of k, which mk fills the first time, returning
// its size.
func (c *Cache) entry(k cacheKey, keep any, mk func(*cacheEntry) int) *cacheEntry {
	c.mu.Lock()
	el := c.entries[k]
	if el == nil {
		if c.entries == nil {
			c.entries = map[cacheKey]*list.Element{}
		}
		el = c.used.PushFront(&cacheEntry{key: k, keep: keep})
		c.entries[k] = el
	} else {
		c.used.MoveToFront(el)
	}
	c.mu.Unlock()
	e := el.Value.(*cacheEntry)
	e.once.Do(func() {
		size := mk(e)
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.entries[k] != el {
			return // (dropped meanwhile)
		}
		e.size = size
		c.size += e.size
		for c.size > c.limit && c.used.Len() > 1 {
			last := c.used.Back()
			old := last.Value.(*cacheEntry)
			c.used.Remove(last)
			delete(c.entries, old.key)
			c.size -= old.size
		}
	})
	return e
}

// SVG returns an SVG image rendered at w×h device pixels, which must not be
// changed.
func (c *Cache) SVG(s *SVG, w, h int) *image.RGBA {
	return c.get(svgKey(s, w, h), s.SigOf, func() *image.RGBA { return s.Render(w, h) })
}

func svgKey(s *SVG, w, h int) cacheKey {
	if s.Sig != 0 {
		return cacheKey{sig: s.Sig, w: w, h: h}
	}
	return cacheKey{from: s, w: w, h: h}
}

// Painters derive images from what does not change while they paint: a
// cache for one image painted serves them all. A cache kept from frame to
// frame only takes images that never change (still).
func (p *painter) cache(still bool) *Cache {
	if still && p.opt.Cache != nil {
		return p.opt.Cache
	}
	return p.sh.cache()
}

func (sh *shared) cache() *Cache {
	if c := sh.derived.Load(); c != nil {
		return c
	}
	sh.derived.CompareAndSwap(nil, NewCache(0))
	return sh.derived.Load()
}

// derivedCache is a shared's own Cache, made when first needed.
type derivedCache = atomic.Pointer[Cache]

// imageKey is the cache's key for an image drawn at w×h device pixels; ok
// is false for an image that has no identity to know it by.
func imageKey(img image.Image, w, h int) (k cacheKey, ok bool) {
	if img == nil || reflect.TypeOf(img).Kind() != reflect.Pointer {
		return k, false
	}
	return cacheKey{from: img, w: w, h: h}, true
}

func gradientKey(g *layout.Gradient, w, h int, scale float64) cacheKey {
	return cacheKey{from: g, sig: math.Float64bits(scale), w: w, h: h}
}
