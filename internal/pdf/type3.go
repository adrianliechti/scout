package pdf

import (
	"math"

	"github.com/adrianliechti/scout/layout"
)

// A Type 3 font stores a small PDF content stream for each character.
// Many print producers use just an uncolored, filled outline. Read that
// subset once per glyph, separately from the Unicode mapping used for
// selection. More elaborate programs keep the usual font fallback.
type type3Font struct {
	matrix   layout.Xform
	procs    dict
	names    map[byte]name
	outlines map[name]*Outline
}

func (d *decoder) type3Font(f dict) *type3Font {
	m := d.array(f["FontMatrix"])
	procs := d.dict(f["CharProcs"])
	if len(m) != 6 || procs == nil {
		return nil
	}
	return &type3Font{
		matrix: matrix(m).Then(layout.Xform{A: 1, D: -1}),
		procs:  procs, names: make(map[byte]name), outlines: make(map[name]*Outline),
	}
}

func (d *decoder) outline(f *type3Font, code byte) *Outline {
	key := f.names[code]
	if g, ok := f.outlines[key]; ok {
		return g
	}
	f.outlines[key] = nil
	data, err := d.streamBytes(f.procs[key])
	if err != nil {
		return nil
	}
	// Share the ordinary path operators and their resource limits. Do
	// not enter forms or fonts from a character procedure.
	in := interpreter{decoder: d}
	var metrics, filled, evenOdd, unsupported bool
	err = d.walk(data, func(op operation) error {
		if filled {
			unsupported = true
		}
		switch op.op {
		case "d1", "d0":
			metrics = true
		case "m", "l", "c", "v", "y", "h", "re":
			return in.execute(op)
		case "f", "F", "f*":
			filled, evenOdd = true, op.op == "f*"
		default:
			unsupported = true
		}
		return nil
	})
	if err != nil {
		d.err = err
		return nil
	}
	if unsupported || !metrics || !filled && len(in.path) != 0 {
		return nil
	}
	g := &Outline{Path: in.path, EvenOdd: evenOdd}
	for i := range g.Path {
		seg := &g.Path[i]
		if seg.Op == 'h' {
			continue
		}
		n := 2
		if seg.Op == 'c' {
			n = 6
		}
		for j := 0; j < n; j += 2 {
			x, y := f.matrix.Point(seg.P[j], seg.P[j+1])
			if !(math.Abs(x) <= 16 && math.Abs(y) <= 16) {
				return nil
			}
			seg.P[j], seg.P[j+1] = x, y
		}
	}
	if len(g.Path) > 0 {
		g.Bounds, _ = pathBox(g.Path, layout.Identity)
	}
	f.outlines[key] = g
	return g
}
