package js

import (
	"encoding/base64"
	"strings"
	"unicode/utf8"
)

// URI handling functions (§19.2.6), Annex B escape/unescape, the HTML
// atob/btoa helpers, DOMException and Uint8Array base64/hex methods.

const uriReserved = ";/?:@&=+$,"
const uriUnescaped = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.!~*'()"

func (r *Runtime) initURIFunctions() {
	g := r.global
	r.defineFunc(g, "encodeURI", 1, func(r *Runtime, this Value, args []Value) Value {
		return strVal(r.uriEncode(r.toString(arg(args, 0)), &uriSafe))
	})
	r.defineFunc(g, "encodeURIComponent", 1, func(r *Runtime, this Value, args []Value) Value {
		return strVal(r.uriEncode(r.toString(arg(args, 0)), &uriComponentSafe))
	})
	r.defineFunc(g, "decodeURI", 1, func(r *Runtime, this Value, args []Value) Value {
		return strVal(r.uriDecode(r.toString(arg(args, 0)), uriReserved+"#"))
	})
	r.defineFunc(g, "decodeURIComponent", 1, func(r *Runtime, this Value, args []Value) Value {
		return strVal(r.uriDecode(r.toString(arg(args, 0)), ""))
	})
	r.defineFunc(g, "escape", 1, func(r *Runtime, this Value, args []Value) Value {
		s := r.toString(arg(args, 0))
		var b stringBuilder
		const ok = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789@*_+-./"
		for i := 0; i < s.Len(); i++ {
			c := s.At(i)
			switch {
			case c < 128 && strings.IndexByte(ok, byte(c)) >= 0:
				b.writeUnit(c)
			case c < 256:
				b.writeASCII("%" + strings.ToUpper(hex2(int(c))))
			default:
				b.writeASCII("%u" + strings.ToUpper(hex4(int(c))))
			}
		}
		return strVal(b.String())
	})
	r.defineFunc(g, "unescape", 1, func(r *Runtime, this Value, args []Value) Value {
		s := r.toString(arg(args, 0))
		n := s.Len()
		var b stringBuilder
		hexAt := func(i, cnt int) (int, bool) {
			if i+cnt > n {
				return 0, false
			}
			v := 0
			for j := 0; j < cnt; j++ {
				c := s.At(i + j)
				if c >= 128 {
					return 0, false
				}
				d := digitVal(byte(c))
				if d >= 16 {
					return 0, false
				}
				v = v*16 + d
			}
			return v, true
		}
		for i := 0; i < n; i++ {
			c := s.At(i)
			if c == '%' {
				if i+1 < n && s.At(i+1) == 'u' {
					if v, ok := hexAt(i+2, 4); ok {
						b.writeUnit(uint16(v))
						i += 5
						continue
					}
				} else if v, ok := hexAt(i+1, 2); ok {
					b.writeUnit(uint16(v))
					i += 2
					continue
				}
			}
			b.writeUnit(c)
		}
		return strVal(b.String())
	})
	r.defineFunc(g, "btoa", 1, func(r *Runtime, this Value, args []Value) Value {
		if len(args) == 0 {
			panic(r.newTypeError("btoa requires 1 argument"))
		}
		s := r.toString(args[0])
		buf := make([]byte, s.Len())
		for i := range buf {
			c := s.At(i)
			if c > 255 {
				panic(r.newDOMException("Invalid character", "InvalidCharacterError"))
			}
			buf[i] = byte(c)
		}
		return StringValue(base64.StdEncoding.EncodeToString(buf))
	})
	r.defineFunc(g, "atob", 1, func(r *Runtime, this Value, args []Value) Value {
		if len(args) == 0 {
			panic(r.newTypeError("atob requires 1 argument"))
		}
		s := r.toString(args[0])
		// forgiving-base64 decode (HTML spec)
		var clean []byte
		for i := 0; i < s.Len(); i++ {
			c := s.At(i)
			switch c {
			case ' ', '\t', '\n', '\f', '\r':
				continue
			}
			if c > 127 {
				panic(r.newDOMException("Invalid character", "InvalidCharacterError"))
			}
			clean = append(clean, byte(c))
		}
		if len(clean)%4 == 0 {
			if strings.HasSuffix(string(clean), "==") {
				clean = clean[:len(clean)-2]
			} else if strings.HasSuffix(string(clean), "=") {
				clean = clean[:len(clean)-1]
			}
		}
		if len(clean)%4 == 1 {
			panic(r.newDOMException("The string to be decoded is not correctly encoded.", "InvalidCharacterError"))
		}
		for _, c := range clean {
			if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/') {
				panic(r.newDOMException("The string to be decoded is not correctly encoded.", "InvalidCharacterError"))
			}
		}
		out, err := base64.RawStdEncoding.DecodeString(string(clean))
		if err != nil {
			// non-zero trailing bits are allowed by forgiving-base64
			out, err = base64.RawStdEncoding.WithPadding(base64.NoPadding).Strict().DecodeString(string(clean))
			if err != nil {
				out = decodeBase64Lenient(clean)
			}
		}
		u := make([]uint16, len(out))
		for i, c := range out {
			u[i] = uint16(c)
		}
		return strVal(newStringU16(u))
	})
}

func decodeBase64Lenient(s []byte) []byte {
	const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var out []byte
	var acc uint32
	bits := 0
	for _, c := range s {
		v := strings.IndexByte(alpha, c)
		acc = acc<<6 | uint32(v)
		bits += 6
		if bits >= 8 {
			bits -= 8
			out = append(out, byte(acc>>bits))
		}
	}
	return out
}

// Each table contains only ASCII. A non-ASCII code point always needs escaping.
func uriSet(chars string) (set [128]bool) {
	for i := range chars {
		set[chars[i]] = true
	}
	return
}

var (
	uriSafe          = uriSet(uriReserved + uriUnescaped + "#")
	uriComponentSafe = uriSet(uriUnescaped)
)

// uriEncode implements §19.2.6.5 Encode.
func (r *Runtime) uriEncode(s *String, unescaped *[128]bool) *String {
	// Count the extra bytes up front. The result can be written directly
	// into one ASCII string, or shared if there is nothing to escape.
	n := s.Len()
	size := n
	if s.isASCII() {
		a := s.ascii()
		for i := 0; i < n; i++ {
			if !unescaped[a[i]] {
				size += 2
			}
		}
	} else {
		for i := 0; i < n; {
			cp, w := s.codePointAt(i)
			i += w
			if cp < 128 && unescaped[cp] {
				continue
			}
			length := utf8.RuneLen(cp)
			if length < 0 {
				panic(r.newErrorException(errURI, "URI malformed", nil))
			}
			size += 3*length - w
			if size > maxStringLength {
				panic(r.newRangeError("Invalid string length"))
			}
		}
	}
	if size == n {
		return s
	}
	if size > maxStringLength {
		panic(r.newRangeError("Invalid string length"))
	}
	result, dst := newASCII(size)
	const hex = "0123456789ABCDEF"
	for i := 0; i < n; {
		cp, w := s.codePointAt(i)
		i += w
		if cp < 128 && unescaped[cp] {
			dst[0] = byte(cp)
			dst = dst[1:]
			continue
		}
		var buf [utf8.UTFMax]byte
		l := utf8.EncodeRune(buf[:], cp)
		for _, x := range buf[:l] {
			dst[0], dst[1], dst[2] = '%', hex[x>>4], hex[x&15]
			dst = dst[3:]
		}
	}
	return result
}

// uriDecode implements §19.2.6.6 Decode.
func (r *Runtime) uriDecode(s *String, reserved string) *String {
	if s.isASCII() && strings.IndexByte(s.ascii(), '%') < 0 {
		return s
	}
	var b stringBuilder
	first := 0
	n := s.Len()
	fail := func() { panic(r.newErrorException(errURI, "URI malformed", nil)) }
	hexByte := func(k int) byte {
		if k+2 >= n {
			fail()
		}
		h, l := s.At(k+1), s.At(k+2)
		if h >= 128 || l >= 128 {
			fail()
		}
		hv, lv := digitVal(byte(h)), digitVal(byte(l))
		if hv >= 16 || lv >= 16 {
			fail()
		}
		return byte(hv<<4 | lv)
	}
	for k := 0; k < n; k++ {
		if s.At(k) != '%' {
			continue
		}
		start := k
		x := hexByte(k)
		k += 2
		if x < 0x80 && strings.IndexByte(reserved, x) >= 0 {
			// Preserve the original spelling, including the case of hex digits.
			continue
		}
		b.writeRange(s, first, start)
		if x < 0x80 {
			b.writeUnit(uint16(x))
			first = k + 1
			continue
		}
		var cnt int
		switch {
		case x&0xe0 == 0xc0:
			cnt = 2
		case x&0xf0 == 0xe0:
			cnt = 3
		case x&0xf8 == 0xf0:
			cnt = 4
		default:
			fail()
		}
		octets := [utf8.UTFMax]byte{x}
		for j := 1; j < cnt; j++ {
			k++
			if k+2 >= n || s.At(k) != '%' {
				fail()
			}
			y := hexByte(k)
			if y&0xc0 != 0x80 {
				fail()
			}
			k += 2
			octets[j] = y
		}
		cp, size := utf8.DecodeRune(octets[:cnt])
		// Invalid UTF-8 consumes just one byte. U+FFFD itself is valid
		// when encoded as the three-byte sequence EF BF BD.
		if size != cnt {
			fail()
		}
		b.writeRune(cp)
		first = k + 1
	}
	if first == 0 {
		return s
	}
	b.writeRange(s, first, n)
	return b.take()
}

// ---------------------------------------------------------------------------
// DOMException (WebIDL)

var domExceptionCodes = []struct {
	name, constName string
	code            int
}{
	{"IndexSizeError", "INDEX_SIZE_ERR", 1}, {"", "DOMSTRING_SIZE_ERR", 2}, {"HierarchyRequestError", "HIERARCHY_REQUEST_ERR", 3},
	{"WrongDocumentError", "WRONG_DOCUMENT_ERR", 4}, {"InvalidCharacterError", "INVALID_CHARACTER_ERR", 5},
	{"", "NO_DATA_ALLOWED_ERR", 6}, {"NoModificationAllowedError", "NO_MODIFICATION_ALLOWED_ERR", 7},
	{"NotFoundError", "NOT_FOUND_ERR", 8}, {"NotSupportedError", "NOT_SUPPORTED_ERR", 9},
	{"InUseAttributeError", "INUSE_ATTRIBUTE_ERR", 10}, {"InvalidStateError", "INVALID_STATE_ERR", 11},
	{"SyntaxError", "SYNTAX_ERR", 12}, {"InvalidModificationError", "INVALID_MODIFICATION_ERR", 13},
	{"NamespaceError", "NAMESPACE_ERR", 14}, {"InvalidAccessError", "INVALID_ACCESS_ERR", 15},
	{"", "VALIDATION_ERR", 16}, {"TypeMismatchError", "TYPE_MISMATCH_ERR", 17}, {"SecurityError", "SECURITY_ERR", 18},
	{"NetworkError", "NETWORK_ERR", 19}, {"AbortError", "ABORT_ERR", 20}, {"URLMismatchError", "URL_MISMATCH_ERR", 21},
	{"QuotaExceededError", "QUOTA_EXCEEDED_ERR", 22}, {"TimeoutError", "TIMEOUT_ERR", 23},
	{"InvalidNodeTypeError", "INVALID_NODE_TYPE_ERR", 24}, {"DataCloneError", "DATA_CLONE_ERR", 25},
}

type domExceptionData struct {
	name, message *String
}

func (r *Runtime) newDOMException(msg, name string) *Exception {
	if ctor := r.domExceptionClasses[name]; ctor != nil {
		return &Exception{r: r, val: r.construct(ctor, []Value{StringValue(msg)}, nil)}
	}
	if ctor := r.domExceptionCtor; ctor != nil {
		v := r.construct(ctor, []Value{StringValue(msg), StringValue(name)}, nil)
		return &Exception{r: r, val: v}
	}
	return r.newErrorException(errError, "%s", []any{msg})
}

func (r *Runtime) initDOMException() {
	proto := r.newObjectProto(r.errorProtos[errError], classObject)
	ctor := r.newNativeCtor("DOMException", 0, nil, func(r *Runtime, args []Value, nt *Object) Value {
		msg, name := emptyString, asciiString("Error")
		if a := arg(args, 0); !a.IsUndefined() {
			msg = r.toString(a)
		}
		if a := arg(args, 1); !a.IsUndefined() {
			name = r.toString(a)
		}
		o := r.ordinaryCreateFromConstructor(nt, proto, classError)
		o.extend().internal = &domExceptionData{name: name, message: msg}
		r.captureErrorStack(o, nt)
		return objVal(o)
	}, proto)
	r.setOwn(r.global, r.atoms.internGo("DOMException"), objVal(ctor), propHidden)
	r.domExceptionCtor, r.domExceptionProto = ctor, proto
	thisDE := func(v Value) *domExceptionData {
		if v.IsObject() {
			if d, ok := v.obj().internal().(*domExceptionData); ok {
				return d
			}
		}
		panic(r.newTypeError("not a DOMException"))
	}
	getter := func(name string, f func(d *domExceptionData) Value) {
		g := r.newNativeFunc("get "+name, 0, func(r *Runtime, this Value, args []Value) Value {
			return f(thisDE(this))
		})
		r.setOwnAccessor(proto, r.atoms.internGo(name), g, nil, propEnumerable|propConfigurable)
	}
	getter("name", func(d *domExceptionData) Value { return strVal(d.name) })
	getter("message", func(d *domExceptionData) Value { return strVal(d.message) })
	getter("code", func(d *domExceptionData) Value {
		n := d.name.String()
		for _, c := range domExceptionCodes {
			if c.name != "" && c.name == n && !strings.ContainsRune(n, 0) {
				return Int(int64(c.code))
			}
		}
		return Int(0)
	})
	for _, c := range domExceptionCodes {
		r.setOwn(ctor, r.atoms.internGo(c.constName), Int(int64(c.code)), propEnumerable)
		r.setOwn(proto, r.atoms.internGo(c.constName), Int(int64(c.code)), propEnumerable)
	}
	r.setOwn(proto, symToStringTag, StringValue("DOMException"), propConfigurable)
}

// ---------------------------------------------------------------------------
// Uint8Array base64 / hex (ES2026)

func (r *Runtime) initUint8Base64() {
	ctor := r.typedArrayCtors[taUint8]
	proto := r.typedArrayProtos[taUint8]
	getAlphabet := func(opts Value) (bool, string) {
		url := false
		last := "loose"
		if opts.IsUndefined() {
			return url, last
		}
		if !opts.IsObject() {
			panic(r.newTypeError("options must be an object"))
		}
		a := r.get(opts.obj(), r.atoms.internGo("alphabet"), opts)
		if !a.IsUndefined() {
			if !a.IsString() {
				panic(r.newTypeError("invalid alphabet"))
			}
			switch a.str().String() {
			case "base64":
			case "base64url":
				url = true
			default:
				panic(r.newTypeError("invalid alphabet"))
			}
		}
		l := r.get(opts.obj(), r.atoms.internGo("lastChunkHandling"), opts)
		if !l.IsUndefined() {
			if !l.IsString() {
				panic(r.newTypeError("invalid lastChunkHandling"))
			}
			switch l.str().String() {
			case "loose", "strict", "stop-before-partial":
				last = l.str().String()
			default:
				panic(r.newTypeError("invalid lastChunkHandling"))
			}
		}
		return url, last
	}
	thisU8 := func(v Value) *typedArray {
		if v.IsObject() {
			if ta, ok := v.obj().internal().(*typedArray); ok && ta.kind == taUint8 {
				return ta
			}
		}
		panic(r.newTypeError("not a Uint8Array"))
	}
	bytesOf := func(ta *typedArray) []byte {
		if ta.isOutOfBounds(r) {
			panic(r.newTypeError("TypedArray is detached or out of bounds"))
		}
		return ta.ab().data[ta.offset : ta.offset+ta.length(r)]
	}
	r.defineFunc(proto, "toBase64", 0, func(r *Runtime, this Value, args []Value) Value {
		ta := thisU8(this)
		opts := arg(args, 0)
		url, _ := getAlphabet(opts)
		omit := false
		if opts.IsObject() {
			omit = toBoolean(r.get(opts.obj(), r.atoms.internGo("omitPadding"), opts))
		}
		enc := base64.StdEncoding
		if url {
			enc = base64.URLEncoding
		}
		if omit {
			enc = enc.WithPadding(base64.NoPadding)
		}
		return StringValue(enc.EncodeToString(bytesOf(ta)))
	})
	r.defineFunc(proto, "toHex", 0, func(r *Runtime, this Value, args []Value) Value {
		ta := thisU8(this)
		var sb strings.Builder
		for _, c := range bytesOf(ta) {
			sb.WriteString(hex2(int(c)))
		}
		return StringValue(sb.String())
	})
	decode64 := func(s string, url bool, last string, maxLen int) ([]byte, int, error) {
		return fromBase64(s, url, last, maxLen)
	}
	r.defineFunc(ctor, "fromBase64", 1, func(r *Runtime, this Value, args []Value) Value {
		s := arg(args, 0)
		if !s.IsString() {
			panic(r.newTypeError("fromBase64 requires a string"))
		}
		url, last := getAlphabet(arg(args, 1))
		out, _, err := decode64(s.str().String(), url, last, -1)
		if err != nil {
			panic(r.newSyntaxError("%s", err.Error()))
		}
		a := r.allocateTypedArray(taUint8, r.typedArrayCtors[taUint8], int64(len(out)))
		copy(a.internal().(*typedArray).ab().data, out)
		return objVal(a)
	})
	r.defineFunc(ctor, "fromHex", 1, func(r *Runtime, this Value, args []Value) Value {
		s := arg(args, 0)
		if !s.IsString() {
			panic(r.newTypeError("fromHex requires a string"))
		}
		out, _, err := fromHex(s.str().String(), -1)
		if err != nil {
			panic(r.newSyntaxError("%s", err.Error()))
		}
		a := r.allocateTypedArray(taUint8, r.typedArrayCtors[taUint8], int64(len(out)))
		copy(a.internal().(*typedArray).ab().data, out)
		return objVal(a)
	})
	result := func(read, written int) Value {
		o := r.NewObject()
		r.createDataProperty(o, r.atoms.internGo("read"), Int(int64(read)))
		r.createDataProperty(o, r.atoms.internGo("written"), Int(int64(written)))
		return objVal(o)
	}
	r.defineFunc(proto, "setFromBase64", 1, func(r *Runtime, this Value, args []Value) Value {
		ta := thisU8(this)
		ta.store.requireWritable(r)
		s := arg(args, 0)
		if !s.IsString() {
			panic(r.newTypeError("setFromBase64 requires a string"))
		}
		url, last := getAlphabet(arg(args, 1))
		dst := bytesOf(ta)
		out, read, err := decode64(s.str().String(), url, last, len(dst))
		copy(dst, out)
		if err != nil {
			panic(r.newSyntaxError("%s", err.Error()))
		}
		return result(read, len(out))
	})
	r.defineFunc(proto, "setFromHex", 1, func(r *Runtime, this Value, args []Value) Value {
		ta := thisU8(this)
		ta.store.requireWritable(r)
		s := arg(args, 0)
		if !s.IsString() {
			panic(r.newTypeError("setFromHex requires a string"))
		}
		dst := bytesOf(ta)
		out, read, err := fromHex(s.str().String(), len(dst))
		copy(dst, out)
		if err != nil {
			panic(r.newSyntaxError("%s", err.Error()))
		}
		return result(read, len(out))
	})
}

type b64Error string

func (e b64Error) Error() string { return string(e) }

// fromBase64 implements the FromBase64 abstract operation (simplified).
func fromBase64(s string, url bool, last string, maxLen int) ([]byte, int, error) {
	alpha := "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	if url {
		alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	}
	var out []byte
	if maxLen == 0 {
		return out, 0, nil
	}
	var chunk []int
	read := 0
	i := 0
	isWS := func(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r' }
	flush := func(c []int) []byte {
		var acc uint32
		for _, v := range c {
			acc = acc<<6 | uint32(v)
		}
		switch len(c) {
		case 4:
			return []byte{byte(acc >> 16), byte(acc >> 8), byte(acc)}
		case 3:
			acc <<= 6
			return []byte{byte(acc >> 16), byte(acc >> 8)}
		case 2:
			acc <<= 12
			return []byte{byte(acc >> 16)}
		}
		return nil
	}
	for {
		for i < len(s) && isWS(s[i]) {
			i++
		}
		if i == len(s) {
			if len(chunk) > 0 {
				if last == "stop-before-partial" {
					return out, read, nil
				}
				if last == "strict" || len(chunk) == 1 {
					return out, read, b64Error("invalid base64 string")
				}
				b := flush(chunk)
				if maxLen >= 0 && len(out)+len(b) > maxLen {
					return out, read, nil
				}
				out = append(out, b...)
				read = len(s)
			}
			return out, len(s), nil
		}
		c := s[i]
		i++
		if c == '=' {
			if len(chunk) < 2 {
				return out, read, b64Error("invalid base64 string")
			}
			for i < len(s) && isWS(s[i]) {
				i++
			}
			if len(chunk) == 2 {
				if i == len(s) {
					if last == "stop-before-partial" {
						return out, read, nil
					}
					return out, read, b64Error("invalid base64 string")
				}
				if s[i] == '=' {
					i++
					for i < len(s) && isWS(s[i]) {
						i++
					}
				}
			}
			if i < len(s) {
				return out, read, b64Error("invalid base64 string")
			}
			if last == "strict" {
				// check zero padding bits
				var acc uint32
				for _, v := range chunk {
					acc = acc<<6 | uint32(v)
				}
				if len(chunk) == 2 && acc&0xf != 0 || len(chunk) == 3 && acc&0x3 != 0 {
					return out, read, b64Error("invalid base64 string")
				}
			}
			b := flush(chunk)
			if maxLen >= 0 && len(out)+len(b) > maxLen {
				return out, read, nil
			}
			out = append(out, b...)
			return out, len(s), nil
		}
		v := strings.IndexByte(alpha, c)
		if v < 0 {
			return out, read, b64Error("invalid base64 string")
		}
		remaining := maxLen - len(out)
		if maxLen >= 0 && (remaining == 1 && len(chunk) == 2 || remaining == 2 && len(chunk) == 3) {
			return out, read, nil
		}
		chunk = append(chunk, v)
		if len(chunk) == 4 {
			out = append(out, flush(chunk)...)
			chunk = chunk[:0]
			read = i
			if maxLen >= 0 && len(out) >= maxLen {
				return out, read, nil
			}
		}
	}
}

func fromHex(s string, maxLen int) ([]byte, int, error) {
	if len(s)%2 != 0 {
		return nil, 0, b64Error("invalid hex string")
	}
	var out []byte
	read := 0
	for read < len(s) && (maxLen < 0 || len(out) < maxLen) {
		h, l := s[read], s[read+1]
		hv, lv := digitVal(h), digitVal(l)
		if hv >= 16 || lv >= 16 {
			return out, read, b64Error("invalid hex string")
		}
		out = append(out, byte(hv<<4|lv))
		read += 2
	}
	return out, read, nil
}
