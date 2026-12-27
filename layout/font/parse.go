package font

import (
	"fmt"
	"strings"

	"golang.org/x/image/font/sfnt"
)

// Fonts from data: the web fonts a page loads (@font-face, FontFace), in
// TrueType or OpenType (CFF), a collection of them (its first font), WOFF
// or WOFF2 (woff.go, woff2.go). A variable font is its default instance;
// Instance returns others (variation.go).

// ErrFormat reports data in no format scout reads.
var ErrFormat = errWebFontFormat

// maxFontData bounds the size of a font loaded from data, decoded.
const maxFontData = 64 << 20

// Parse reads a font from data. name names the face (Name); an empty name
// takes the font's PostScript name.
func Parse(data []byte, name string) (*Font, error) {
	b, err := unwrapFont(data)
	if err != nil {
		return nil, err
	}
	f, err := parseSFNT(b, nil)
	if err != nil {
		return nil, err
	}
	if name != "" {
		f.file = name
	}
	return f, nil
}

// parseSFNT reads an OpenType font; lazy has tables it left in its file
// (sysemoji.go).
func parseSFNT(b []byte, lazy map[string]blob) (*Font, error) {
	return parseFace(b, lazy, nil)
}

// A large installed face can supply a file-backed sfnt.Font. Its
// in-memory tables still provide metrics and shaping data.
func parseFace(b []byte, lazy map[string]blob, sf *sfnt.Font) (*Font, error) {
	if len(b) > maxFontData {
		return nil, errWebFontSize
	}
	f := &Font{class: Sans, lazy: lazy, sf: sf}
	f.once.Do(func() {
		// (golang.org/x/image/font/sfnt can panic on malformed tables)
		defer func() {
			if r := recover(); r != nil {
				f.err = fmt.Errorf("font: malformed font: %v", r)
			}
		}()
		f.err = f.parseData(b)
	})
	if f.err != nil {
		return nil, f.err
	}
	f.axes = fontAxes(b)
	tables := tableDir(b)
	if t := tables["OS/2"]; len(t) >= 64 {
		sel := u16(t, 62)
		f.bold = u16(t, 4) >= 600 || sel&(1<<5) != 0
		f.ital = sel&(1|1<<9) != 0
	} else if t := tables["head"]; len(t) >= 46 {
		style := u16(t, 44) // macStyle
		f.bold, f.ital = style&1 != 0, style&2 != 0
	}
	var buf sfnt.Buffer
	if n, err := f.sf.Name(&buf, sfnt.NameIDPostScript); err == nil && n != "" {
		f.file = n
	} else if n, err := f.sf.Name(&buf, sfnt.NameIDFamily); err == nil {
		f.file = n
	}
	return f, nil
}

// Axes returns the variation axes of a font loaded from data, nil when it
// is not variable.
func (f *Font) Axes() []Axis { return f.axes }

// Instance returns the instance of a variable font at user-space axis
// coordinates by tag ("wght": 700); axes not given keep their default.
// It returns f for coordinates at the defaults and for fonts that are not
// variable, or whose variations scout cannot apply.
func (f *Font) Instance(coords map[string]float64) *Font {
	if len(f.axes) == 0 || f.comp != nil {
		return f
	}
	var key strings.Builder
	use := map[string]float64{}
	for _, a := range f.axes {
		v, ok := coords[a.Tag]
		if !ok {
			continue
		}
		v = min(max(v, a.Min), a.Max)
		if v == a.Default {
			continue
		}
		use[a.Tag] = v
		fmt.Fprintf(&key, "%s=%g;", a.Tag, v)
	}
	if len(use) == 0 {
		return f
	}
	f.instMu.Lock()
	defer f.instMu.Unlock()
	if g, ok := f.instances[key.String()]; ok {
		return g
	}
	g := f
	if b, deltas, err := instantiateWithMetrics(f.data, use); err == nil {
		if i, err := parseSFNT(b, f.lazy); err == nil {
			i.axes = nil
			i.advanceDeltas = deltas
			i.class, i.file, i.tall, i.trak = f.class, f.file, f.tall, f.trak
			if w, ok := use["wght"]; ok {
				i.bold = w >= 600
			}
			g = i
		}
	}
	if f.instances == nil {
		f.instances = map[string]*Font{}
	}
	f.instances[key.String()] = g
	return g
}
