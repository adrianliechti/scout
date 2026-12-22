package browser

import "strings"

// image-set() (CSS Images 4 §3): images for displays of different
// densities, and of different types.

type cssImageOption struct {
	img cssValue
	res *cssValue // nil: 1x
	typ *cssValue // type("image/avif"), or nil
}

func cssIsImageSet(v *cssValue) bool {
	return v.fn && (strings.EqualFold(v.tok.value, "image-set") || strings.EqualFold(v.tok.value, "-webkit-image-set"))
}

// cssImageSetOptions parses an image-set(): an image or a string, then its
// resolution and type in any order.
func cssImageSetOptions(v *cssValue) (out []cssImageOption, ok bool) {
	for _, part := range cssSplitCommas(v.children) {
		var o cssImageOption
		for i, a := range cssSplitSpaces(cssTrimWS(part)) {
			if len(a) != 1 {
				return nil, false
			}
			x := &a[0]
			switch {
			case i == 0:
				o.img = *x
				if x.isToken(tkString) {
					o.img = cssValue{tok: cssTk{typ: tkURL, value: x.tok.value}}
				} else if cssIsImageSet(x) {
					return nil, false
				} else if _, ok := cssNormalizeImage(x); !ok || x.isIdent("none") {
					return nil, false
				}
			case x.fn && strings.EqualFold(x.tok.value, "type"):
				if t := cssTrimWS(x.children); o.typ != nil || len(t) != 1 || !t[0].isToken(tkString) {
					return nil, false
				}
				o.typ = x
			default:
				if _, ok := cssDppx(x); !ok || o.res != nil {
					return nil, false
				}
				o.res = x
			}
		}
		if !o.img.fn && !o.img.isToken(tkURL) {
			return nil, false
		}
		out = append(out, o)
	}
	return out, true
}

// cssComputeImageSet computes an image-set() in place: every option has its
// resolution, in dppx.
func cssComputeImageSet(v *cssValue) {
	opts, ok := cssImageSetOptions(v)
	if !ok {
		return
	}
	v.tok.value = "image-set"
	v.children = nil
	for i, o := range opts {
		if i > 0 {
			v.children = append(v.children, cssValue{tok: cssTk{typ: tkComma}}, cssSpace)
		}
		res := cssValue{tok: cssTk{typ: tkDimension, num: 1, value: "dppx"}}
		if o.res != nil {
			res.tok.num, _ = cssDppx(o.res)
		}
		v.children = append(v.children, o.img, cssSpace, res)
		if o.typ != nil {
			v.children = append(v.children, cssSpace, *o.typ)
		}
	}
}

// cssDppx is a resolution in dots per CSS pixel.
func cssDppx(v *cssValue) (float64, bool) {
	if !v.fn {
		if !v.isToken(tkDimension) || v.tok.num < 0 {
			return 0, false
		}
		switch strings.ToLower(v.tok.value) {
		case "x", "dppx":
			return v.tok.num, true
		case "dpi":
			return v.tok.num / 96, true
		case "dpcm":
			return v.tok.num * 2.54 / 96, true
		}
		return 0, false
	}
	cl, ok := cssParseCalc(v)
	if !ok || cl.kind() != "resolution" {
		return 0, false
	}
	x, _ := cl.eval(func(float64, string) (float64, bool) { return 0, false })
	return max(x, 0), true
}

// imageSet picks the image of a computed image-set() for the display, and
// gives its density: the least one not below the display's, of the types
// browsers decode. Other values are given back, with the density 0.
func (s *lyStyler) imageSet(v string) (string, float64) {
	if !strings.HasPrefix(v, "image-set(") {
		return v, 0
	}
	vals := cssParseComponents(v)
	if len(vals) != 1 {
		return "", 0
	}
	s.c.lyState().imageSets = true
	dpr := 1.0
	if s.c.page != nil {
		dpr = s.c.page.profile().DevicePixelRatio
	}
	var img *cssValue
	var density float64
	opts, _ := cssImageSetOptions(&vals[0])
	for i, o := range opts {
		if o.typ != nil && !supportedImageType(cssTrimWS(o.typ.children)[0].tok.value) {
			continue
		}
		d := 1.0
		if o.res != nil {
			d, _ = cssDppx(o.res)
		}
		if img == nil || density < dpr && d > density || d >= dpr && d < density {
			img, density = &opts[i].img, d
		}
	}
	if img == nil {
		return "", 0
	}
	return cssSerializeValues([]cssValue{*img}), density
}
