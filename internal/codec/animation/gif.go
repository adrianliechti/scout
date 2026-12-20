package animation

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/draw"
	"image/gif"
	"time"
)

// Count image descriptors before DecodeAll, which otherwise allocates
// every frame of a potentially tiny, highly compressed file.
func gifFrames(data []byte, limit int) int {
	if len(data) < 13 {
		return 0
	}
	table := func(flags byte) int {
		if flags&128 != 0 {
			return 6 << (flags & 7)
		}
		return 0
	}
	pos := 13 + table(data[10])
	count := 0
	for pos < len(data) {
		switch data[pos] {
		case 0x3b:
			return count
		case 0x21:
			pos += 2 // extension and label
		case 0x2c:
			if len(data)-pos < 11 {
				return 0
			}
			count++
			if count > limit {
				return count
			}
			pos += 11 + table(data[pos+9]) // descriptor, local palette and LZW code size
		default:
			return 0
		}
		for {
			if pos >= len(data) {
				return 0
			}
			n := int(data[pos])
			pos++
			if n == 0 {
				break
			}
			pos += n
		}
	}
	return 0
}

func decodeGIF(data []byte) (image.Image, error) {
	if len(data) < 13 {
		return nil, errInvalid
	}
	w, h := int(binary.LittleEndian.Uint16(data[6:])), int(binary.LittleEndian.Uint16(data[8:]))
	limit := capacity(w, h)
	if limit == 0 {
		return nil, errInvalid
	}
	n := gifFrames(data, limit)
	if n == 0 {
		return nil, errInvalid
	}
	if n > limit {
		return gif.Decode(bytes.NewReader(data))
	}
	g, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var b builder
	b.bounds = image.Rect(0, 0, w, h)
	// GIF's nonzero loop count specifies repetitions after the initial play.
	if g.LoopCount < 0 {
		b.plays = 1
	} else if g.LoopCount > 0 {
		b.plays = uint32(g.LoopCount) + 1
	}
	for i, im := range g.Image {
		dispose := keep
		switch g.Disposal[i] {
		case gif.DisposalBackground:
			dispose = background
		case gif.DisposalPrevious:
			dispose = previous
		}
		b.add(im, im.Bounds(), time.Duration(g.Delay[i])*10*time.Millisecond, draw.Over, dispose)
	}
	return b.result()
}
