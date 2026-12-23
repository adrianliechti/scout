package browser

// border-image (css-backgrounds-3 §6): its longhands, the shorthand and
// what layout and painting use of them.

import (
	"math"
	"strings"

	"github.com/adrianliechti/scout/layout"
)

var cssBorderImageLonghands = []string{"border-image-source", "border-image-slice", "border-image-width",
	"border-image-outset", "border-image-repeat"}

// cssBorderImageValue validates and serializes the value of border-image's
// longhand of the given kind (slice, width, outset, repeat).
func cssBorderImageValue(kind string, vals []cssValue) (string, bool) {
	var parts []cssValue
	for _, v := range vals {
		if !v.isWS() {
			parts = append(parts, v)
		}
	}
	s, n, ok := cssBorderImagePart(kind, parts)
	return s, ok && n == len(parts)
}

// cssBorderImagePart reads such a value at the start of vals, which are
// without white space; n is how many of them it is.
func cssBorderImagePart(kind string, vals []cssValue) (text string, n int, ok bool) {
	item := func(v *cssValue) (string, bool) {
		switch kind {
		case "slice":
			if v.isToken(tkPercentage) {
				return cssLengthValue(v, true, true, false)
			}
			if s, ok := cssNumberValue(v, true, false); ok {
				return s, true
			}
			if s, ok := cssLengthValue(v, true, true, false); ok && v.fn && strings.HasSuffix(s, "%)") {
				return s, true // (a calc() of percentages)
			}
			return "", false
		case "repeat":
			if v.isToken(tkIdent) {
				switch k := strings.ToLower(v.tok.value); k {
				case "stretch", "repeat", "round", "space":
					return k, true
				}
			}
			return "", false
		}
		if kind == "width" && v.isIdent("auto") {
			return "auto", true
		}
		if s, ok := cssNumberValue(v, true, false); ok {
			return s, true
		}
		return cssLengthValue(v, kind == "width", true, false)
	}
	most, fill := 4, false
	if kind == "repeat" {
		most = 2
	}
	var out []string
	if kind == "slice" && len(vals) > 0 && vals[0].isIdent("fill") {
		fill, n = true, 1
	}
	for n < len(vals) && len(out) < most {
		s, ok := item(&vals[n])
		if !ok {
			break
		}
		out = append(out, s)
		n++
	}
	if len(out) == 0 {
		return "", 0, false
	}
	if kind == "slice" && !fill && n < len(vals) && vals[n].isIdent("fill") {
		fill = true
		n++
	}
	// the shortest form: a side left out is as the one across
	if len(out) == 4 && out[3] == out[1] {
		out = out[:3]
	}
	if len(out) == 3 && out[2] == out[0] {
		out = out[:2]
	}
	if len(out) == 2 && out[1] == out[0] {
		out = out[:1]
	}
	if fill {
		out = append(out, "fill")
	}
	return strings.Join(out, " "), n, true
}

// cssReadBorderImage reads the parts of border-image or
// -webkit-border-image, "" for one left out, in the order of
// cssBorderImageLonghands.
func cssReadBorderImage(name string, vals []cssValue) (out [5]string, ok bool) {
	var parts []cssValue
	for _, v := range vals {
		if !v.isWS() {
			parts = append(parts, v)
		}
	}
	slash := func() bool {
		if len(parts) > 0 && parts[0].isToken(tkDelim) && parts[0].tok.value == "/" {
			parts = parts[1:]
			return true
		}
		return false
	}
	read := func(kind string, into *string) bool {
		s, n, ok := cssBorderImagePart(kind, parts)
		if ok {
			*into, parts = s, parts[n:]
		}
		return ok
	}
	if len(parts) == 0 {
		return out, false
	}
	for len(parts) > 0 {
		if out[0] == "" {
			if parts[0].isIdent("none") {
				out[0], parts = "none", parts[1:]
				continue
			}
			if s, ok := cssNormalizeImage(&parts[0]); ok {
				out[0], parts = s, parts[1:]
				continue
			}
		}
		if out[4] == "" && read("repeat", &out[4]) {
			continue
		}
		if out[1] != "" || !read("slice", &out[1]) {
			return out, false
		}
		if !slash() {
			continue
		}
		has := read("width", &out[2])
		switch {
		case slash():
			if !read("outset", &out[3]) {
				return out, false
			}
		case !has:
			return out, false
		}
	}
	if name != "border-image" && out[1] != "" && !strings.HasSuffix(out[1], "fill") {
		out[1] += " fill" // (it always is)
	}
	return out, true
}

var cssBorderImageInitial = [5]string{"none", "100%", "1", "0", "stretch"}

func cssExpandBorderImage(name string, vals []cssValue) ([][2]string, bool) {
	parts, ok := cssReadBorderImage(name, vals)
	if !ok {
		return nil, false
	}
	var out [][2]string
	for i, v := range parts {
		if v == "" {
			v = cssBorderImageInitial[i]
		}
		out = append(out, [2]string{cssBorderImageLonghands[i], v})
	}
	return out, true
}

// cssBorderImageText serializes border-image as it is specified: the
// source alone if that is all there is, else every part; and
// -webkit-border-image with the parts that are written.
func cssBorderImageText(name string, vals []cssValue) (string, bool) {
	parts, ok := cssReadBorderImage(name, vals)
	if !ok {
		return "", false
	}
	if name != "border-image" {
		out := cssJoin(parts[0], parts[1])
		for _, v := range parts[2:4] {
			if v != "" {
				out += " / " + v
			}
		}
		return strings.TrimSpace(cssJoin(out, parts[4])), true
	}
	for i, v := range parts {
		if v == "" {
			parts[i] = cssBorderImageInitial[i]
		}
	}
	if [4]string(parts[1:]) == [4]string(cssBorderImageInitial[1:]) {
		return parts[0], true
	}
	return cssJoinBorderImage(parts[0], parts[1], parts[2], parts[3], parts[4]), true
}

func cssJoinBorderImage(source, slice, width, outset, repeat string) string {
	return source + " " + slice + " / " + width + " / " + outset + " " + repeat
}

// cssComputedBorderSlice computes border-image-slice: its numbers are
// rounded, as Chrome does.
func cssComputedBorderSlice(v string) string {
	if !strings.ContainsAny(v, ".(") {
		return v
	}
	f := cssSplitSpaces(cssParseComponents(v))
	out := make([]string, len(f))
	for i, w := range f {
		out[i] = cssSerializeValues(w)
		if n, ok := cssComputeMathValue(&w[0]); ok {
			out[i] = n
		}
		if c := out[i][len(out[i])-1]; c >= '0' && c <= '9' {
			out[i] = cssNum(math.Round(cssParseFloat(out[i])))
		}
	}
	return strings.Join(out, " ")
}

// borderImage returns what an element's border-image paints, nil if
// nothing.
func (s *lyStyler) borderImage(es *cssElemStyle, source string, fs float64) *layout.BorderImage {
	var b layout.BorderImage
	source, b.Image.Density = s.imageSet(source)
	b.Image.Density = s.density(b.Image.Density)
	switch {
	case strings.HasPrefix(source, "url("):
		b.Image.URL = lyURL(source)
	case strings.Contains(source, "gradient("):
		b.Image.Gradient = s.gradient(es, source, fs)
	}
	if b.Image.URL == "" && b.Image.Gradient == nil {
		return nil
	}
	sides := func(prop string, read func(side int, v string)) {
		f := lyFields(s.c.cssGet(es, prop))
		if n := len(f); n > 0 && f[n-1] == "fill" {
			b.Fill = true
			f = f[:n-1]
		}
		if len(f) == 0 {
			return
		}
		for i := range 4 {
			k := i
			for k >= len(f) {
				k = max(0, k-2)
			}
			read(i, f[k])
		}
	}
	number := func(v string) (float64, bool) {
		if v == "" || v[len(v)-1] < '0' || v[len(v)-1] > '9' {
			return 0, false
		}
		return cssParseFloat(v), true
	}
	sides("border-image-slice", func(i int, v string) {
		if n, ok := number(v); ok {
			b.Slice[i] = layout.Px(n)
		} else {
			b.Slice[i] = s.length(es, v, fs)
		}
	})
	sides("border-image-width", func(i int, v string) {
		if n, ok := number(v); ok {
			b.WidthTimes[i] = n
		} else {
			b.Width[i], b.WidthTimes[i] = s.length(es, v, fs), -1
		}
	})
	sides("border-image-outset", func(i int, v string) {
		if n, ok := number(v); ok {
			b.OutsetTimes[i] = n
		} else {
			b.Outset[i] = s.length(es, v, fs).Px
		}
	})
	rules := map[string]layout.BorderImageRepeat{"repeat": layout.BorderImageTile, "round": layout.BorderImageRound, "space": layout.BorderImageSpace}
	if f := strings.Fields(s.c.cssGet(es, "border-image-repeat")); len(f) > 0 {
		b.RepeatX, b.RepeatY = rules[f[0]], rules[f[len(f)-1]]
	}
	return &b
}
