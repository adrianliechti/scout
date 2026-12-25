package browser

import (
	"math"
	"strings"

	"github.com/adrianliechti/scout/internal/svgpath"
)

// CSS Shapes §3.4. Radii must be numeric on both sides. Only the
// position defaults to the center; a missing radius is closest-side.
func (c *Context) cssInterpEllipse(es *cssElemStyle, name string, a, b *cssValue, p float64) (string, bool) {
	n := 1
	if name == "ellipse" {
		n = 2
	}
	split := func(f *cssValue) (radii [2]*cssValue, center []cssValue, ok bool) {
		count := 0
		for i := range f.children {
			t := &f.children[i]
			if t.isWS() {
				continue
			}
			if t.isIdent("at") {
				return radii, cssTrimWS(f.children[i+1:]), count == n
			}
			if t.isToken(tkIdent) || count == n {
				return radii, nil, false
			}
			radii[count] = t
			count++
		}
		return radii, nil, count == n
	}
	x, cx, okx := split(a)
	y, cy, oky := split(b)
	if !okx || !oky {
		return "", false
	}
	var out strings.Builder
	out.WriteString(name)
	out.WriteByte('(')
	for i := 0; i < n; i++ {
		r, ok := c.cssInterpRadius(es, x[i], y[i], p)
		if !ok {
			return "", false
		}
		if i != 0 {
			out.WriteByte(' ')
		}
		out.WriteString(r)
	}
	if len(cx)+len(cy) != 0 {
		mid := cssValue{tok: cssTk{typ: tkPercentage, num: 50}}
		center := [2]cssValue{mid, mid}
		if len(cx) == 0 {
			cx = center[:]
		}
		if len(cy) == 0 {
			cy = center[:]
		}
		xy, ok := c.cssInterpValues(es, name, cx, cy, p)
		if !ok {
			return "", false
		}
		out.WriteString(" at ")
		cssWriteValues(&out, xy, false)
	}
	out.WriteByte(')')
	return out.String(), true
}

// Computed insets omit repeated sides and zero corner radii. Expand
// them by reference so different shorthand forms interpolate together.
type cssInset [3][4]*cssValue // edges, horizontal radii, vertical radii

func (v *cssInset) parse(vals []cssValue) bool {
	i, n := 0, 0
	expand := func() bool {
		if n == 0 {
			return false
		}
		a := &v[i]
		if n == 1 {
			a[1] = a[0]
		}
		if n < 3 {
			a[2] = a[0]
		}
		if n < 4 {
			a[3] = a[1]
		}
		return true
	}
	for k := range vals {
		t := &vals[k]
		switch {
		case t.isWS():
		case i == 0 && t.isIdent("round"), i == 1 && t.isDelim("/"):
			if !expand() {
				return false
			}
			i, n = i+1, 0
		default:
			if n == 4 {
				return false
			}
			v[i][n] = t
			n++
		}
	}
	if !expand() {
		return false
	}
	if i == 1 {
		v[2] = v[1]
	}
	return true
}

// A missing corner radius is 0px. Clamp overshoot like border-radius.
func (c *Context) cssInterpRadius(es *cssElemStyle, a, b *cssValue, p float64) (string, bool) {
	zero := cssValue{tok: cssTk{typ: tkDimension, value: "px"}}
	if a == nil {
		a = &zero
	}
	if b == nil {
		b = &zero
	}
	v, ok := c.cssInterpValue(es, "border-top-left-radius", a, b, p)
	return cssTokenString(v.tok), ok
}

func (c *Context) cssInterpInset(es *cssElemStyle, a, b *cssValue, p float64) (string, bool) {
	var x, y cssInset
	if !x.parse(a.children) || !y.parse(b.children) {
		return "", false
	}
	var result [3]string
	for i := range x {
		if i > 0 && x[i][0] == nil && y[i][0] == nil {
			break
		}
		if i == 2 && x[1] == x[2] && y[1] == y[2] {
			result[2] = result[1]
			break
		}
		var sides [4]string
		for j := range sides {
			var ok bool
			if i == 0 {
				var v cssValue
				v, ok = c.cssInterpValue(es, "inset", x[i][j], y[i][j], p)
				sides[j] = cssTokenString(v.tok)
			} else {
				sides[j], ok = c.cssInterpRadius(es, x[i][j], y[i][j], p)
			}
			if !ok {
				return "", false
			}
		}
		result[i] = strings.Join(cssShortestSides(sides[:]), " ")
	}
	s := result[0]
	if r := result[1]; r != "" && (r != "0px" || result[2] != "0px") {
		s += " round " + r
		if r != result[2] {
			s += " / " + result[2]
		}
	}
	return "inset(" + s + ")", true
}

func (c *Context) cssInterpPath(es *cssElemStyle, name string, a, b *cssValue, p float64) (string, bool) {
	x, rx, ex, okx := cssPathArgs(a.children)
	y, ry, ey, oky := cssPathArgs(b.children)
	if !okx || !oky || ex != ey {
		return "", false
	}
	var out strings.Builder
	out.WriteString(name)
	out.WriteByte('(')
	prefix := ex
	if ex {
		out.WriteString("evenodd")
	}
	if rx != nil || ry != nil {
		r, ok := c.cssInterpRadius(es, rx, ry, p)
		if !ok || name != "polygon" {
			return "", false
		}
		if r != "0px" {
			if ex {
				out.WriteByte(' ')
			}
			out.WriteString("round ")
			out.WriteString(r)
			prefix = true
		}
	}
	if prefix {
		out.WriteString(", ")
	}
	if name == "path" {
		if len(x) != 1 || len(y) != 1 || !x[0].isToken(tkString) || !y[0].isToken(tkString) {
			return "", false
		}
		out.WriteByte('"')
		if !cssInterpolatePathData(&out, x[0].tok.value, y[0].tok.value, p) {
			return "", false
		}
		out.WriteByte('"')
	} else {
		points, ok := c.cssInterpValues(es, name, x, y, p)
		if !ok {
			return "", false
		}
		cssWriteValues(&out, points, false)
	}
	out.WriteByte(')')
	return out.String(), true
}

// Walk both command streams without allocating lists of path segments.
func cssInterpolatePathData(out *strings.Builder, from, to string, p float64) bool {
	a, b := svgpath.New(from), svgpath.New(to)
	var left, right cssPathPosition
	first := true
	for a.Next() {
		if !b.Next() {
			return false
		}
		cmd := left.absolute(&a)
		if cmd != right.absolute(&b) {
			return false
		}
		if !first {
			out.WriteByte(' ')
		}
		first = false
		out.WriteByte(cmd)
		for i, x := range a.Args[:a.N] {
			v := cssLerp(x, b.Args[i], p)
			// A nonzero interpolated arc flag means large or clockwise.
			if cmd == 'A' && (i == 3 || i == 4) && v != 0 {
				v = 1
			}
			if math.Abs(v) > math.MaxFloat32 || math.IsNaN(v) {
				return false
			}
			out.WriteByte(' ')
			out.WriteString(cssNumberString(v))
		}
	}
	return !first && a.Complete() && !b.Next() && b.Complete()
}
