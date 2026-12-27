package browser

import (
	"hash/maphash"
	"slices"
)

// Animated drawings often repaint some of the same paths after clearing
// the canvas. Keep only coverage, so paint, alpha and clipping can change.
// Paths that keep moving pay for a lookup but never populate the cache.
const cvStrokeBytes = 4 << 20

type cvStrokeCache struct {
	slots [2048]struct {
		seen   uint64
		stroke *cvCachedStroke
	}
	bytes, next int
	draws       uint64
}

type cvStrokeKey struct {
	w, h               int
	matrix, pathMatrix mat6
	width, miterLimit  float64
	cap, join          string
}

type cvCachedStroke struct {
	key      cvStrokeKey
	commands []float64
	mask     cvCover
	bytes    int
	last     uint64
}

var cvStrokeSeed = maphash.MakeSeed()

func (c *Context) strokePath(s *cvSurface, g *cvGeometry, m mat6, p *cvPaint, st *cvState) {
	d, line := g.commands, st.stroke
	if len(d) < 6 || len(d) > 256 || len(line.dash) != 0 || st.hasShadow() || p.kind == 5 {
		s.fillPolys(g.strokePolys(g.parse(d), m, st), false, p, st)
		return
	}
	if c.cvStrokes == nil {
		c.cvStrokes = new(cvStrokeCache)
	}
	cache := c.cvStrokes
	cache.draws++
	key := cvStrokeKey{s.w, s.h, st.m, m, line.width, line.miterLimit, line.cap, line.join}
	h := sigHash{h: maphash.Comparable(cvStrokeSeed, key)}
	h.f64s(d)
	// Mix the high bits of coordinates into the slot index as well.
	index := (h.h ^ h.h>>32 ^ h.h>>47) % uint64(len(cache.slots))
	slot := &cache.slots[index]
	repeated := slot.seen == h.h
	slot.seen = h.h
	if hit := slot.stroke; hit != nil && hit.key == key && slices.Equal(hit.commands, d) {
		hit.last = cache.draws
		s.drawCover(&hit.mask, p, st)
		return
	}
	clip := st.clip
	if repeated {
		clip = nil // (the next one may have another)
	}
	cov := s.paintPolys(g.strokePolys(g.parse(d), m, st), false, p, st, clip)
	if cov == nil {
		return
	}
	if repeated {
		cache.keep(index, key, d, cov)
	}
	cov.release()
}

func (cache *cvStrokeCache) keep(index uint64, key cvStrokeKey, d []float64, cov *cvCover) {
	// A long diagonal can cover a tiny fraction of its bounds.
	h, n := cov.r.Dy(), 0
	for i := range h {
		n += int(cov.span[2*i+1] - cov.span[2*i])
	}
	size := 320 + 8*len(d) + 4*(n+3*h)
	if size > cvStrokeBytes/16 {
		return
	}
	slot := &cache.slots[index]
	if old := slot.stroke; old != nil {
		cache.bytes -= old.bytes
		slot.stroke = nil
	}
	// Leave recently used paths in place if the working set is larger
	// than the budget. Limit the work of looking for a cold entry.
	for tries := 0; cache.bytes+size > cvStrokeBytes; tries++ {
		if tries == 8 {
			return
		}
		old := &cache.slots[cache.next]
		if old.stroke != nil && cache.draws-old.stroke.last > uint64(len(cache.slots)) {
			cache.bytes -= old.stroke.bytes
			old.stroke = nil
		}
		cache.next = (cache.next + 1) % len(cache.slots)
	}
	rows := make([]int32, 3*h)
	mask := cvCover{r: cov.r, a: make([]float32, n), span: rows[:2*h], offset: rows[2*h:]}
	copy(mask.span, cov.span)
	at := 0
	for i := range h {
		row, _, _ := cov.row(i + cov.r.Min.Y)
		mask.offset[i] = int32(at)
		at += copy(mask.a[at:], row)
	}
	slot.stroke = &cvCachedStroke{key: key, commands: slices.Clone(d), bytes: size, mask: mask, last: cache.draws}
	cache.bytes += size
}
