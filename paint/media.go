package paint

import (
	"fmt"
	"image"
	"image/color"
	"math"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

// MediaControls is the state of a media element's controls, which the
// painter draws over its content (Options.MediaControls): Chrome's, a bar
// at the bottom of a video, the whole of an audio element.
type MediaControls struct {
	Audio        bool    // an audio element's: a light bar, all it shows
	Playing      bool    // the button pauses
	Time         float64 // the position, in seconds
	Duration     float64 // NaN: unknown; +Inf: a stream's
	Buffered     float64 // where the data buffered at the position ends
	Muted        bool
	Fullscreen   bool // show the exit glyph
	NoFullscreen bool // unavailable or controlslist="nofullscreen"
}

// MediaControlsParts is where the parts of media controls are, in the
// content box of the element (CSS px): what a click hits.
type MediaControlsParts struct {
	Bar, Play, Time, Timeline, Mute, Fullscreen layout.Rect
}

// MediaControlsLayout returns the parts of the controls of a media
// element whose content box is w × h CSS px. long: the time shows hours.
func MediaControlsLayout(w, h float64, audio, long bool) MediaControlsParts {
	return mediaControlsLayout(w, h, audio, long, !audio)
}

// Layout is shared by the painter and the hit test, including when the
// page has disabled the fullscreen button.
func (mc MediaControls) Layout(w, h float64) MediaControlsParts {
	return mediaControlsLayout(w, h, mc.Audio, mc.Duration >= 3600 && !math.IsInf(mc.Duration, 1), !mc.Audio && !mc.NoFullscreen)
}

func mediaControlsLayout(w, h float64, audio, long, fullscreen bool) MediaControlsParts {
	const bar, button, pad = 40.0, 32.0, 6.0
	var p MediaControlsParts
	p.Bar = layout.Rect{X: 0, Y: math.Max(0, h-bar), W: w, H: math.Min(h, bar)}
	if audio {
		p.Bar = layout.Rect{W: w, H: h}
	}
	cy := p.Bar.Y + p.Bar.H/2
	at := func(x, width float64) layout.Rect {
		return layout.Rect{X: x, Y: cy - button/2, W: width, H: button}
	}
	p.Play = at(pad, button)
	x := pad + button
	right := w - pad
	if fullscreen && w >= 100 {
		right -= button
		p.Fullscreen = at(right, button)
	}
	if right-x >= button+32 {
		right -= button
		p.Mute = at(right, button)
	}
	tw := 82.0
	if long {
		tw = 118
	}
	if w >= 220 && right-x >= tw+40 {
		p.Time = at(x+4, tw)
		x += tw + 8
	}
	if right-x-8 >= 24 {
		p.Timeline = layout.Rect{X: x + 4, Y: p.Bar.Y, W: right - x - 8, H: p.Bar.H}
	}
	return p
}

// FormatMediaTime formats a time of media controls: m:ss, or h:mm:ss
// when long.
func FormatMediaTime(s float64, long bool) string {
	if math.IsNaN(s) || math.IsInf(s, 0) || s < 0 {
		s = 0
	}
	t := int(s)
	if long {
		return fmt.Sprintf("%d:%02d:%02d", t/3600, t/60%60, t%60)
	}
	return fmt.Sprintf("%d:%02d", t/60, t%60)
}

// mediaControls draws a media element's controls in its content box r.
func (p *painter) mediaControls(dst *image.RGBA, b *layout.Box, r frect, mc *MediaControls) {
	if r.empty() {
		return
	}
	s := p.s
	w, h := r.w()/s, r.h()/s
	long := mc.Duration >= 3600 && !math.IsInf(mc.Duration, 1)
	parts := mc.Layout(w, h)
	place := func(q layout.Rect) frect {
		return frect{r.x0 + q.X*s, r.y0 + q.Y*s, r.x0 + (q.X+q.W)*s, r.y0 + (q.Y+q.H)*s}
	}
	clip := dst
	if c, ok := dst.SubImage(r.snap()).(*image.RGBA); ok {
		clip = c
	}
	fg := color.NRGBA{0xff, 0xff, 0xff, 0xff}
	track, buffered := color.NRGBA{0xff, 0xff, 0xff, 0x4c}, color.NRGBA{0xff, 0xff, 0xff, 0x8c}
	bar := place(parts.Bar)
	if mc.Audio {
		fg = color.NRGBA{0x20, 0x21, 0x24, 0xff}
		track, buffered = color.NRGBA{0x20, 0x21, 0x24, 0x33}, color.NRGBA{0x20, 0x21, 0x24, 0x66}
		p.fillRounded(clip, bar, uniformRadii(math.Min(bar.h()/2, 27*s)), p.col(color.NRGBA{0xf1, 0xf3, 0xf4, 0xff}))
	} else {
		p.fillRounded(clip, bar, radii{}, p.col(color.NRGBA{0, 0, 0, 0x73}))
	}
	fg = p.col(fg)

	// the button: play, or pause
	if pr := place(parts.Play); !pr.empty() {
		u := pr.w() / 32
		pa := &path{}
		if mc.Playing {
			for _, x := range []float64{10.5, 18} {
				pa.roundRect(frect{pr.x0 + x*u, pr.y0 + 9*u, pr.x0 + (x+3.5)*u, pr.y0 + 23*u}, radii{}, false)
			}
		} else {
			pa.moveTo(pr.x0+11*u, pr.y0+8.5*u)
			pa.lineTo(pr.x0+24*u, pr.y0+16*u)
			pa.lineTo(pr.x0+11*u, pr.y0+23.5*u)
			pa.close()
		}
		p.fillPath(clip, pa, fg)
	}
	// the time: the position and the duration
	if tr := place(parts.Time); !tr.empty() {
		text := FormatMediaTime(mc.Time, long)
		if d := mc.Duration; !math.IsNaN(d) && !math.IsInf(d, 1) {
			text += " / " + FormatMediaTime(d, long)
		}
		st := *b.Style
		st.FontFamily, st.FontWeight, st.Italic, st.FontSize = []string{"system-ui", "sans-serif"}, 400, false, 13
		st.LetterSpacing, st.WordSpacing = 0, 0
		f, obl := font.Lookup(st.FontFamily, st.FontWeight, false)
		size := 13 * s
		p.drawString(clip, text, f, obl, size, &st, tr.x0, p.centeredBaseline(f, size, tr), 0, fg)
	}
	// the timeline: the track, what is buffered, what played, the thumb
	if tl := place(parts.Timeline); !tl.empty() {
		th := 4 * s
		cy := (tl.y0 + tl.y1) / 2
		line := frect{tl.x0, cy - th/2, tl.x1, cy + th/2}
		p.fillRounded(clip, line, uniformRadii(th/2), p.col(track))
		frac := func(t float64) float64 {
			d := mc.Duration
			if math.IsNaN(d) || math.IsInf(d, 0) || d <= 0 || math.IsNaN(t) {
				return 0
			}
			return math.Max(0, math.Min(1, t/d))
		}
		if f := frac(mc.Buffered); f > 0 {
			p.fillRounded(clip, frect{line.x0, line.y0, line.x0 + line.w()*f, line.y1}, uniformRadii(th/2), p.col(buffered))
		}
		x := line.x0 + line.w()*frac(mc.Time)
		if x > line.x0 {
			p.fillRounded(clip, frect{line.x0, line.y0, x, line.y1}, uniformRadii(th/2), fg)
		}
		k := 6 * s
		p.fillRounded(clip, frect{x - k, cy - k, x + k, cy + k}, uniformRadii(k), fg)
	}
	// Four corners pointing out to enter fullscreen, in to leave.
	if r := place(parts.Fullscreen); !r.empty() {
		u := r.w() / 32
		for _, sx := range []float64{-1, 1} {
			for _, sy := range []float64{-1, 1} {
				dx, dy := sx, sy
				x, y := r.x0+(16+dx*9)*u, r.y0+(16+dy*9)*u
				if mc.Fullscreen {
					x -= dx * 6 * u
					y -= dy * 6 * u
					dx, dy = -dx, -dy
				}
				bar := func(w, h float64) {
					a, b := x-dx*w*u, y-dy*h*u
					p.fillRounded(clip, frect{math.Min(x, a), math.Min(y, b), math.Max(x, a), math.Max(y, b)}, radii{}, fg)
				}
				bar(7, 2)
				bar(2, 7)
			}
		}
	}
	// the volume: a speaker, with its sound or crossed out
	if mr := place(parts.Mute); !mr.empty() {
		u := mr.w() / 32
		at := func(x, y float64) (float64, float64) { return mr.x0 + x*u, mr.y0 + y*u }
		pa := &path{}
		pa.moveTo(at(7, 13))
		pa.lineTo(at(11, 13))
		pa.lineTo(at(16, 8.5))
		pa.lineTo(at(16, 23.5))
		pa.lineTo(at(11, 19))
		pa.lineTo(at(7, 19))
		pa.close()
		if mc.Muted {
			// a cross: two bars, at 45 degrees (each filled apart, where
			// they cross as well)
			for _, d := range []float64{1, -1} {
				cx, cy := 22.5, 16.0
				ax, ay := 4.0, 4.0*d
				nx, ny := 1.0, -1.0*d // (the bars' half width, across)
				bar := &path{}
				bar.moveTo(at(cx-ax-nx*0.9, cy-ay-ny*0.9))
				bar.lineTo(at(cx+ax-nx*0.9, cy+ay-ny*0.9))
				bar.lineTo(at(cx+ax+nx*0.9, cy+ay+ny*0.9))
				bar.lineTo(at(cx-ax+nx*0.9, cy-ay+ny*0.9))
				bar.close()
				p.fillPath(clip, bar, fg)
			}
		} else {
			// two waves: crescents, the outer one larger
			for _, w := range [][4]float64{{18.6, 3.9, 4.0, 2.0}, {21.2, 6.9, 6.4, 4.4}} {
				x, half, out, in := w[0], w[1], w[2], w[3]
				pa.moveTo(at(x, 16-half))
				qx, qy := at(x+out, 16)
				ex, ey := at(x, 16+half)
				pa.quadTo(qx, qy, ex, ey)
				pa.lineTo(at(x, 16+half-1.8))
				qx, qy = at(x+in, 16)
				ex, ey = at(x, 16-half+1.8)
				pa.quadTo(qx, qy, ex, ey)
				pa.close()
			}
		}
		p.fillPath(clip, pa, fg)
	}
}
