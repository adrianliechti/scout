package pdf

import (
	"bytes"
	"compress/zlib"
	"image"
	"image/color"
	"io"
)

// A single web-page capture can be tens of thousands of pixels high.
// Allow larger dimensions for simple row-addressable formats only. No
// strip exceeds 1M pixels, and strips share the normal image cache.
const maxScanPixels = 128 << 20

// Banded is true for a strip of a large image. A persistent scaling
// cache keyed by its raster would pin the original strip after eviction.
func (im *Image) Banded() bool { return im.bands != nil }

type imageBands struct {
	src        stream
	parts      []*Image
	flate, png bool
}

func (in *interpreter) splitImage(im *Image, filters, options array) bool {
	if im.bits != 8 || im.components != 1 && im.components != 3 || im.palette != nil || im.decode != nil ||
		im.jpeg || im.fax != nil || len(filters) > 1 {
		return false
	}
	bands := &imageBands{src: im.src}
	if len(filters) == 1 {
		if filters[0] != name("FlateDecode") && filters[0] != name("Fl") {
			return false
		}
		bands.flate = true
		d, _ := options[0].(dict)
		if pred := in.number(d["Predictor"]); pred > 1 {
			colors, bits := in.number(d["Colors"]), in.number(d["BitsPerComponent"])
			if pred < 10 || pred > 15 || in.number(d["Columns"]) != im.w ||
				max(colors, 1) != im.components || bits != 0 && bits != 8 {
				return false
			}
			bands.png = true
		}
	}
	height := 1024
	for height*im.w > 1<<20 {
		height /= 2
	}
	if !in.reserveMappings((im.h + height - 1) / height) {
		return false
	}
	for y := 0; y < im.h; y += height {
		bands.parts = append(bands.parts, &Image{w: im.w, h: min(height, im.h-y), components: im.components, bits: im.bits,
			cache: im.cache, bands: bands, band: len(bands.parts)})
	}
	im.bands = bands
	return true
}

// Keep just one decompressor per document. Scrolls through adjacent
// strips continue where the last paint stopped. Seeking back beyond the
// cache restarts the stream, including the preceding PNG predictor row.
type imageScan struct {
	bands      *imageBands
	next       int
	r          io.ReadCloser
	line, prev []byte
}

func (c *imageCache) readBand(im *Image) *image.RGBA {
	b := im.bands
	if !b.flate {
		// Uncompressed rows can seek directly to the requested strip.
		length := int64(im.w * im.h * im.components)
		offset := int64(im.band * b.parts[0].h * im.w * im.components)
		var src io.ReaderAt = b.src.section
		if b.src.section == nil {
			src = bytes.NewReader(b.src.raw)
		}
		rows := &imageScan{bands: b, line: make([]byte, 1+im.w*im.components), r: io.NopCloser(io.NewSectionReader(src, offset, length))}
		pixels := image.NewRGBA(image.Rect(0, 0, im.w, im.h))
		if !rows.readRows(im, pixels) {
			im.failed = true
			return nil
		}
		c.store(im, pixels, color.NRGBA{A: 255})
		return pixels
	}
	if s := c.scan; s != nil && (s.bands != b || s.next > im.band) {
		s.r.Close()
		c.scan = nil
	}
	if c.scan == nil {
		var r io.Reader = bytes.NewReader(b.src.raw)
		if src := b.src.section; src != nil {
			r = io.NewSectionReader(src, 0, src.Size())
		}
		s := &imageScan{bands: b, line: make([]byte, 1+im.w*im.components), prev: make([]byte, 1+im.w*im.components)}
		var err error
		s.r, err = zlib.NewReader(r)
		if err != nil {
			for _, part := range b.parts {
				part.failed = true
			}
			return nil
		}
		c.scan = s
	}
	s := c.scan
	// When jumping far ahead, only allocate bitmaps near the destination.
	keep := min(128, maxImagePixels/(im.w*b.parts[0].h))
	for s.next <= im.band {
		part := b.parts[s.next]
		var pixels *image.RGBA
		if part.pixels == nil && im.band-s.next < keep {
			pixels = image.NewRGBA(image.Rect(0, 0, part.w, part.h))
		}
		if !s.readRows(part, pixels) {
			// Later strips depend on this one. Do not restart a corrupt
			// stream from the beginning for every visible strip.
			for _, part := range b.parts[s.next:] {
				part.failed = true
			}
			s.r.Close()
			c.scan = nil
			return nil
		}
		if pixels != nil {
			c.store(part, pixels, color.NRGBA{A: 255})
		}
		s.next++
	}
	if s.next == len(b.parts) {
		s.r.Close()
		c.scan = nil
	}
	return im.pixels
}

func (s *imageScan) readRows(im *Image, dst *image.RGBA) bool {
	for y := range im.h {
		line := s.line[1:]
		if s.bands.png {
			if _, err := io.ReadFull(s.r, s.line); err != nil || !pngRow(line, s.prev[1:], im.components, s.line[0]) {
				return false
			}
			s.line, s.prev = s.prev, s.line
		} else if _, err := io.ReadFull(s.r, line); err != nil {
			return false
		}
		if dst == nil {
			continue
		}
		row := dst.Pix[y*dst.Stride:][:dst.Stride]
		im.decodeRow(row, line, color.NRGBA{})
	}
	return true
}
