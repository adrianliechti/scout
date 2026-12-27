package paint

import (
	"container/list"
	"image"
	"maps"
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
	// Entries that only the frame that made them used, the last first: an
	// animated gradient makes one in each frame. They get a small share.
	fresh     list.List
	freshSize int
	frame     int
	asked     map[cacheKey]int // when known was first asked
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
	// the frame that made it, and whether another one used it
	frame int
	kept  bool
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

// NextFrame tells the cache that what is painted from now on belongs to
// another frame.
func (c *Cache) NextFrame() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.frame++
}

// known reports whether k was asked about in an earlier frame: what it is
// made from stays, and is worth an entry.
func (c *Cache) known(k cacheKey) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.frame == 0 || c.entries[k] != nil {
		return true // (0: nobody tells frames apart)
	}
	at, ok := c.asked[k]
	if ok && at != c.frame {
		delete(c.asked, k)
		return true
	}
	if !ok {
		if len(c.asked) >= 256 {
			maps.DeleteFunc(c.asked, func(_ cacheKey, at int) bool { return at < c.frame-1 })
		}
		if c.asked == nil {
			c.asked = map[cacheKey]int{}
		}
		c.asked[k] = c.frame
	}
	return false
}

// drop removes an entry (with c.mu held).
func (c *Cache) drop(el *list.Element) {
	e := el.Value.(*cacheEntry)
	if e.kept {
		c.used.Remove(el)
	} else {
		c.fresh.Remove(el)
		c.freshSize -= e.size
	}
	delete(c.entries, e.key)
	c.size -= e.size
}

// Clear drops all entries.
func (c *Cache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries, c.size, c.freshSize = nil, 0, 0
	c.fresh.Init()
	clear(c.recent[:])
	clear(c.asked)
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
		el = c.fresh.PushFront(&cacheEntry{key: k, keep: keep, frame: c.frame})
		c.entries[k] = el
	} else if e := el.Value.(*cacheEntry); e.kept {
		c.used.MoveToFront(el)
	} else if e.frame != c.frame {
		c.fresh.Remove(el)
		c.freshSize -= e.size
		e.kept = true
		el = c.used.PushFront(e)
		c.entries[k] = el
	}
	c.mu.Unlock()
	e := el.Value.(*cacheEntry)
	e.once.Do(func() {
		size := mk(e)
		c.mu.Lock()
		defer c.mu.Unlock()
		if el := c.entries[k]; el == nil || el.Value != any(e) {
			return // (dropped meanwhile)
		}
		e.size = size
		c.size += e.size
		if !e.kept {
			c.freshSize += e.size
		}
		for c.freshSize > c.limit/4 {
			last := c.fresh.Back()
			if last.Value.(*cacheEntry).frame == c.frame {
				break
			}
			c.drop(last)
		}
		for c.size > c.limit && len(c.entries) > 1 {
			last := c.fresh.Back()
			if last == nil || last.Value == any(e) {
				last = c.used.Back()
			}
			if last == nil || last.Value == any(e) {
				break
			}
			c.drop(last)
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
