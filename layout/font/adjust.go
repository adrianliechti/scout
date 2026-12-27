package font

import "math"

// Overrides are a CSS @font-face rule's metric descriptors, as multiples
// of the em. Size is size-adjust (1 by default). A negative ascent,
// descent or line gap keeps the face's metric.
type Overrides struct {
	Size, Ascent, Descent, LineGap float64
}

// Adjusted applies metric descriptors to an instance before feature
// selection. Keep its glyph data in font units. The same data may also
// back a different rule, another document or a fallback face.
func (f *Font) Adjusted(o Overrides) *Font {
	f.load()
	g := f.derive()
	g.overrides = &o
	if o.Ascent >= 0 {
		g.ascent, g.tall = o.Ascent*f.upem, false
	}
	if o.Descent >= 0 {
		g.descent = o.Descent * f.upem
	}
	if o.LineGap >= 0 {
		g.lineGap = o.LineGap * f.upem
	}
	return g
}

func (f *Font) adjustedSize(size float64) float64 {
	if f != nil && f.overrides != nil {
		return size * f.overrides.Size
	}
	return size
}

func (f *Font) advanceScale(size float64) float64 {
	return f.adjustedSize(size) / f.advUpem
}

// Scaled adjusts all of a face's metrics by a factor. A dynamic fallback
// can request this for each character. Keep a bounded cache of instances.
func (f *Font) Scaled(factor float64) *Font {
	if factor < 0 || math.IsNaN(factor) || math.IsInf(factor, 0) || math.Abs(factor-1) < 1e-9 || f.comp != nil {
		return f
	}
	f.load()
	f.instMu.Lock()
	defer f.instMu.Unlock()
	if g := f.scaled[factor]; g != nil {
		return g
	}
	if f.scaled == nil || len(f.scaled) >= 32 {
		f.scaled = map[float64]*Font{}
	}
	g := f.derive()
	// Ascent, descent and line gap overrides are already in font units.
	g.overrides = &Overrides{Size: f.adjustedSize(factor)}
	f.scaled[factor] = g
	return g
}
