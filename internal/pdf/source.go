package pdf

import (
	"bytes"
	"io"
)

// Keep a small window for the nearby dictionaries and table entries
// that make up a PDF index. A stream retains its file range, never the
// window. This also lets a painter read an image independently of the
// page decoder's current position.
type source struct {
	data       []byte
	reader     io.ReaderAt
	base, size int64
	window     []byte
	start      int64
}

const windowSize = 32 << 10

func (f *file) header() int {
	b := f.block(0)
	return bytes.Index(b[:min(len(b), 1024)], []byte("%PDF-"))
}

func (f *file) block(at int64) []byte {
	if at < 0 || at >= f.size || f.err != nil {
		return nil
	}
	if f.reader == nil {
		return f.data[at:]
	}
	if i := at - f.start; i >= 0 && int64(len(f.window))-i >= min(1024, f.size-at) {
		return f.window[i:]
	}
	return f.read(at, windowSize)
}

func (f *file) read(at int64, n int) []byte {
	if f.err != nil || at < 0 || at >= f.size {
		return nil
	}
	if err := f.ctx.Err(); err != nil {
		f.err = err
		return nil
	}
	size := min(int64(n), f.size-at)
	// No parsed object aliases the lexer's input window. Reuse it for
	// the next seek, but don't keep an unusually large object's buffer.
	var buf []byte
	if size <= windowSize {
		if f.window == nil {
			f.window = make([]byte, windowSize)
		}
		f.window, f.start = f.window[:size], at
		buf = f.window
	} else {
		buf = make([]byte, size)
	}
	if n, err := f.reader.ReadAt(buf, f.base+at); n != len(buf) {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		f.err = err
		return nil
	}
	return buf
}

// Objects (as opposed to their streams) are normally small. Grow the
// window only if an object runs up against its end.
func (f *file) objectAt(at int64) (object, int, error) {
	b := f.block(at)
	for {
		if f.err != nil {
			return nil, 0, f.err
		}
		o, n, err := parseObject(b)
		if n+16 < len(b) || at+int64(len(b)) >= f.size || f.reader == nil {
			return o, n, err
		}
		if len(b) >= maxStream {
			return nil, 0, errStreamLimit
		}
		b = f.read(at, min(maxStream, len(b)*2))
	}
}

func (f *file) lastIndex(end int64, token string) int64 {
	if f.reader == nil {
		return int64(bytes.LastIndex(f.data[:end], []byte(token)))
	}
	for end > 0 {
		at := max(0, end-windowSize)
		b := f.read(at, int(end-at))
		if i := bytes.LastIndex(b, []byte(token)); i >= 0 {
			return at + int64(i)
		}
		if at == 0 || f.err != nil {
			break
		}
		end = at + int64(len(token)-1)
	}
	return -1
}

func (f *file) index(at, end int64, token string) int64 {
	for end-at >= int64(len(token)) {
		b := f.block(at)
		b = b[:min(int64(len(b)), end-at)]
		if len(b) < len(token) {
			break
		}
		if i := bytes.Index(b, []byte(token)); i >= 0 {
			return at + int64(i)
		}
		at += int64(len(b) - len(token) + 1)
	}
	return -1
}

func (f *file) streamAt(d dict, start int64, length int) *stream {
	s := &stream{dict: d}
	if f.reader == nil {
		s.raw = f.data[start : start+int64(length)]
	} else {
		s.section = io.NewSectionReader(f.reader, f.base+start, int64(length))
	}
	return s
}
