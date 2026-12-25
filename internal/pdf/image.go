package pdf

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"slices"
	"sync"

	"github.com/adrianliechti/scout/layout"
)

// Keep the compressed bytes until a page is painted. Long scans should
// not require all of their pages to fit in memory as RGBA at once.
type Image struct {
	w, h, bits, components int
	palette                []color.RGBA
	stencil, jpeg          bool
	fax                    *faxParams
	decode                 []float64
	key                    []int
	src                    stream
	mask                   *Image
	bands                  *imageBands
	band                   int

	cache  *imageCache
	pixels *image.RGBA
	tint   color.NRGBA
	failed bool
}

const maxImagePixels = 16 << 20

// A paint can visit the same image concurrently in different bands.
// Share the decoding work and a small working set across the document.
type imageCache struct {
	mu     sync.Mutex
	recent []*Image
	bytes  int
	scan   *imageScan
}

func (im *Image) Raster(fill color.NRGBA) *image.RGBA {
	c := im.cache
	c.mu.Lock()
	defer c.mu.Unlock()
	if !im.stencil {
		fill = color.NRGBA{}
	}
	fill.A = 255
	if im.failed {
		return nil
	}
	if im.pixels != nil {
		if im.tint == fill {
			return im.pixels
		}
		c.remove(im)
	}
	if im.bands != nil {
		return c.readBand(im)
	}
	pixels := im.decodeImage(fill)
	if pixels == nil {
		im.failed = true
		return nil
	}
	c.store(im, pixels, fill)
	return pixels
}

func (c *imageCache) store(im *Image, pixels *image.RGBA, fill color.NRGBA) {
	for len(c.recent) > 0 && (len(c.recent) >= 128 || c.bytes+len(pixels.Pix) > 4*maxImagePixels) {
		c.remove(c.recent[0])
	}
	c.bytes += len(pixels.Pix)
	c.recent = append(c.recent, im)
	im.pixels, im.tint = pixels, fill
}

func (c *imageCache) remove(im *Image) {
	c.bytes -= len(im.pixels.Pix)
	im.pixels = nil
	for i, v := range c.recent {
		if v == im {
			c.recent = slices.Delete(c.recent, i, i+1)
			break
		}
	}
}

func (in *interpreter) drawImage(s *stream) {
	m := layout.Xform{A: 1, D: -1, F: 1}.Then(in.state.ctm)
	r := m.Rect(layout.Rect{W: 1, H: 1})
	if r.Intersect(in.visible()).Empty() {
		return
	}
	img, seen := in.images[s]
	if !seen {
		img = in.readImage(s, false)
		in.images[s] = img
	}
	if img == nil {
		in.page.Unreadable = true
		return
	}
	if bands := img.bands; bands != nil {
		// Only strips intersecting the paint clip will ask for pixels.
		y := 0
		for _, part := range bands.parts {
			t := layout.Xform{A: 1, D: float64(part.h) / float64(img.h), F: float64(y) / float64(img.h)}.Then(m)
			in.add(Item{Bounds: t.Rect(layout.Rect{W: 1, H: 1}), Transform: t, Image: part, Fill: in.state.fill})
			y += part.h
		}
		return
	}
	in.add(Item{Bounds: r, Transform: m, Image: img, Fill: in.state.fill})
}

func (d dict) imageParam(key, abbrev name) object {
	if v, ok := d[key]; ok {
		return v
	}
	return d[abbrev]
}

func inlineSize(d dict) int {
	if d.imageParam("Filter", "F") != nil {
		return 0
	}
	w, _ := integer(d.imageParam("Width", "W"))
	h, _ := integer(d.imageParam("Height", "H"))
	if w <= 0 || h <= 0 || w > maxSide || h > maxSide || w*h > maxImagePixels {
		return 0
	}
	bits, _ := integer(d.imageParam("BitsPerComponent", "BPC"))
	if d.imageParam("ImageMask", "IM") == true {
		bits = 1
	} else {
		if bits <= 0 || bits > 16 {
			return 0
		}
		switch d.imageParam("ColorSpace", "CS") {
		case name("G"), name("DeviceGray"):
		case name("RGB"), name("DeviceRGB"):
			bits *= 3
		case name("CMYK"), name("DeviceCMYK"):
			bits *= 4
		default:
			return 0
		}
	}
	return int((w*bits + 7) / 8 * h)
}

// Inline images allow abbreviated keys and color space names. Resolve
// parameters while the file is open, so painting holds no parser state.
func (in *interpreter) readImage(s *stream, mask bool) *Image {
	get := func(key, abbrev name) object { return in.resolve(s.dict.imageParam(key, abbrev)) }
	img := &Image{
		w: in.number(get("Width", "W")), h: in.number(get("Height", "H")), bits: in.number(get("BitsPerComponent", "BPC")),
		stencil: get("ImageMask", "IM") == true, cache: in.cache,
	}
	if img.w <= 0 || img.h <= 0 || img.w > maxSide || img.h > maxSide || img.w > maxScanPixels/img.h {
		return nil
	}
	if img.stencil {
		img.bits = 1
	}
	switch img.bits {
	case 0:
		img.bits = 8
	case 1, 2, 4, 8, 16:
	default:
		return nil
	}
	cs := get("ColorSpace", "CS")
	if k, ok := cs.(name); ok {
		if v := in.dict(in.res["ColorSpace"])[k]; v != nil {
			cs = in.resolve(v)
		}
	}
	if a := in.array(cs); len(a) >= 4 && (a[0] == name("Indexed") || a[0] == name("I")) {
		n := in.components(a[1])
		index := in.number(a[2])
		b, _ := in.resolve(a[3]).(pdfString)
		if b == nil {
			b, _ = in.streamBytes(a[3])
		}
		if n <= 0 || index < 0 || index > 255 || len(b) < (index+1)*n {
			return nil
		}
		for i := 0; i <= index; i++ {
			img.palette = append(img.palette, rgb(b[i*n:(i+1)*n]))
		}
		img.components = 1
	} else {
		img.components = in.components(cs)
	}
	if img.components == 0 {
		return nil
	}
	if a := in.array(get("Decode", "D")); len(a) == img.components*2 {
		for _, v := range a {
			x, _ := numeric(in.resolve(v))
			img.decode = append(img.decode, x)
		}
	}
	filters := get("Filter", "F")
	list, _ := filters.(array)
	if k, ok := filters.(name); ok {
		list = array{k}
	}
	if len(list) > 16 {
		return nil
	}
	params := get("DecodeParms", "DP")
	var names, options array
	for i, o := range list {
		k := in.name(o)
		p := params
		if a, ok := params.(array); ok {
			p = nil
			if i < len(a) {
				p = a[i]
			}
		}
		d := in.dict(p)
		switch k {
		case "DCTDecode", "DCT":
			if i != len(list)-1 {
				return nil
			}
			img.jpeg = true
			continue
		case "CCITTFaxDecode", "CCF":
			if i != len(list)-1 || img.components != 1 {
				return nil
			}
			if cols := in.number(d["Columns"]); cols != 0 && cols != img.w {
				return nil
			}
			img.bits = 1
			img.fax = &faxParams{
				k: in.number(d["K"]), align: in.resolve(d["EncodedByteAlign"]) == true,
				eol: in.resolve(d["EndOfLine"]) == true, blackIs1: in.resolve(d["BlackIs1"]) == true,
			}
			continue
		case "FlateDecode", "Fl", "ASCII85Decode", "A85", "ASCIIHexDecode", "AHx", "RunLengthDecode", "RL", "LZWDecode", "LZW":
		default:
			return nil
		}
		names = append(names, k)
		var resolved dict
		if d != nil {
			resolved = make(dict)
			for _, key := range []name{"Predictor", "Colors", "Columns", "BitsPerComponent", "EarlyChange"} {
				resolved[key] = in.resolve(d[key])
			}
		}
		options = append(options, resolved)
	}
	img.src = stream{dict: dict{"Filter": names, "DecodeParms": options}, raw: s.raw, section: s.section}
	if img.w > maxImagePixels/img.h {
		if mask || in.resolve(s.dict["SMask"]) != nil || in.resolve(s.dict["Mask"]) != nil || !in.splitImage(img, names, options) {
			return nil
		}
		return img
	}
	if !mask {
		if sm, ok := in.resolve(s.dict["SMask"]).(*stream); ok {
			img.mask = in.readImage(sm, true)
		} else if m, ok := in.resolve(s.dict["Mask"]).(*stream); ok {
			img.mask = in.readImage(m, true)
		} else if a := in.array(s.dict["Mask"]); len(a) == 2*img.components {
			for _, v := range a {
				img.key = append(img.key, in.number(v))
			}
		}
	}
	return img
}

func (in *interpreter) components(cs object) int {
	var k name
	switch v := in.resolve(cs).(type) {
	case array:
		if len(v) < 1 {
			return 0
		}
		k = in.name(v[0])
		if k == "ICCBased" && len(v) > 1 {
			switch n := in.number(in.dict(v[1])["N"]); n {
			case 1, 3, 4:
				return n
			}
		}
	case name:
		k = v
	case nil:
		return 1
	}
	switch k {
	case "DeviceGray", "G", "CalGray":
		return 1
	case "DeviceRGB", "RGB", "CalRGB":
		return 3
	case "DeviceCMYK", "CMYK":
		return 4
	}
	return 0
}

func rgb(v []byte) color.RGBA {
	switch len(v) {
	case 3:
		return color.RGBA{v[0], v[1], v[2], 255}
	case 4:
		r, g, b := color.CMYKToRGB(v[0], v[1], v[2], v[3])
		return color.RGBA{r, g, b, 255}
	}
	return color.RGBA{v[0], v[0], v[0], 255}
}

func (im *Image) decodeImage(fill color.NRGBA) *image.RGBA {
	// A high-resolution RGB scan can exceed the content stream limit.
	// Allow its known raster size plus one PNG predictor byte per row.
	row := (im.w*im.components*im.bits + 7) / 8
	limit := min(64<<20, max(maxStream, (row+1)*im.h))
	data, err := new(file).decode(&im.src, limit)
	if err != nil {
		return nil
	}
	r := image.Rect(0, 0, im.w, im.h)
	var dst *image.RGBA
	if im.jpeg {
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != im.w || cfg.Height != im.h {
			return nil
		}
		src, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			return nil
		}
		dst = image.NewRGBA(r)
		draw.Draw(dst, r, src, image.Point{}, draw.Src)
	} else {
		if im.fax != nil {
			data = im.fax.decode(data, im.w, im.h)
		}
		if row > len(data)/im.h {
			return nil
		}
		dst = image.NewRGBA(r)
		for y := range im.h {
			im.decodeRow(dst.Pix[y*dst.Stride:][:dst.Stride], data[y*row:(y+1)*row], fill)
		}
	}
	if im.mask != nil {
		mask := im.mask.decodeImage(color.NRGBA{A: 255})
		if mask != nil {
			for y := range im.h {
				my := int(int64(y) * int64(im.mask.h) / int64(im.h))
				for x := range im.w {
					mx := int(int64(x) * int64(im.mask.w) / int64(im.w))
					m := mask.RGBAAt(mx, my)
					a := m.R
					if im.mask.stencil {
						a = m.A
					}
					p := dst.Pix[y*dst.Stride+x*4:][:4]
					for i := range p {
						p[i] = uint8((uint16(p[i])*uint16(a) + 127) / 255)
					}
				}
			}
		}
	}
	return dst
}

func (im *Image) decodeRow(dst, data []byte, fill color.NRGBA) {
	if im.bits == 8 && im.decode == nil && im.key == nil && im.palette == nil {
		switch im.components {
		case 3:
			for i, j := 0, 0; i < 4*im.w; i, j = i+4, j+3 {
				dst[i], dst[i+1], dst[i+2], dst[i+3] = data[j], data[j+1], data[j+2], 255
			}
			return
		case 1:
			for i, g := range data[:im.w] {
				dst[4*i], dst[4*i+1], dst[4*i+2], dst[4*i+3] = g, g, g, 255
			}
			return
		}
	}
	mx := (1 << im.bits) - 1
	bit := 0
	for x := 0; x < im.w; x++ {
		var components [4]byte
		key := im.key != nil
		for i := range im.components {
			var value int
			if im.bits == 16 {
				value = int(data[bit/8])<<8 | int(data[bit/8+1])
			} else {
				value = int(data[bit/8]>>(8-im.bits-bit%8)) & mx
			}
			bit += im.bits
			if key && (value < im.key[2*i] || value > im.key[2*i+1]) {
				key = false
			}
			v := float64(value) / float64(mx)
			if im.decode != nil {
				v = im.decode[2*i] + v*(im.decode[2*i+1]-im.decode[2*i])
			} else if im.palette != nil {
				v = float64(value)
			}
			if im.palette != nil {
				components[i] = uint8(max(0, min(len(im.palette)-1, int(math.Round(v)))))
			} else {
				components[i] = channel(v)
			}
		}
		var c color.RGBA
		switch {
		case key:
		case im.stencil:
			if components[0] == 0 {
				c = color.RGBA{fill.R, fill.G, fill.B, 255}
			}
		case im.palette != nil:
			c = im.palette[components[0]]
		default:
			c = rgb(components[:im.components])
		}
		dst[0], dst[1], dst[2], dst[3] = c.R, c.G, c.B, c.A
		dst = dst[4:]
	}
}
