package browser

import (
	"strings"
	"unicode/utf8"

	"github.com/adrianliechti/scout/js"
)

// The strings of the URL and URLSearchParams classes (polyfill.js):
// application/x-www-form-urlencoded parsing and serializing.

// installFormNatives adds what polyfill.js needs to n.
func (c *Context) installFormNatives(n *js.Object) {
	vm := c.realm()
	// usv(value) is WebIDL's conversion to a USVString: ToString, and U+FFFD
	// for lone surrogates.
	_ = n.Set("usv", newFn(vm, "usv", func(call *js.Call) (js.Value, error) {
		v := call.Arg(0)
		s := call.String(0)
		if v.Kind() == js.KindString && isASCII(s) {
			return v, nil
		}
		return js.Str(s), nil
	}))
	// formParse(string) -> the names and values, as an array of pairs.
	_ = n.Set("formParse", newFn(vm, "formParse", func(call *js.Call) (js.Value, error) {
		s := call.String(0)
		if s == "" {
			return vm.NewArrayOf(nil).Value(), nil
		}
		list := make([]js.Value, 0, strings.Count(s, "&")+1)
		for part := range strings.SplitSeq(s, "&") {
			if part == "" {
				continue
			}
			name, value, _ := strings.Cut(part, "=")
			list = append(list, vm.NewArray(js.Str(formDecode(name)), js.Str(formDecode(value))).Value())
		}
		return vm.NewArrayOf(list).Value(), nil
	}))
	// formSerialize(pairs) -> string.
	_ = n.Set("formSerialize", newFn(vm, "formSerialize", func(call *js.Call) (js.Value, error) {
		pairs, err := call.Arg(0).Object().Elements()
		if err != nil {
			return js.Undefined, err
		}
		var sb strings.Builder
		for i, p := range pairs {
			pair, err := p.Object().Elements()
			if err != nil {
				return js.Undefined, err
			}
			if i > 0 {
				sb.WriteByte('&')
			}
			formEncode(&sb, pair[0].String())
			sb.WriteByte('=')
			formEncode(&sb, pair[1].String())
		}
		return js.Str(sb.String()), nil
	}))
}

// formEncode is the application/x-www-form-urlencoded byte serializer.
func formEncode(sb *strings.Builder, s string) {
	const hex = "0123456789ABCDEF"
	for i := range len(s) {
		switch b := s[i]; {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9', b == '*', b == '-', b == '.', b == '_':
			sb.WriteByte(b)
		case b == ' ':
			sb.WriteByte('+')
		default:
			sb.WriteByte('%')
			sb.WriteByte(hex[b>>4])
			sb.WriteByte(hex[b&15])
		}
	}
}

// formDecode decodes a name or value of application/x-www-form-urlencoded.
func formDecode(s string) string {
	if !strings.ContainsAny(s, "+%") {
		return s
	}
	s = strings.ReplaceAll(s, "+", " ")
	if !strings.Contains(s, "%") {
		return s
	}
	return decodeUTF8(pctDecodeBytes(s))
}

// decodeUTF8 decodes b as the Encoding standard does, without a byte order
// mark: with a U+FFFD for each maximal part of a sequence that is invalid
// (Go's own conversions have one for each byte, or for a run of them).
func decodeUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	for len(b) > 0 {
		if r, n := utf8.DecodeRune(b); r != utf8.RuneError || n > 1 {
			sb.Write(b[:n])
			b = b[n:]
			continue
		}
		need, lo, hi := 0, byte(0x80), byte(0xbf)
		switch c := b[0]; {
		case c >= 0xc2 && c <= 0xdf:
			need = 1
		case c >= 0xe0 && c <= 0xef:
			need = 2
			if c == 0xe0 {
				lo = 0xa0
			} else if c == 0xed {
				hi = 0x9f
			}
		case c >= 0xf0 && c <= 0xf4:
			need = 3
			if c == 0xf0 {
				lo = 0x90
			} else if c == 0xf4 {
				hi = 0x8f
			}
		}
		n := 1
		for ; n <= need && n < len(b) && b[n] >= lo && b[n] <= hi; n++ {
			lo, hi = 0x80, 0xbf
		}
		sb.WriteString("�")
		b = b[n:]
	}
	return sb.String()
}
