package animation

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/draw"
	"time"

	"golang.org/x/image/webp"
)

var le = binary.LittleEndian

func le24(b []byte) int { return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 }

// WebP RIFF animation chunks. As in web browsers, use transparent black
// for the canvas and cleared areas. ANIM's background color is a hint.
func decodeWebP(data []byte) (image.Image, error) {
	size := uint64(le.Uint32(data[4:])) + 8
	if size > uint64(len(data)) || size < 30 || le.Uint32(data[16:]) != 10 {
		return nil, errInvalid
	}
	w, h := le24(data[24:])+1, le24(data[27:])+1
	limit := capacity(w, h)
	if limit == 0 {
		return nil, errInvalid
	}
	var b builder
	b.bounds = image.Rect(0, 0, w, h)
	seenAnim := false
	for rest := data[30:size]; len(rest) != 0; {
		if len(rest) < 8 {
			return nil, errInvalid
		}
		n := uint64(le.Uint32(rest[4:]))
		padded := n + (n & 1)
		if padded > uint64(len(rest)-8) {
			return nil, errInvalid
		}
		kind, chunk := string(rest[:4]), rest[8:8+n]
		rest = rest[8+padded:]
		switch kind {
		case "ANIM":
			if seenAnim || n != 6 {
				return nil, errInvalid
			}
			seenAnim = true
			b.plays = uint32(le.Uint16(chunk[4:]))
		case "ANMF":
			if !seenAnim || n < 24 {
				return nil, errInvalid
			}
			if len(b.frames) >= limit {
				return b.frames[0], nil
			}
			x, y := le24(chunk)*2, le24(chunk[3:])*2
			fw, fh := le24(chunk[6:])+1, le24(chunk[9:])+1
			if x > w-fw || y > h-fh {
				return nil, errInvalid
			}
			delay := time.Duration(le24(chunk[12:])) * time.Millisecond
			flags := chunk[15]
			op := draw.Over
			if flags&2 != 0 {
				op = draw.Src
			}
			// Give the existing WebP decoder a standalone extended image.
			// VP8X supplies bounds for both the alpha plane and the bitstream.
			frame := make([]byte, 30, 30+len(chunk)-16)
			copy(frame, data[:30])
			frame[20] = 0
			if string(chunk[16:20]) == "ALPH" {
				frame[20] = 16
			}
			copy(frame[24:], chunk[6:12])
			frame = append(frame, chunk[16:]...)
			le.PutUint32(frame[4:], uint32(len(frame)-8))
			src, err := webp.Decode(bytes.NewReader(frame))
			if err != nil {
				return nil, err
			}
			if src.Bounds().Dx() != fw || src.Bounds().Dy() != fh {
				return nil, errInvalid
			}
			b.add(src, image.Rect(x, y, x+fw, y+fh), delay, op, int(flags&1))
		}
	}
	return b.result()
}
