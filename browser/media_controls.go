package browser

// Media controls: an audio or video element with a controls attribute
// shows Chrome's controls, which the painter draws over it (paint's
// MediaControls): a bar with the play button, the time, the timeline and
// the volume, at the bottom of a video while it is paused or the mouse is
// over it, or all an audio element shows. A click on the bar plays,
// seeks or mutes; one elsewhere on a video plays or pauses it; dragging on
// the timeline seeks.

import (
	"math"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// controlsLinger is how long a video's controls stay after a move or tap.
var controlsLinger = 2500 * time.Millisecond

// hasControls reports whether a media element shows controls.
func (c *Context) hasControls(n *html.Node) bool {
	return isMediaElement(n) && (hasAttr(n, "controls") || n == c.fullscreenElement())
}

func (c *Context) controlsLayout(n *html.Node, m *mediaState) paint.MediaControls {
	full := n == c.fullscreenElement()
	return paint.MediaControls{Audio: n.Data == "audio", Duration: m.duration, Fullscreen: full,
		NoFullscreen: !full && (hasToken(attr(n, "controlslist"), "nofullscreen") || !c.fullscreenEnabled())}
}

// controlsShown reports whether the controls show now: an audio element's
// always, a video's while it is paused, scrubbed, or the mouse moved over
// it a moment ago.
func (m *mediaState) controlsShown() bool {
	return m.n.Data == "audio" || m.paused || m.scrubbing || time.Now().Before(m.hoverUntil)
}

// mediaControls is the painter's MediaControls: the state of the controls
// of n, nil when it shows none now.
func (c *Context) mediaControls(n *html.Node) *paint.MediaControls {
	if !c.hasControls(n) {
		return nil
	}
	m := c.media(n)
	if !m.controlsShown() {
		return nil
	}
	pos := m.startAt
	if m.readyState >= haveMetadata {
		pos = m.position()
	}
	buffered := pos
	r := c.mediaRanges(m, "buffered")
	for i := 0; i+1 < len(r); i += 2 {
		if pos >= r[i]-0.05 && pos <= r[i+1] {
			buffered = r[i+1]
		}
	}
	mc := c.controlsLayout(n, m)
	mc.Playing, mc.Time, mc.Buffered, mc.Muted = !m.paused, pos, buffered, m.muted || m.volume == 0
	return &mc
}

// signControls adds what a media element's controls show to its
// signature, to the quarter second.
func (c *Context) signControls(h *sigHash, n *html.Node) {
	mc := c.mediaControls(n)
	h.bool(mc != nil)
	if mc == nil {
		return
	}
	h.bool(mc.Playing)
	h.bool(mc.Muted)
	h.bool(mc.Fullscreen)
	h.bool(mc.NoFullscreen)
	h.f64(math.Round(mc.Time * 4))
	h.f64(math.Round(mc.Buffered * 4))
	h.f64(mc.Duration)
}

// mediaControlsChanged repaints an element's controls (its state changed,
// or time went by).
func (c *Context) mediaControlsChanged(m *mediaState) {
	if c.hasControls(m.n) {
		c.mediaBump(m.n)
	}
}

// controlsParts returns the parts of the controls of a media element, and
// its content box in viewport coordinates.
func (c *Context) controlsParts(n *html.Node, m *mediaState) (paint.MediaControlsParts, [4]float64, bool) {
	content, _, _, _, ok := c.BoxModel(n)
	if !ok || content[2] <= 0 || content[3] <= 0 {
		return paint.MediaControlsParts{}, content, false
	}
	return c.controlsLayout(n, m).Layout(content[2], content[3]), content, true
}

func in(r layout.Rect, x, y float64) bool {
	return !r.Empty() && x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// mediaControlsClick is a click on a media element with controls: at
// (x, y) of the viewport, or (no coordinates: a script's click) none.
func (c *Context) mediaControlsClick(n *html.Node, x, y float64, at bool) {
	m := c.media(n)
	if at && m.controlsShown() {
		if parts, box, ok := c.controlsParts(n, m); ok {
			lx, ly := x-box[0], y-box[1]
			switch {
			case in(parts.Play, lx, ly):
				c.mediaToggle(n)
				return
			case in(parts.Fullscreen, lx, ly):
				if n == c.fullscreenElement() {
					c.exitFullscreen()
				} else {
					c.requestFullscreen(n)
				}
				return
			case in(parts.Mute, lx, ly):
				m.muted = !m.muted
				c.queueMediaEvent(n, "volumechange")
				c.mediaClock(m)
				return
			case in(parts.Timeline, lx, ly):
				c.mediaScrubTo(m, parts.Timeline, lx)
				return
			case in(parts.Bar, lx, ly):
				return // (the time, the space between)
			}
		}
	}
	c.mediaToggle(n)
}

// mediaScrubTo seeks to where the timeline was clicked or dragged to.
func (c *Context) mediaScrubTo(m *mediaState, tl layout.Rect, x float64) {
	d := m.duration
	if math.IsNaN(d) || math.IsInf(d, 0) || tl.W <= 0 {
		return
	}
	f := math.Max(0, math.Min(1, (x-tl.X)/tl.W))
	c.mediaSeek(m, f*d)
	c.mediaControlsChanged(m)
}

// On a playing video a tap reveals the built-in bar. Only a control that
// was already visible can pause, seek, mute or enter fullscreen. Players
// with their own controls handle taps through their page's listeners.
func (c *Context) tapMediaControls(n *html.Node, mi MouseInit) bool {
	if !isTag(n, "video") || !c.hasControls(n) {
		return false
	}
	m := c.media(n)
	if m.paused {
		return false
	}
	if m.controlsShown() {
		if parts, box, ok := c.controlsParts(n, m); ok && in(parts.Bar, mi.X-box[0], mi.Y-box[1]) {
			return false
		}
	}
	c.showVideoControls(m)
	return true
}

func (c *Context) showVideoControls(m *mediaState) {
	shown := m.controlsShown()
	m.hoverUntil = time.Now().Add(controlsLinger)
	if !shown {
		c.mediaControlsChanged(m)
	}
	if m.hoverTimer != nil {
		m.hoverTimer.Stop()
	}
	gen := m.gen
	m.hoverTimer = time.AfterFunc(controlsLinger+50*time.Millisecond, func() {
		c.mediaPost(m, gen, func() {
			if !m.controlsShown() {
				c.mediaControlsChanged(m) // (they hide)
			}
		})
	})
}

// mediaPointer runs the controls' part of mouse input over the document:
// the mouse over a video shows its controls, a press on a timeline starts
// dragging it, and the drag seeks until the button is up.
func (c *Context) mediaPointer(kind string, mi MouseInit, hit *html.Node) {
	if s := c.scrubbing; s != nil {
		switch {
		case kind == "mouseReleased" || mi.Buttons&1 == 0 && kind == "mouseMoved":
			s.scrubbing = false
			c.scrubbing = nil
			c.mediaControlsChanged(s)
		case kind == "mouseMoved":
			if parts, box, ok := c.controlsParts(s.n, s); ok {
				c.mediaScrubTo(s, parts.Timeline, mi.X-box[0])
			}
		}
		return
	}
	if !c.hasControls(hit) {
		return
	}
	m := c.media(hit)
	switch kind {
	case "mouseMoved":
		if hit.Data == "video" {
			c.showVideoControls(m)
		}
	case "mousePressed":
		if mi.Button != 0 || !m.controlsShown() {
			return
		}
		if parts, box, ok := c.controlsParts(hit, m); ok && in(parts.Timeline, mi.X-box[0], mi.Y-box[1]) {
			m.scrubbing = true
			c.scrubbing = m
			c.mediaScrubTo(m, parts.Timeline, mi.X-box[0])
		}
	}
}
