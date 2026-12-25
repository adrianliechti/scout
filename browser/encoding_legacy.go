package browser

import (
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
	"golang.org/x/text/width"
)

// Both HTML forms and URL queries use the encoding of the document.
// An unrepresentable character becomes a decimal character reference.
// URL's "percent-encode after encoding" escapes the reference regardless
// of which bytes its percent-encode set would otherwise leave alone.
type legacyOutput struct {
	strings.Builder
	set func(byte) bool // nil for a raw form field
}

func (w *legacyOutput) octet(b byte) {
	if w.set != nil && w.set(b) {
		w.WriteByte('%')
		w.WriteByte(upperHex[b>>4])
		w.WriteByte(upperHex[b&15])
	} else {
		w.WriteByte(b)
	}
}

func (w *legacyOutput) reference(r rune) {
	var digits [10]byte
	n := strconv.AppendInt(digits[:0], int64(r), 10)
	if w.set != nil {
		w.WriteString("%26%23")
		w.Write(n)
		w.WriteString("%3B")
	} else {
		w.WriteString("&#")
		w.Write(n)
		w.WriteByte(';')
	}
}

func encLegacy(s, name string, set func(byte) bool) string {
	var w legacyOutput
	w.set = set
	if encASCIICompatible(name) && encIsASCII([]byte(s)) {
		if set == nil {
			return s
		}
		for i := 0; i < len(s); i++ {
			if set(s[i]) {
				w.Grow(len(s) + 2)
				w.WriteString(s[:i])
				for ; i < len(s); i++ {
					w.octet(s[i])
				}
				return w.String()
			}
		}
		return s
	}
	w.Grow(len(s))
	switch name {
	case "EUC-JP", "Shift_JIS", "ISO-2022-JP":
		w.japanese(s, name)
	case "Big5":
		index := webBig5()
		for _, r := range s {
			if r < utf8.RuneSelf {
				w.octet(byte(r))
			} else if pair := index[r]; pair != 0 {
				w.octet(byte(pair >> 8))
				w.octet(byte(pair))
			} else {
				w.reference(r)
			}
		}
	default:
		e, err := htmlindex.Get(strings.ToLower(name))
		if err != nil {
			if set != nil {
				return pctEncodeString(s, set)
			}
			return s
		}
		// Continue from the first unsupported code point. Re-encoding
		// each rune separately makes one emoji in a large field expensive.
		enc := e.NewEncoder()
		var out [256]byte
		for src := []byte(s); len(src) != 0; {
			n, used, err := enc.Transform(out[:], src, true)
			for _, b := range out[:n] {
				w.octet(b)
			}
			src = src[used:]
			if err != nil && err != transform.ErrShortDst && len(src) > 0 {
				r, size := utf8.DecodeRune(src)
				w.reference(r)
				src = src[size:]
			}
		}
	}
	return w.String()
}

// x/text's encoders select different duplicate mappings than the web
// encoders. Invert the decoder's two-byte entries in pointer order once,
// on first use of each encoding. See https://encoding.spec.whatwg.org/#indexes.
var (
	webJIS0208  = sync.OnceValue(func() map[rune]uint16 { return webPairs(japanese.EUCJP) })
	webShiftJIS = sync.OnceValue(func() map[rune]uint16 { return webPairs(japanese.ShiftJIS) })
	webBig5     = sync.OnceValue(func() map[rune]uint16 { return webPairs(traditionalchinese.Big5) })
)

func webPairs(e encoding.Encoding) map[rune]uint16 {
	d := e.NewDecoder()
	size := 7400
	if e == traditionalchinese.Big5 {
		size = 14700
	}
	index := make(map[rune]uint16, size)
	var src [2]byte
	var dst [12]byte
	for lead := 0x81; lead <= 0xfe; lead++ {
		if e == japanese.ShiftJIS {
			// Exclude pointers 8272..8835 and the private-use area.
			if !(lead <= 0x9f || lead >= 0xe0 && lead <= 0xec || lead >= 0xfa && lead <= 0xfc) {
				continue
			}
		} else if lead < 0xa1 {
			// EUC-JP only encodes JIS X 0208. Big5 excludes lower
			// pointers, including the Hong Kong extensions.
			continue
		}
		src[0] = byte(lead)
		for trail := 0x40; trail <= 0xfe; trail++ {
			src[1] = byte(trail)
			n, _, err := d.Transform(dst[:], src[:], true)
			r, lenR := utf8.DecodeRune(dst[:n])
			if err != nil || lenR != n || r == utf8.RuneError || r < utf8.RuneSelf {
				continue
			}
			if index[r] != 0 {
				if e != traditionalchinese.Big5 {
					continue
				}
				// Only these Big5 characters use their last pointer.
				switch r {
				case '═', '╞', '╡', '╪', '十', '卅':
				default:
					continue
				}
			}
			index[r] = uint16(lead<<8 | trail)
		}
	}
	return index
}

// The three Japanese output encodings share JIS X 0208. ISO-2022-JP
// switches between ASCII, Roman and JIS lead/trail bytes via escape
// sequences. It must return to ASCII at the end of the whole string.
func (w *legacyOutput) japanese(s, name string) {
	iso, shift := name == "ISO-2022-JP", name == "Shift_JIS"
	var index map[rune]uint16
	const (
		ascii = iota
		roman
		jis
	)
	state := ascii
	switchTo := func(next int) {
		if state == next {
			return
		}
		state = next
		w.octet(0x1b)
		switch next {
		case ascii:
			w.octet('(')
			w.octet('B')
		case roman:
			w.octet('(')
			w.octet('J')
		case jis:
			w.octet('$')
			w.octet('B')
		}
	}
	for _, r := range s {
		switch {
		case r < utf8.RuneSelf || shift && r == 0x80:
			if iso {
				if state != roman || r == '\\' || r == '~' {
					switchTo(ascii)
				}
				if r == 0x0e || r == 0x0f || r == 0x1b {
					w.reference(utf8.RuneError)
					continue
				}
			}
			w.octet(byte(r))
			continue
		case r == '¥' || r == '‾':
			if iso {
				switchTo(roman)
			}
			if r == '¥' {
				w.octet('\\')
			} else {
				w.octet('~')
			}
			continue
		case r == '−':
			r = '－'
		case r >= 0xff61 && r <= 0xff9f:
			if !iso {
				if !shift {
					w.octet(0x8e)
				}
				w.octet(byte(0xa1 + r - 0xff61))
				continue
			}
			// The ISO-2022-JP katakana index uses spacing marks.
			if r >= 0xff9e {
				r = 0x309b + r - 0xff9e
			} else {
				r = width.LookupRune(r).Wide()
			}
		}
		if index == nil {
			if shift {
				index = webShiftJIS()
			} else {
				index = webJIS0208()
			}
		}
		pair := index[r]
		if pair == 0 {
			if state == jis {
				switchTo(ascii)
			}
			w.reference(r)
			continue
		}
		if iso {
			switchTo(jis)
			pair -= 0x8080
		}
		w.octet(byte(pair >> 8))
		w.octet(byte(pair))
	}
	switchTo(ascii)
}
