package browser

import (
	"image"
	"time"

	"github.com/adrianliechti/scout/internal/codec/animation"
)

// Playback belongs to the document, one clock per source URL. All uses
// of that URL (including CSS) share one immutable frame during a paint.
type imagePlayback struct {
	animation *animation.Image
	start     time.Time
	index     int
}

func (ly *lyState) installImage(url string, im image.Image, now time.Time) {
	if a, ok := im.(*animation.Image); ok {
		if ly.animations == nil {
			ly.animations = make(map[string]*imagePlayback)
		}
		ly.animations[url] = &imagePlayback{animation: a, start: now}
		im = a.Image
	}
	ly.images[url] = im
}

// Sample once on the event loop before painting, never in paint workers.
// Each renderer tracks the revision independently, so a screenshot cannot
// consume another renderer's update. No timer survives a navigation.
func (c *Context) sampleImages(now time.Time, depth int) uint64 {
	ly := c.lyState()
	for url, p := range ly.animations {
		im, index := p.animation.Frame(now.Sub(p.start))
		if index != p.index {
			ly.images[url], p.index = im, index
			ly.imageRevision++
		}
	}
	c.moveBars(now)
	revision := ly.imageRevision
	if depth+1 < maxPaintedFrameDepth {
		for _, f := range c.childFrames() {
			if f.ctx != nil && !f.ctx.disposed {
				revision += f.ctx.sampleImages(now, depth+1)
			}
		}
	}
	ly.subtreeRevision = revision
	return revision
}

func (ly *lyState) signImage(h *sigHash, url string) {
	if url == "" {
		return
	}
	h.bool(ly.paintable(url) != nil)
	if a := ly.animations[url]; a != nil {
		h.u64(uint64(a.index))
	}
}
