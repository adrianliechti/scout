package pdf

import (
	"encoding/binary"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/scout/internal/uni"
	"github.com/adrianliechti/scout/layout/font"
)

// PDF fonts supply their own encoding and unkerned advances, independent
// of the face used to draw the outlines. All widths here are in ems.
type typeface struct {
	fallback, embedded  *font.Font
	composite, vertical bool
	symbolic            bool
	base                name
	differences         map[byte]string
	type3               *type3Font
	cmap
	gids         []byte
	widths       map[uint16]float64
	defaultWidth float64
}

func (in *interpreter) getFont(key name) *typeface {
	if face := in.faces[key]; face != nil {
		return face
	}
	src := in.dict(in.res["Font"])[key]
	id, indirect := src.(ref)
	t := in.fonts[id]
	if t == nil || !indirect {
		t = in.readFont(in.dict(src))
		if indirect {
			in.fonts[id] = t
		}
	}
	if in.faces == nil {
		in.faces = make(map[name]*typeface)
	}
	in.faces[key] = t
	return t
}

func (d *decoder) readFont(f dict) *typeface {
	t := &typeface{widths: make(map[uint16]float64)}
	d.fontCount++
	if d.fontCount > 8192 {
		d.err = ErrLimit
		return t
	}
	t.composite = d.name(f["Subtype"]) == "Type0"
	if d.name(f["Subtype"]) == "Type3" {
		t.type3 = d.type3Font(f)
	}
	t.base = d.name(f["Encoding"])
	if t.composite {
		t.vertical = strings.HasSuffix(string(t.base), "-V")
		d.readCMap(f["Encoding"], &t.cmap, true)
	} else if enc := d.dict(f["Encoding"]); enc != nil {
		t.base = d.name(enc["BaseEncoding"])
		t.differences = make(map[byte]string)
		var code int
		diffs := d.array(enc["Differences"])
		if !d.reserveMappings(len(diffs)) {
			return t
		}
		for _, v := range diffs {
			if glyph, ok := v.(name); ok {
				if code >= 0 && code <= 255 {
					t.differences[byte(code)] = glyphName(string(glyph))
					if t.type3 != nil {
						t.type3.names[byte(code)] = glyph
					}
				}
				code++
			} else {
				code = d.number(v)
			}
		}
	}
	d.readCMap(f["ToUnicode"], &t.cmap, false)
	base := d.name(f["BaseFont"])
	if descendants := d.array(f["DescendantFonts"]); t.composite && len(descendants) > 0 {
		f = d.dict(descendants[0])
		if base == "" {
			base = d.name(f["BaseFont"])
		}
	}
	desc := d.dict(f["FontDescriptor"])
	if base == "" {
		base = d.name(desc["FontName"])
	}
	flags := max(0, d.number(desc["Flags"]))
	t.fallback = substitute(string(base), flags)
	t.symbolic = flags&4 != 0 && t.base == ""
	if t.composite {
		t.defaultWidth = 1
		if dw, ok := numeric(d.resolve(f["DW"])); ok {
			t.defaultWidth = dw / 1000
		}
		d.cidWidths(t, d.array(f["W"]))
		t.gids, _ = d.streamBytes(f["CIDToGIDMap"])
	} else {
		unit := 0.001
		if t.type3 != nil {
			unit = t.type3.matrix.A
		}
		missing, _ := numeric(d.resolve(desc["MissingWidth"]))
		t.defaultWidth = missing * unit
		start := d.number(f["FirstChar"])
		for i, v := range d.array(f["Widths"]) {
			if start+i > 255 {
				break
			}
			if w, ok := numeric(d.resolve(v)); ok {
				t.widths[uint16(start+i)] = w * unit
			}
		}
	}
	// Reuse Scout's TrueType and OpenType reader. A partial or unsupported
	// font program can still use the PDF's own character widths.
	for _, key := range []name{"FontFile2", "FontFile3"} {
		s, ok := d.resolve(desc[key]).(*stream)
		if !ok {
			continue
		}
		if _, seen := d.programs[s]; !seen && len(d.programs) < 512 {
			d.programs[s] = nil
			data, err := d.streamBytes(s)
			if err == nil {
				d.programs[s], _ = font.ParseSubset(data, string(base))
			}
		}
		if t.embedded = d.programs[s]; t.embedded != nil {
			break
		}
	}
	if !t.composite && t.base == "" {
		s := string(base)
		switch s[strings.LastIndexByte(s, '+')+1:] {
		case "Symbol", "SymbolMT":
			t.base = "Symbol"
		case "ZapfDingbats":
			t.base = "ZapfDingbats"
		default:
			if t.embedded == nil {
				t.base = "StandardEncoding"
			}
		}
	}
	return t
}

func (d *decoder) cidWidths(t *typeface, a array) {
	for len(a) >= 2 {
		first := d.number(a[0])
		if first < 0 || first > 65535 {
			return
		}
		if widths := d.array(a[1]); widths != nil {
			if !d.reserveMappings(len(widths)) {
				return
			}
			for i, v := range widths {
				if i+first > 65535 {
					break
				}
				if w, ok := numeric(d.resolve(v)); ok {
					t.widths[uint16(first+i)] = w / 1000
				}
			}
			a = a[2:]
		} else if len(a) >= 3 {
			last := d.number(a[1])
			if last < first || last > 65535 || !d.reserveMappings(last-first+1) {
				return
			}
			if w, ok := numeric(d.resolve(a[2])); ok {
				for i := first; i <= last; i++ {
					t.widths[uint16(i)] = w / 1000
				}
			}
			a = a[3:]
		} else {
			return
		}
	}
}

func substitute(base string, flags int) *font.Font {
	s := strings.ToLower(base)
	class := font.Sans
	switch {
	case flags&1 != 0 || strings.Contains(s, "courier") || strings.Contains(s, "mono") || strings.Contains(s, "cmtt"):
		class = font.Mono
	case flags&2 != 0 || strings.Contains(s, "nimbusrom") || strings.Contains(s, "times") || strings.Contains(s, "serif") || strings.Contains(s, "roman") || strings.Contains(s, "cmr"):
		class = font.Serif
	}
	weight := 400
	if flags&(1<<18) != 0 || strings.Contains(s, "bold") || strings.Contains(s, "black") || strings.Contains(s, "-medi") {
		weight = 700
	}
	italic := flags&64 != 0 || strings.Contains(s, "ital") || strings.Contains(s, "oblique")
	f, _ := font.Face(class, weight, italic)
	return f
}

func (t *typeface) decode(b []byte) (code, uint16, string) {
	c := code{uint32(b[0]), 1}
	if t.composite {
		c = t.next(b)
	}
	cid := uint16(c.value)
	if v, ok := t.cids[c]; ok {
		cid = v
	}
	if s, ok := t.unicode[c]; ok {
		return c, cid, s
	}
	if t.composite {
		return c, cid, string(rune(c.value))
	}
	if s := t.differences[b[0]]; s != "" {
		return c, cid, s
	}
	return c, cid, string(simpleRune(t.base, b[0]))
}

func (t *typeface) advance(cid uint16, text string) float64 {
	if w, ok := t.widths[cid]; ok {
		return w
	}
	if t.defaultWidth != 0 {
		return t.defaultWidth
	}
	var w float64
	for _, r := range text {
		w += t.fallback.Advance(r, 1)
	}
	return w
}

func (t *typeface) glyph(cid uint16, text string) Glyph {
	if f := t.embedded; f != nil {
		var id uint16
		if t.composite {
			id = cid
			if i := int(cid) * 2; i+2 <= len(t.gids) {
				id = binary.BigEndian.Uint16(t.gids[i:])
			}
		} else {
			r, _ := utf8.DecodeRuneInString(text)
			codes := [3]rune{r, rune(cid), 0xf000 + rune(cid)}
			if t.symbolic {
				// A symbolic TrueType subset can assign arbitrary byte
				// codes to outlines. Its ToUnicode map describes copying,
				// even when the Unicode value names a different outline.
				codes = [3]rune{rune(cid), 0xf000 + rune(cid), r}
			}
			for _, code := range codes {
				if id = uint16(f.Glyph(code)); id != 0 {
					break
				}
			}
		}
		if id != 0 && int(id) < f.SFNT().NumGlyphs() {
			return Glyph{Face: f, ID: id}
		}
	}
	return Glyph{}
}

// The common names in a simple font's Differences array. Handle the
// productive names (e.g. uni0161, eacute, f_f_i) without a glyph list.
var glyphNames = map[string]string{
	"space": " ", "nonbreakingspace": " ", "hyphen": "-", "minus": "−", "endash": "–", "emdash": "—", "bullet": "•",
	"period": ".", "comma": ",", "colon": ":", "semicolon": ";", "ellipsis": "…", "question": "?", "exclam": "!",
	"parenleft": "(", "parenright": ")", "bracketleft": "[", "bracketright": "]", "braceleft": "{", "braceright": "}",
	"quoteleft": "‘", "quoteright": "’", "quotedblleft": "“", "quotedblright": "”", "quotesingle": "'", "quotedbl": "\"",
	"slash": "/", "backslash": "\\", "plus": "+", "equal": "=", "less": "<", "greater": ">", "underscore": "_", "bar": "|",
	"numbersign": "#", "dollar": "$", "percent": "%", "ampersand": "&", "asterisk": "*", "at": "@", "Euro": "€", "sterling": "£",
	"zero": "0", "one": "1", "two": "2", "three": "3", "four": "4", "five": "5", "six": "6", "seven": "7", "eight": "8", "nine": "9",
	"germandbls": "ß", "AE": "Æ", "ae": "æ", "OE": "Œ", "oe": "œ", "Oslash": "Ø", "oslash": "ø", "dotlessi": "ı",
	"fi": "ﬁ", "fl": "ﬂ", "ff": "ﬀ", "ffi": "ﬃ", "ffl": "ﬄ", "copyright": "©", "registered": "®", "trademark": "™",
}

var accents = map[string]rune{
	"grave": 0x300, "acute": 0x301, "circumflex": 0x302, "tilde": 0x303, "macron": 0x304, "breve": 0x306,
	"dotaccent": 0x307, "dieresis": 0x308, "ring": 0x30a, "hungarumlaut": 0x30b, "caron": 0x30c, "cedilla": 0x327, "ogonek": 0x328,
}

func glyphName(s string) string {
	s, _, _ = strings.Cut(s, ".")
	if len(s) > 128 {
		return ""
	}
	var b strings.Builder
	for v := range strings.SplitSeq(s, "_") {
		switch {
		case len(v) == 1:
			b.WriteString(v)
		case glyphNames[v] != "":
			b.WriteString(glyphNames[v])
		case len(v) > 1 && accents[v[1:]] != 0:
			b.WriteString(string(uni.Normalize([]rune{rune(v[0]), accents[v[1:]]}, "NFC")))
		case strings.HasPrefix(v, "uni") && len(v)%4 == 3:
			for i := 3; i < len(v); i += 4 {
				n, err := strconv.ParseUint(v[i:i+4], 16, 16)
				if err != nil {
					return ""
				}
				b.WriteRune(rune(n))
			}
		case strings.HasPrefix(v, "u") && len(v) >= 5 && len(v) <= 7:
			n, err := strconv.ParseUint(v[1:], 16, 32)
			if err != nil || n > unicode.MaxRune {
				return ""
			}
			b.WriteRune(rune(n))
		default:
			return ""
		}
	}
	return b.String()
}
