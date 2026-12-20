package animation

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/draw"
	"image/png"
	"time"
)

const pngMagic = "\x89PNG\r\n\x1a\n"

var be = binary.BigEndian

func pngChunk(dst []byte, kind string, data []byte) []byte {
	dst = be.AppendUint32(dst, uint32(len(data)))
	i := len(dst)
	dst = append(dst, kind...)
	dst = append(dst, data...)
	return be.AppendUint32(dst, crc32.ChecksumIEEE(dst[i:]))
}

// PNG 3 §4.9. The default IDAT image belongs to the animation only
// when an fcTL precedes it. Rebuild each subimage as an ordinary PNG,
// inheriting the global palette, transparency and interlace mode.
func decodePNG(data []byte) (image.Image, error) {
	var b builder
	var header, shared, frame []byte
	var count, seq uint32
	var seenIDAT, hasData, defaultFrame bool
	var rect image.Rectangle
	var delay time.Duration
	var dispose int
	var op draw.Op
	flush := func() error {
		if frame == nil {
			return nil
		}
		if !hasData || uint32(len(b.frames)) >= count {
			return errInvalid
		}
		frame = pngChunk(frame, "IEND", nil)
		src, err := png.Decode(bytes.NewReader(frame))
		if err != nil {
			return err
		}
		b.add(src, rect, delay, op, dispose)
		frame = nil
		hasData = false
		return nil
	}
	for rest := data[8:]; len(rest) >= 12; {
		n := be.Uint32(rest)
		if uint64(n) > uint64(len(rest)-12) {
			return nil, errInvalid
		}
		kind, payload := string(rest[4:8]), rest[8:8+n]
		if crc32.ChecksumIEEE(rest[4:8+n]) != be.Uint32(rest[8+n:]) {
			return nil, errInvalid
		}
		chunk := rest[:12+n]
		rest = rest[12+n:]
		if header == nil && kind != "IHDR" {
			return nil, errInvalid
		}
		if kind == "fcTL" || kind == "fdAT" {
			if count == 0 || n < 4 || be.Uint32(payload) != seq {
				return nil, errInvalid
			}
			seq++
			payload = payload[4:]
		}
		switch kind {
		case "IHDR":
			if header != nil || n != 13 {
				return nil, errInvalid
			}
			header = bytes.Clone(payload)
			w, h := int(be.Uint32(header)), int(be.Uint32(header[4:]))
			if w <= 0 || h <= 0 {
				return nil, errInvalid
			}
			b.bounds = image.Rect(0, 0, w, h)
		case "acTL":
			if n != 8 || count != 0 || seenIDAT {
				return nil, errInvalid
			}
			count, b.plays = be.Uint32(payload), be.Uint32(payload[4:])
			if count == 0 {
				return nil, errInvalid
			}
			if count > uint32(capacity(b.bounds.Dx(), b.bounds.Dy())) {
				return nil, nil
			}
		case "PLTE", "tRNS":
			if seenIDAT || len(shared)+len(chunk) > 2048 {
				return nil, errInvalid
			}
			shared = append(shared, chunk...)
			if frame != nil { // the first fcTL may precede PLTE and tRNS
				frame = append(frame, chunk...)
			}
		case "fcTL":
			if n != 26 || payload[20] > 2 || payload[21] > 1 {
				return nil, errInvalid
			}
			if err := flush(); err != nil {
				return nil, err
			}
			w, h := int(be.Uint32(payload)), int(be.Uint32(payload[4:]))
			x, y := int(be.Uint32(payload[8:])), int(be.Uint32(payload[12:]))
			if w <= 0 || h <= 0 || x < 0 || y < 0 || x > b.bounds.Dx()-w || y > b.bounds.Dy()-h {
				return nil, errInvalid
			}
			rect = image.Rect(x, y, x+w, y+h)
			defaultFrame = !seenIDAT
			if defaultFrame && rect != b.bounds {
				return nil, errInvalid
			}
			num, den := be.Uint16(payload[16:]), be.Uint16(payload[18:])
			if den == 0 {
				den = 100
			}
			delay = time.Duration(num) * time.Second / time.Duration(den)
			dispose, op = int(payload[20]), draw.Src
			if payload[21] == 1 {
				op = draw.Over
			}
			copy(header[:8], payload[:8])
			frame = pngChunk([]byte(pngMagic), "IHDR", header)
			frame = append(frame, shared...)
		case "IDAT":
			if count == 0 {
				return nil, nil
			}
			if frame != nil && !defaultFrame {
				return nil, errInvalid
			}
			seenIDAT = true
			if defaultFrame {
				frame = append(frame, chunk...)
				hasData = true
			}
		case "fdAT":
			if !seenIDAT || frame == nil || defaultFrame {
				return nil, errInvalid
			}
			frame = pngChunk(frame, "IDAT", payload)
			hasData = true
		case "IEND":
			if err := flush(); err != nil {
				return nil, err
			}
			if n != 0 || !seenIDAT || count != uint32(len(b.frames)) {
				return nil, errInvalid
			}
			return b.result()
		default:
			if kind[0]&32 == 0 {
				return nil, errInvalid
			}
		}
	}
	return nil, errInvalid
}
