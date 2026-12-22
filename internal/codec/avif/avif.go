// Package avif decodes AVIF still pictures in pure Go.
//
// It decodes 8- and 10-bit AV1 key frames, alone or in a grid. It adds no film
// grain. 12 bits, superresolution, layers and other derived items are errors, so
// callers can use a fallback.
// See https://aomediacodec.github.io/av1-avif/ and
// https://aomediacodec.github.io/av1-spec/av1-spec.pdf.
package avif

import (
	"image"
	"image/color"
)

// All bitstream reads fail through one of these two errors. Let programming
// errors propagate, including array bounds errors.
func catch(err *error) {
	if v := recover(); v != nil {
		switch v {
		case invalid:
			*err = invalid
		case unsupported:
			*err = unsupported
		default:
			panic(v)
		}
	}
}

// DecodeConfig reads the primary image dimensions without decoding pixels.
func DecodeConfig(data []byte) (cfg image.Config, err error) {
	defer catch(&err)
	file := parse(data)
	w, h := file.main.width, file.main.height
	if file.main.rotation&1 != 0 {
		w, h = h, w
	}
	return image.Config{ColorModel: color.NRGBAModel, Width: w, Height: h}, nil
}

// Decode returns the primary still image, including its optional alpha plane.
func Decode(data []byte) (img image.Image, err error) {
	defer catch(&err)
	file := parse(data)
	f := file.main.decode()
	var alpha *plane
	if file.alpha != nil {
		a := file.alpha.decode()
		if !a.mono || a.width != f.width || a.height != f.height {
			panic(invalid)
		}
		alpha = &a.planes[0]
	}
	out := f.render(file.main, alpha)
	if alpha != nil && file.premultiplied {
		for i := 0; i < len(out.Pix); i += 4 {
			if a := int(out.Pix[i+3]); a != 0 && a != 255 {
				for j := range 3 {
					out.Pix[i+j] = uint8(min(255, (int(out.Pix[i+j])*255+a/2)/a))
				}
			}
		}
	}
	return out, nil
}

// A still picture consists of a sequence header and a key frame, either as
// one OBU_FRAME or a header followed by an OBU_TILE_GROUP.
func (it *item) decode() *frame {
	if !it.grid {
		f := &frame{width: it.width, height: it.height}
		it.decodeInto(f)
		return f
	}
	var whole *frame
	for i, c := range it.cells {
		f := c.decode()
		if whole == nil {
			whole = &frame{width: it.width, height: it.height, depth: f.depth, subX: f.subX, subY: f.subY,
				matrix: f.matrix, full: f.full, mono: f.mono}
			for p := range f.channels() {
				sx, sy := f.subsampling(p)
				w, h := (it.width+sx)>>sx, (it.height+sy)>>sy
				whole.planes[p] = plane{depth: f.depth, w: w, h: h, stride: w, pix: make([]sample, w*h)}
			}
		}
		if f.depth != whole.depth || f.subX != whole.subX || f.subY != whole.subY || f.mono != whole.mono ||
			f.width&f.subX != 0 || f.height&f.subY != 0 {
			panic(invalid)
		}
		for p := range f.channels() {
			sx, sy := f.subsampling(p)
			src, dst := &f.planes[p], &whole.planes[p]
			x, y := i%it.cols*f.width>>sx, i/it.cols*f.height>>sy
			w, h := min(f.width>>sx, dst.w-x), min(f.height>>sy, dst.h-y)
			for j := range max(0, h) {
				if w > 0 {
					copy(dst.pix[(y+j)*dst.stride+x:][:w], src.pix[j*src.stride:])
				}
			}
		}
	}
	return whole
}

func (it *item) decodeInto(f *frame) {
	var haveSeq, haveHeader, done bool
	for _, stream := range []cursor{it.config, it.payload} {
		for len(stream) != 0 {
			header := stream.uint(1)
			if header&0x81 != 0 {
				panic(invalid)
			}
			if header&4 != 0 {
				stream.take(1)
			}
			size := uint64(len(stream))
			if header&2 != 0 {
				size = 0
				for shift := 0; ; shift += 7 {
					if shift >= 56 {
						panic(invalid)
					}
					b := stream.uint(1)
					size |= (b & 127) << shift
					if b < 128 {
						break
					}
				}
			}
			if size > uint64(len(stream)) {
				panic(invalid)
			}
			r := reader{data: stream.take(int(size))}
			switch header >> 3 {
			case 1:
				if haveSeq || haveHeader {
					panic(unsupported)
				}
				f.sequence(&r)
				haveSeq = true
			case 3, 6:
				if !haveSeq || haveHeader {
					panic(invalid)
				}
				f.frameHeader(&r)
				haveHeader = true
				if header>>3 == 6 {
					if r.read((-r.pos)&7) != 0 {
						panic(invalid)
					}
					done = f.tileGroup(r.data[r.pos/8:])
					if !done {
						panic(invalid)
					}
				}
			case 4:
				if !haveHeader || done {
					panic(unsupported)
				}
				done = f.tileGroup(r.data)
			case 2, 5, 15: // temporal delimiter, metadata, padding
			default:
				panic(unsupported)
			}
		}
	}
	if !done {
		panic(invalid)
	}
	f.postprocess()
}

func (f *frame) render(it *item, alpha *plane) *image.NRGBA {
	w, h := f.width, f.height
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	if it.nclx {
		f.matrix, f.full = it.matrix, it.full
	}
	// CICP matrix coefficients, using fixed point for the inner loop.
	kr, kb := 0.299, 0.114
	switch f.matrix {
	case 0:
		if f.subX != 0 {
			panic(invalid)
		}
	case 1:
		kr, kb = 0.2126, 0.0722
	case 2, 5, 6:
	case 9:
		kr, kb = 0.2627, 0.0593
	default:
		panic(unsupported)
	}
	// Scale the entire coded range to eight display bits, including
	// the two extra bits of a 10-bit sample in the matrix multiplication.
	shift := f.depth - 8
	mid := 128 << shift
	maxValue := (1 << f.depth) - 1
	fullScale := 65536.0 * 255 / float64(maxValue)
	y0, ys, cs := 0, int(fullScale+0.5), fullScale
	if !f.full {
		y0, ys, cs = 16<<shift, 76309>>shift, 65536.0*255/float64(int(224)<<shift)
	}
	rv, bu := int(2*(1-kr)*cs+0.5), int(2*(1-kb)*cs+0.5)
	gu, gv := int(2*kb*(1-kb)/(1-kr-kb)*cs+0.5), int(2*kr*(1-kr)/(1-kr-kb)*cs+0.5)
	luma, chroma := &f.planes[0], f.planes[1:]
	var flat []sample // chroma without color
	if f.mono {
		flat = make([]sample, w>>f.subX+1)
		for i := range flat {
			flat[i] = sample(mid)
		}
	}
	for y := range h {
		out := dst.Pix[y*dst.Stride:][:4*w]
		us, vs := flat, flat
		if !f.mono {
			us = chroma[0].pix[y>>f.subY*chroma[0].stride:][:(w-1)>>f.subX+1]
			vs = chroma[1].pix[y>>f.subY*chroma[1].stride:][:len(us)]
		}
		var r, g, b int
		for x, l := range luma.pix[y*luma.stride:][:w] {
			px := out[4*x:][:4]
			if f.matrix == 0 && !f.mono {
				px[0], px[1], px[2] = clip((int(vs[x])*ys+32768)>>16), clip((int(l)*ys+32768)>>16), clip((int(us[x])*ys+32768)>>16)
				px[3] = 255
				continue
			}
			if x&f.subX == 0 {
				u, v := int(us[x>>f.subX])-mid, int(vs[x>>f.subX])-mid
				r, g, b = rv*v, -gu*u-gv*v, bu*u
			}
			yy := (int(l)-y0)*ys + 32768
			px[0], px[1], px[2], px[3] = clip((yy+r)>>16), clip((yy+g)>>16), clip((yy+b)>>16), 255
		}
		if alpha != nil {
			limit := 1<<alpha.depth - 1
			for x, a := range alpha.pix[y*alpha.stride:][:w] {
				out[4*x+3] = byte((int(a)*255 + limit/2) / limit)
			}
		}
	}
	return orient(dst, it.rotation, it.mirror)
}

// orient turns img by rotation quarters to the left and then mirrors it left
// to right (1) or top to bottom (2).
func orient(img *image.NRGBA, rotation, mirror int) *image.NRGBA {
	if rotation|mirror == 0 {
		return img
	}
	sw, sh := img.Rect.Dx(), img.Rect.Dy()
	w, h := sw, sh
	if rotation&1 != 0 {
		w, h = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range sh {
		for x := range sw {
			i, j := x, y
			switch rotation {
			case 1:
				i, j = y, h-1-x
			case 2:
				i, j = w-1-x, h-1-y
			case 3:
				i, j = w-1-y, x
			}
			switch mirror {
			case 1:
				i = w - 1 - i
			case 2:
				j = h - 1 - j
			}
			copy(dst.Pix[j*dst.Stride+4*i:][:4], img.Pix[y*img.Stride+4*x:][:4])
		}
	}
	return dst
}
