package main

import (
	"sync"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/layout"
)

// Media players open and close on the browser's goroutines. The paint
// goroutine updates their positions, including scroll-only frames.
type videoViewport struct {
	mu      sync.Mutex
	players map[int]*videoWatch
	hidden  bool
	screen  layout.Rect
	seq     uint64
	shift   float64
}

type videoWatch struct {
	layer   browser.CompositorLayer
	inView  bool
	visible func(bool)
}

func (v *view) WatchVideo(id int, visible func(bool)) {
	p := &v.videos
	p.mu.Lock()
	defer p.mu.Unlock()
	if visible == nil {
		delete(p.players, id)
		return
	}
	if p.players == nil {
		p.players = make(map[int]*videoWatch)
	}
	p.players[id] = &videoWatch{visible: visible}
	visible(false)
}

func (p *videoViewport) setHidden(hidden bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if hidden != p.hidden {
		p.hidden = hidden
		for _, w := range p.players {
			if w.inView {
				w.visible(!hidden)
			}
		}
	}
}

// UIKit can scroll entirely within the tile cache without a new frame.
func (p *videoViewport) scroll(x, y, shift float64, seq uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq = seq
	p.screen.X, p.screen.Y = x, y+p.shift-shift
	p.refresh()
}

func (p *videoViewport) update(f *browser.CompositorFrame, seq uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.screen.W, p.screen.H = f.ViewportWidth, f.ViewportHeight
	if f.Reset || !f.OffLoop && seq >= p.seq {
		p.screen.X, p.screen.Y = f.ScrollX, f.ScrollY
	} else {
		p.screen.Y += f.ScrollShift - p.shift
	}
	p.shift = f.ScrollShift
	if len(p.players) == 0 {
		return
	}
	if f.Reset || f.LayersChanged {
		for _, w := range p.players {
			w.layer = browser.CompositorLayer{}
		}
		for _, l := range f.Layers {
			if w := p.players[l.Video.Player]; w != nil && l.Kind == browser.VideoLayer {
				w.layer = l
			}
		}
	}
	p.refresh()
}

func (p *videoViewport) refresh() {
	// Wake the decoder slightly before a scrolling movie reaches the
	// screen. Keep fixed and sticky placements in UIKit's coordinates.
	margin := p.screen.H / 4
	viewport := layout.Rect{Y: -margin, W: p.screen.W, H: p.screen.H + 2*margin}
	for _, w := range p.players {
		v := w.layer.Video
		r := v.Rect
		if !v.Clip.Empty() {
			r = r.Intersect(v.Clip)
		}
		if !v.Fixed {
			r = r.Translate(-p.screen.X, -p.screen.Y)
			if v.Stuck {
				r = r.Translate(w.layer.Sticky.Offset(p.screen.X, p.screen.Y))
			}
		}
		inView := v.Show && !r.Intersect(viewport).Empty()
		if inView != w.inView {
			w.inView = inView
			if !p.hidden {
				w.visible(inView)
			}
		}
	}
}
