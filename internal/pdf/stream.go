package pdf

import (
	"bytes"
	"compress/zlib"
	"encoding/ascii85"
	"errors"
	"fmt"
	"io"
)

var errPageLimit = fmt.Errorf("%w: page contents", ErrLimit)
var errStreamLimit = fmt.Errorf("%w: PDF stream size", ErrLimit)

type streamResult struct {
	data []byte
	err  error
}

// streamBytes decodes a stream once per object.
func (f *file) streamBytes(o object) ([]byte, error) {
	return f.readStream(o, false)
}

func (f *file) readStream(o object, page bool) ([]byte, error) {
	s, ok := f.resolve(o).(*stream)
	if f.err != nil {
		return nil, f.err
	}
	if !ok {
		return nil, errors.New("pdf: expected stream")
	}
	if result, ok := f.streams[s]; ok {
		return result.data, result.err
	}
	data, err := f.decode(s, min(maxStream, maxDecoded-f.decoded))
	if page && err == errStreamLimit && f.decoded <= maxDecoded-maxStream {
		// Isolate a single oversized page, charging its full allowance.
		f.decoded += maxStream
		err = errPageLimit
	} else if errors.Is(err, ErrLimit) {
		f.err = err
		return nil, err
	}
	// Damaged pages can have a usable prefix. Cache failures as well,
	// so references to the same bad stream do not decompress it again.
	if f.streams == nil {
		f.streams = make(map[*stream]streamResult)
	}
	f.decoded += len(data)
	f.streams[s] = streamResult{data, err}
	return data, err
}

func (f *file) decode(s *stream, limit int) ([]byte, error) {
	data := s.raw
	if src := s.section; src != nil {
		if src.Size() > int64(max(maxStream, limit)) {
			return nil, errStreamLimit
		}
		data = make([]byte, src.Size())
		if _, err := src.ReadAt(data, 0); err != nil && len(data) > 0 {
			return nil, err
		}
	}
	if len(data) > max(maxStream, limit) {
		return nil, errStreamLimit
	}
	var filters array
	switch v := f.resolve(s.dict["Filter"]).(type) {
	case array:
		filters = v
	case name:
		filters = array{v}
	}
	if len(filters) > 16 {
		return nil, fmt.Errorf("%w: PDF stream filter count", ErrLimit)
	}
	params := f.resolve(s.dict["DecodeParms"])
	var err error
	for i, raw := range filters {
		if f.ctx != nil && f.ctx.Err() != nil {
			return nil, f.ctx.Err()
		}
		param := params
		if a, ok := params.(array); ok {
			param = nil
			if i < len(a) {
				param = a[i]
			}
		}
		d := f.dict(param)
		filter, _ := f.resolve(raw).(name)
		switch filter {
		case "FlateDecode", "Fl":
			// Reuse the 32 KiB sliding window across streams in this file.
			src := bytes.NewReader(data)
			if f.inflater == nil {
				f.inflater, err = zlib.NewReader(src)
			} else {
				err = f.inflater.(zlib.Resetter).Reset(src, nil)
			}
			if err != nil {
				return nil, err
			}
			inflated, err := readBounded(f.inflater, limit)
			f.inflater.Close()
			if err != nil {
				if i == len(filters)-1 && f.number(d["Predictor"]) <= 1 &&
					(errors.Is(err, zlib.ErrChecksum) || errors.Is(err, io.ErrUnexpectedEOF)) {
					return inflated, err
				}
				return nil, err
			}
			data = inflated
		case "LZWDecode", "LZW":
			data, err = decodeLZW(data, d["EarlyChange"] != int64(0), limit)
		case "ASCII85Decode", "A85":
			raw := bytes.TrimPrefix(bytes.TrimSpace(data), []byte("<~"))
			if end := bytes.Index(raw, []byte("~>")); end >= 0 {
				raw = raw[:end]
			}
			data, err = readBounded(ascii85.NewDecoder(bytes.NewReader(raw)), limit)
		case "ASCIIHexDecode", "AHx":
			data = decodeASCIIHex(data)
		case "RunLengthDecode", "RL":
			data, err = decodeRunLength(data, limit)
		case "Crypt":
			return nil, ErrEncrypted
		default:
			return nil, fmt.Errorf("pdf: unsupported stream filter %q", filter)
		}
		if err != nil {
			return nil, err
		}
		// Only these filters define predictors. undoPredictor writes in
		// place and other filters can still alias the caller's input.
		switch filter {
		case "FlateDecode", "Fl", "LZWDecode", "LZW":
		default:
			continue
		}
		if predictor := f.number(d["Predictor"]); predictor > 1 {
			data, err = undoPredictor(data, predictor, f.number(d["Colors"]), f.number(d["Columns"]), f.number(d["BitsPerComponent"]))
			if err != nil {
				return nil, err
			}
		}
	}
	if len(data) > limit {
		return nil, errStreamLimit
	}
	return data, nil
}

func readBounded(r io.Reader, limit int) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if len(b) > limit {
		return nil, errStreamLimit
	}
	return b, err
}

func decodeRunLength(data []byte, limit int) ([]byte, error) {
	var out []byte
	for len(data) > 0 {
		n := int(data[0])
		data = data[1:]
		if n == 128 {
			break
		}
		if n < 128 {
			if len(data) < n+1 {
				return nil, io.ErrUnexpectedEOF
			}
			out = append(out, data[:n+1]...)
			data = data[n+1:]
		} else {
			if len(data) == 0 {
				return nil, io.ErrUnexpectedEOF
			}
			for range 257 - n {
				out = append(out, data[0])
			}
			data = data[1:]
		}
		if len(out) > limit {
			return nil, errStreamLimit
		}
	}
	return out, nil
}

// PDF's default LZW code width grows one entry earlier than compress/lzw.
// Store a prefix and a final byte for each of the at most 4096 dictionary
// entries, expanding each code backwards into a fixed scratch buffer.
func decodeLZW(data []byte, early bool, limit int) ([]byte, error) {
	const clearCode, endCode = 256, 257
	var prefix [4096]uint16
	var suffix, stack [4096]byte
	var out []byte
	var bits uint32
	var available uint
	width, next, prev := uint(9), 258, -1
	change := 0
	if early {
		change = 1
	}
	var first byte
	for {
		for available < width {
			if len(data) == 0 {
				return nil, io.ErrUnexpectedEOF
			}
			bits = bits<<8 | uint32(data[0])
			data = data[1:]
			available += 8
		}
		available -= width
		code := int((bits >> available) & ((1 << width) - 1))
		switch code {
		case clearCode:
			width, next, prev = 9, 258, -1
			continue
		case endCode:
			return out, nil
		}
		if code > next || (code == next && prev < 0) {
			return nil, errors.New("pdf: invalid LZW code")
		}
		k, pos := code, len(stack)
		if code == next {
			pos--
			stack[pos], k = first, prev
		}
		for k >= 258 {
			pos--
			stack[pos], k = suffix[k], int(prefix[k])
		}
		first = byte(k)
		pos--
		stack[pos] = first
		if len(stack)-pos > limit-len(out) {
			return nil, errStreamLimit
		}
		out = append(out, stack[pos:]...)
		if prev >= 0 && next < 4096 {
			prefix[next], suffix[next] = uint16(prev), first
			next++
			if next+change == 1<<width && width < 12 {
				width++
			}
		}
		prev = code
	}
}

func undoPredictor(data []byte, predictor, colors, cols, bits int) ([]byte, error) {
	if colors == 0 {
		colors = 1
	}
	if cols == 0 {
		cols = 1
	}
	if bits == 0 {
		bits = 8
	}
	if colors < 1 || colors > 32 || cols < 1 || cols > maxStream || (bits != 1 && bits != 2 && bits != 4 && bits != 8 && bits != 16) {
		return nil, errors.New("pdf: invalid predictor parameters")
	}
	row := (int64(cols)*int64(colors*bits) + 7) / 8
	if row > maxStream {
		return nil, errStreamLimit
	}
	n, stride := int(row), (colors*bits+7)/8
	if predictor == 2 && bits == 8 && len(data)%n == 0 {
		for i := range data {
			if i%n >= stride {
				data[i] += data[i-stride]
			}
		}
		return data, nil
	}
	if predictor < 10 || predictor > 15 || len(data)%(n+1) != 0 {
		return nil, errors.New("pdf: invalid predictor row")
	}
	// PNG-style rows start with one filter byte. Decode in place, moving
	// the samples back by one more byte for each completed row.
	out := data[:0]
	var prev []byte
	for len(data) > 0 {
		line := data[1 : n+1]
		if !pngRow(line, prev, stride, data[0]) {
			return nil, errors.New("pdf: invalid PNG predictor")
		}
		out = append(out, line...)
		prev = out[len(out)-n:]
		data = data[n+1:]
	}
	return out, nil
}

// pngRow undoes one PNG filter in place, also used when a single
// image is too tall to materialize all its rows at once.
func pngRow(line, prev []byte, stride int, kind byte) bool {
	switch kind {
	case 0:
	case 1:
		for i := stride; i < len(line); i++ {
			line[i] += line[i-stride]
		}
	case 2:
		for i, v := range prev {
			line[i] += v
		}
	case 3, 4:
		for i := range line {
			var left, up, corner byte
			if i >= stride {
				left = line[i-stride]
			}
			if prev != nil {
				up = prev[i]
				if i >= stride {
					corner = prev[i-stride]
				}
			}
			if kind == 3 {
				line[i] += byte((int(left) + int(up)) / 2)
			} else {
				line[i] += paeth(left, up, corner)
			}
		}
	default:
		return false
	}
	return true
}

func paeth(a, b, c byte) byte {
	abs := func(n int) int { return max(n, -n) }
	p := int(a) + int(b) - int(c)
	da, db, dc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	if da <= db && da <= dc {
		return a
	}
	if db <= dc {
		return b
	}
	return c
}
