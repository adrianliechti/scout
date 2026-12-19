package font

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"io"
	"sort"

	"golang.org/x/image/font/sfnt"
)

// Fonts from data: the web fonts a page loads (@font-face, FontFace).

// ErrFormat reports font data scout can't read: no TrueType, OpenType or
// WOFF font (WOFF2 among them).
var ErrFormat = errors.New("font: unsupported font format")

// Parse reads a font from TrueType or OpenType (CFF) data, or from WOFF
// 1.0, which wraps them. name names the face (Name); an empty name takes the
// font's PostScript name.
func Parse(data []byte, name string) (*Font, error) {
	if len(data) < 4 {
		return nil, ErrFormat
	}
	switch string(data[:4]) {
	case "wOFF":
		var err error
		if data, err = decodeWOFF(data); err != nil {
			return nil, err
		}
	case "\x00\x01\x00\x00", "OTTO", "true":
	default:
		return nil, ErrFormat // WOFF2, collections, Type 1
	}
	f := &Font{file: name}
	var err error
	f.once.Do(func() { err = f.parseData(data) })
	if err != nil {
		return nil, err
	}
	tables := tableDir(data)
	if t := tables["OS/2"]; len(t) >= 64 {
		sel := u16(t, 62)
		f.bold = u16(t, 4) >= 600 || sel&(1<<5) != 0
		f.ital = sel&(1|1<<9) != 0
	} else if t := tables["head"]; len(t) >= 46 {
		style := u16(t, 44) // macStyle
		f.bold, f.ital = style&1 != 0, style&2 != 0
	}
	if f.file == "" {
		var buf sfnt.Buffer
		if s, err := f.sf.Name(&buf, sfnt.NameIDPostScript); err == nil {
			f.file = s
		}
	}
	return f, nil
}

// maxFontSize bounds the decompressed size of a WOFF font.
const maxFontSize = 64 << 20

// decodeWOFF unwraps a WOFF 1.0 font (https://www.w3.org/TR/WOFF/): its
// tables, zlib-compressed one by one, back into an OpenType file.
func decodeWOFF(b []byte) ([]byte, error) {
	if len(b) < 44 {
		return nil, ErrFormat
	}
	flavor := b[4:8]
	n := int(u16(b, 12))
	if 44+20*n > len(b) || int(u32(b, 16)) > maxFontSize {
		return nil, ErrFormat
	}
	type table struct {
		tag      []byte
		checksum uint32
		data     []byte
	}
	tables := make([]table, 0, n)
	for i := 0; i < n; i++ {
		e := b[44+20*i:]
		off, comp, orig := int(u32(e, 4)), int(u32(e, 8)), int(u32(e, 12))
		if off < 0 || comp < 0 || off+comp > len(b) || orig > maxFontSize || comp > orig {
			return nil, ErrFormat
		}
		data := b[off : off+comp]
		if comp < orig {
			zr, err := zlib.NewReader(bytes.NewReader(data))
			if err != nil {
				return nil, ErrFormat
			}
			out := make([]byte, orig)
			if _, err := io.ReadFull(zr, out); err != nil {
				return nil, ErrFormat
			}
			data = out
		}
		tables = append(tables, table{tag: e[:4], checksum: u32(e, 16), data: data})
	}
	sort.Slice(tables, func(i, j int) bool { return bytes.Compare(tables[i].tag, tables[j].tag) < 0 })
	// the OpenType header, then the table records and their data, each
	// padded to four bytes
	pow := 1
	for pow*2 <= n {
		pow *= 2
	}
	out := make([]byte, 12+16*n)
	copy(out, flavor)
	binary.BigEndian.PutUint16(out[4:], uint16(n))
	binary.BigEndian.PutUint16(out[6:], uint16(pow*16))
	binary.BigEndian.PutUint16(out[8:], uint16(log2(pow)))
	binary.BigEndian.PutUint16(out[10:], uint16(n*16-pow*16))
	for i, t := range tables {
		rec := out[12+16*i:]
		copy(rec, t.tag)
		binary.BigEndian.PutUint32(rec[4:], t.checksum)
		binary.BigEndian.PutUint32(rec[8:], uint32(len(out)))
		binary.BigEndian.PutUint32(rec[12:], uint32(len(t.data)))
		out = append(out, t.data...)
		for len(out)%4 != 0 {
			out = append(out, 0)
		}
	}
	return out, nil
}

func log2(n int) int {
	k := 0
	for n > 1 {
		n >>= 1
		k++
	}
	return k
}
