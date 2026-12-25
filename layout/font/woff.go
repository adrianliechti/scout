package font

import (
	"bytes"
	"cmp"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"io"
	"math/bits"
	"slices"
)

// Limits of the fonts unwrapFont decodes.
const (
	maxWebFontSize   = 64 << 20 // decompressed bytes
	maxWebFontTables = 256
)

var (
	errWebFontFormat = errors.New("font: unknown font format")
	errWebFontData   = errors.New("font: malformed font data")
	errWebFontSize   = errors.New("font: font data too large")
)

// webFontError is a panic value that unwrapFont returns as its error.
type webFontError struct{ err error }

func webFontFail(err error) { panic(webFontError{err}) }

// unwrapFont returns the sfnt data of a web font file for sfnt.Parse:
// TrueType and OpenType fonts as they are, the first font of a TrueType
// collection as a font of its own, and WOFF (https://www.w3.org/TR/WOFF/)
// and WOFF2 (https://www.w3.org/TR/WOFF2/) fonts decompressed.
func unwrapFont(data []byte) (out []byte, err error) {
	defer func() {
		if v := recover(); v != nil {
			f, ok := v.(webFontError)
			if !ok {
				panic(v)
			}
			out, err = nil, f.err
		}
	}()
	if len(data) < 4 {
		return nil, errWebFontFormat
	}
	switch string(data[:4]) {
	case "\x00\x01\x00\x00", "true", "OTTO":
		return data, nil
	case "ttcf":
		return unwrapCollection(data), nil
	case "wOFF":
		return unwrapWOFF(data), nil
	case "wOF2":
		return unwrapWOFF2(data), nil
	}
	return nil, errWebFontFormat
}

// checkSFNTVersion fails unless flavor is the version of a TrueType or a
// CFF font.
func checkSFNTVersion(flavor uint32) {
	switch flavor {
	case 0x00010000, sfntTag("true"), sfntTag("OTTO"):
	default:
		webFontFail(errWebFontFormat)
	}
}

func sfntTag(s string) uint32 { return binary.BigEndian.Uint32([]byte(s)) }

// unwrapCollection extracts the first font of a TrueType collection.
func unwrapCollection(data []byte) []byte {
	if len(data) < 16 || u32(data, 8) == 0 {
		webFontFail(errWebFontData)
	}
	off := u32(data, 12)
	if uint64(off)+12 > uint64(len(data)) {
		webFontFail(errWebFontData)
	}
	font := data[off:]
	flavor, n := u32(font, 0), int(u16(font, 4))
	checkSFNTVersion(flavor)
	if n == 0 || n > maxWebFontTables || 12+16*n > len(font) {
		webFontFail(errWebFontData)
	}
	tables := make([]sfntTable, n)
	for i := range tables {
		rec := font[12+16*i:]
		start, length := u32(rec, 8), u32(rec, 12)
		if uint64(start)+uint64(length) > uint64(len(data)) {
			webFontFail(errWebFontData)
		}
		tables[i] = sfntTable{u32(rec, 0), data[start : start+length]}
	}
	return buildSFNT(flavor, tables)
}

// unwrapWOFF decompresses a WOFF font: tables compressed with zlib where
// that makes them smaller.
func unwrapWOFF(data []byte) []byte {
	if len(data) < 44 || u32(data, 8) != uint32(len(data)) || u16(data, 14) != 0 {
		webFontFail(errWebFontData)
	}
	flavor, n := u32(data, 4), int(u16(data, 12))
	checkSFNTVersion(flavor)
	if n == 0 || n > maxWebFontTables || 44+20*n > len(data) {
		webFontFail(errWebFontData)
	}
	tables := make([]sfntTable, n)
	total := 0
	for i := range tables {
		e := data[44+20*i:]
		off, length, orig := u32(e, 4), u32(e, 8), u32(e, 12)
		if uint64(off)+uint64(length) > uint64(len(data)) || length > orig {
			webFontFail(errWebFontData)
		}
		if total += int(orig); total > maxWebFontSize {
			webFontFail(errWebFontSize)
		}
		t := data[off : off+length]
		if length < orig {
			t = inflateTable(t, int(orig))
		}
		tables[i] = sfntTable{u32(e, 0), t}
	}
	return buildSFNT(flavor, tables)
}

// inflateTable decompresses zlib data of n bytes.
func inflateTable(data []byte, n int) []byte {
	zr, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		webFontFail(errWebFontData)
	}
	out := make([]byte, n)
	if _, err := io.ReadFull(zr, out); err != nil {
		webFontFail(errWebFontData)
	}
	// The data ends here, and its checksum matches.
	if k, err := zr.Read(make([]byte, 1)); k != 0 || err != io.EOF {
		webFontFail(errWebFontData)
	}
	return out
}

type sfntTable struct {
	tag  uint32
	data []byte
}

// buildSFNT lays out a font file: the tables sorted by tag, each 4-byte
// aligned and zero-padded, with their checksums and the head table's
// checkSumAdjustment.
func buildSFNT(flavor uint32, tables []sfntTable) []byte {
	out, err := packTables(flavor, tables)
	if err != nil {
		webFontFail(err)
	}
	return out
}

func packTables(flavor uint32, tables []sfntTable) ([]byte, error) {
	return packSFNT(flavor, tables,
		func(t sfntTable) (uint32, int64) { return t.tag, int64(len(t.data)) },
		func(t sfntTable, dst []byte) bool { return copy(dst, t.data) == len(dst) })
}

// packSFNT gives each table its final place before reading any data.
// Installed fonts can read straight from a collection into that space.
func packSFNT[T any](flavor uint32, tables []T, info func(T) (uint32, int64), read func(T, []byte) bool) ([]byte, error) {
	n := len(tables)
	if n == 0 || n > maxWebFontTables {
		return nil, errWebFontData
	}
	slices.SortFunc(tables, func(a, b T) int {
		x, _ := info(a)
		y, _ := info(b)
		return cmp.Compare(x, y)
	})
	size := int64(12 + 16*n)
	var last uint32
	for i, t := range tables {
		tag, length := info(t)
		if i > 0 && tag == last {
			return nil, errWebFontData
		}
		last = tag
		if length < 0 || length > maxWebFontSize-size {
			return nil, errWebFontSize
		}
		size += (length + 3) &^ 3
	}
	out := make([]byte, size)
	be := binary.BigEndian
	log := bits.Len(uint(n)) - 1
	be.PutUint32(out, flavor)
	be.PutUint16(out[4:], uint16(n))
	be.PutUint16(out[6:], uint16(16<<log))       // searchRange
	be.PutUint16(out[8:], uint16(log))           // entrySelector
	be.PutUint16(out[10:], uint16(16*n-16<<log)) // rangeShift
	off, head := 12+16*n, -1
	var sum uint32
	for i, t := range tables {
		tag, length := info(t)
		if !read(t, out[off:off+int(length)]) {
			return nil, errWebFontData
		}
		if tag == sfntTag("head") && length >= 12 {
			head = off
			be.PutUint32(out[off+8:], 0) // checkSumAdjustment
		}
		end := off + (int(length)+3)&^3
		c := sfntChecksum(out[off:end])
		rec := out[12+16*i:]
		be.PutUint32(rec, tag)
		be.PutUint32(rec[4:], c)
		be.PutUint32(rec[8:], uint32(off))
		be.PutUint32(rec[12:], uint32(length))
		sum += c
		off = end
	}
	if head >= 0 {
		sum += sfntChecksum(out[:12+16*n])
		be.PutUint32(out[head+8:], 0xb1b0afba-sum)
	}
	return out, nil
}

// sfntChecksum sums big-endian 32-bit words of 4-byte aligned data.
func sfntChecksum(b []byte) uint32 {
	var s uint32
	for i := 0; i+4 <= len(b); i += 4 {
		s += binary.BigEndian.Uint32(b[i:])
	}
	return s
}
