package browser

import (
	"math"
	"strconv"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// The image of an input element in the Image Button state (type=image):
// requested like an img's (html_image.go), with its load and error events,
// sized for layout by its natural dimensions, and reported by the width and
// height IDL attributes.

func isImageInput(n *html.Node) bool { return isTag(n, "input") && inputType(n) == "image" }

// updateInputImage starts the image request of input n after its type or
// src changed or it was connected, or drops it when n left the Image Button
// state.
func (c *Context) updateInputImage(n *html.Node) {
	hs := c.hstate()
	if !isImageInput(n) {
		if st := hs.img.get(n); st != nil {
			c.imgSupersede(st)
			hs.img.del(n)
		}
		return
	}
	if c.isConnected(n) {
		c.updateImage(n, true)
	}
}

// inputImageSize is the size of an image button's image, by the default
// sizing algorithm with a default object size of 300x150 for an SVG
// without both natural dimensions; ok is false while there is no image.
func (c *Context) inputImageSize(n *html.Node) (w, h float64, ok bool) {
	st := c.hstate().img.get(n)
	if st == nil || st.pending || st.broken {
		return 0, 0, false
	}
	w, h, ratio, isSVG := svgNaturalSize(st.encoded)
	if !isSVG {
		w, h = st.natural.w, st.natural.h
		return w, h, w > 0 && h > 0
	}
	switch {
	case w > 0 && h > 0:
	case w > 0 && ratio > 0:
		h = w / ratio
	case h > 0 && ratio > 0:
		w = h * ratio
	case w > 0:
		h = 150
	case h > 0:
		w = 300
	case ratio > 0:
		// contain the ratio in the default object size
		if 300/ratio <= 150 {
			w, h = 300, 300/ratio
		} else {
			w, h = 150*ratio, 150
		}
	default:
		w, h = 300, 150
	}
	return w, h, true
}

// installInputImageSize defines HTMLInputElement width and height: for an
// image button, its rendered content size, else the attribute's value,
// else its image's size; 0 in other states.
func (c *Context) installInputImageSize(input *class) {
	for _, name := range []string{"width", "height"} {
		input.accessor(name, func(this js.Value) (js.Value, error) {
			n := c.thisElement(this)
			if !isImageInput(n) {
				return js.Int(0), nil
			}
			if b := c.lyBox(n); b != nil && c.isRendered(n) {
				r, z := b.ContentBox(), c.zoomOf(n)
				if name == "width" {
					return js.Int(int64(r.W / z)), nil
				}
				return js.Int(int64(r.H / z)), nil
			}
			if v, ok := parseHTMLNonNegInt(attr(n, name)); ok && v <= math.MaxInt32 {
				return js.Int(v), nil
			}
			if w, h, ok := c.inputImageSize(n); ok {
				if name == "width" {
					return js.Int(int64(w)), nil
				}
				return js.Int(int64(h)), nil
			}
			return js.Int(0), nil
		}, func(this js.Value, v js.Value) error {
			u := toUint32(v)
			if u > math.MaxInt32 {
				u = 0
			}
			c.setAttribute(c.thisElement(this), name, strconv.FormatUint(uint64(u), 10))
			return nil
		})
	}
}
