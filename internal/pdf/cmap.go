package pdf

import (
	"bytes"
	"encoding/binary"
	"strings"
	"unicode/utf16"
)

// Unlike text in a page stream, metadata, action strings and ActualText
// use PDFDocEncoding, or Unicode with a byte order mark.
func documentString(s []byte) string {
	switch {
	case bytes.HasPrefix(s, []byte{0xfe, 0xff}):
		return utf16String(s[2:], binary.BigEndian)
	case bytes.HasPrefix(s, []byte{0xff, 0xfe}):
		return utf16String(s[2:], binary.LittleEndian)
	case bytes.HasPrefix(s, []byte{0xef, 0xbb, 0xbf}):
		return strings.ToValidUTF8(string(s[3:]), "�")
	}
	var b strings.Builder
	for _, c := range s {
		r := rune(c)
		switch {
		case c >= 0x18 && c <= 0x1f:
			r = []rune("˘ˇˆ˙˝˛˚˜")[c-0x18]
		case c >= 0x80 && c <= 0xa0:
			r = []rune("•†‡…—–ƒ⁄‹›−‰„“”‘’‚™ﬁﬂŁŒŠŸŽıłœšž�€")[c-0x80]
		}
		b.WriteRune(r)
	}
	return b.String()
}

func utf16String(b []byte, order binary.ByteOrder) string {
	if len(b) == 2 {
		return string(rune(order.Uint16(b)))
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = order.Uint16(b[i*2:])
	}
	return string(utf16.Decode(u))
}

// A CMap distinguishes codes by their length as well as their value.
// Encoding maps codes to character IDs (for glyphs and metrics), and
// ToUnicode maps the original codes to strings (for reading and copying).
type code struct {
	value uint32
	n     int
}

type codeRange struct {
	lo, hi uint32
	n      int
}

type cmap struct {
	spaces  []codeRange
	unicode map[code]string
	cids    map[code]uint16
}

func sourceCode(o object) code {
	b, _ := o.(pdfString)
	if len(b) > 4 {
		return code{}
	}
	c := code{n: len(b)}
	for _, v := range b {
		c.value = c.value<<8 | uint32(v)
	}
	return c
}

func (m *cmap) next(b []byte) code {
	var v uint32
	for i, x := range b[:min(len(b), 4)] {
		v = v<<8 | uint32(x)
		for _, r := range m.spaces {
			if i+1 == r.n && v >= r.lo && v <= r.hi {
				return code{v, r.n}
			}
		}
	}
	if len(m.spaces) == 0 && len(b) >= 2 {
		return code{uint32(binary.BigEndian.Uint16(b)), 2}
	}
	return code{uint32(b[0]), 1}
}

// Bound expansion across all fonts. A short range declaration can name
// billions of characters even though a CID can only be 16 bits long.
func (d *decoder) reserveMappings(n int) bool {
	d.mappings += n
	if d.mappings > 1_000_000 {
		d.err = ErrLimit
	}
	return d.err == nil
}

func (d *decoder) readCMap(o object, m *cmap, encoding bool) {
	s, ok := d.resolve(o).(*stream)
	if !ok {
		return
	}
	data, err := d.streamBytes(s)
	if err != nil {
		return
	}
	if encoding {
		m.cids = make(map[code]uint16)
	} else {
		m.unicode = make(map[code]string)
	}
	// CMaps use the same strings, arrays and operator syntax as page
	// content. Only process mapping declarations, never PostScript.
	err = d.walk(data, func(op operation) error {
		if err := d.ctx.Err(); err != nil {
			return err
		}
		a := op.args
		switch op.op {
		case "endcodespacerange":
			if !encoding && len(m.spaces) > 0 {
				return nil
			}
			for len(a) >= 2 && len(m.spaces) < 64 {
				lo, hi := sourceCode(a[0]), sourceCode(a[1])
				if lo.n > 0 && lo.n == hi.n {
					m.spaces = append(m.spaces, codeRange{lo.value, hi.value, lo.n})
				}
				a = a[2:]
			}
		case "endbfchar", "endbfrange", "endcidchar", "endcidrange":
			if strings.HasPrefix(op.op, "endcid") != encoding {
				return nil
			}
			step := 2
			if strings.HasSuffix(op.op, "range") {
				step = 3
			}
			for len(a) >= step {
				c, last := sourceCode(a[0]), sourceCode(a[step-2])
				dst := a[step-1]
				a = a[step:]
				if c.n == 0 || c.n != last.n || c.value > last.value || last.value-c.value >= 65536 {
					continue
				}
				n := int(last.value-c.value) + 1
				if !d.reserveMappings(n) {
					return d.err
				}
				if encoding {
					if cid, ok := integer(dst); ok && cid >= 0 && cid <= 65536-int64(n) {
						for i := range n {
							m.cids[c] = uint16(int(cid) + i)
							c.value++
						}
					}
					continue
				}
				values, _ := dst.(array)
				base, _ := dst.(pdfString)
				if len(base) > 128 {
					continue
				}
				b := bytes.Clone(base)
				for i := range n {
					if i < len(values) {
						b, _ = values[i].(pdfString)
					} else if values != nil {
						break
					}
					if len(b) > 0 && len(b) <= 128 {
						m.unicode[c] = utf16String(b, binary.BigEndian)
					}
					c.value++
					if values == nil {
						for j := len(b) - 1; j >= 0; j-- {
							b[j]++
							if b[j] != 0 {
								break
							}
						}
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		d.err = err
	}
}
