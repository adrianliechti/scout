package js

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/adrianliechti/scout/js/parser"
)

// String is an immutable JavaScript string (a sequence of UTF-16 code
// units). Strings whose code units are all ASCII are stored as Go strings;
// others as []uint16. Long concatenations produce ropes that are flattened
// lazily.
type String struct {
	a     string   // ASCII content (valid when u == nil and !isRope)
	u     []uint16 // UTF-16 content (contains at least one unit >= 0x80)
	left  *String  // rope children
	right *String
	n     int  // length in code units
	rope  bool // left/right valid
	// shared strings are package-level constants used by every Runtime; they
	// never cache runtime-specific atoms.
	shared bool
	// sliced marks long substrings sharing their parent's storage
	sliced bool
	atom   Atom // cached atom, 0 if unknown
}

const ropeThreshold = 256

var emptyString = &String{shared: true}

// sharedString creates a package-level constant string.
func sharedString(s string) *String { return &String{a: s, n: len(s), shared: true} }

// NewString creates a string from a Go string (UTF-8 or WTF-8).
func NewString(s string) *String {
	if parser.IsASCII(s) {
		if s == "" {
			return emptyString
		}
		return &String{a: s, n: len(s)}
	}
	return newStringU16(parser.DecodeWTF8(s))
}

func asciiString(s string) *String { return &String{a: s, n: len(s)} }

// newStringU16 creates a string from UTF-16 code units (taking ownership).
func newStringU16(u []uint16) *String {
	for _, c := range u {
		if c >= 0x80 {
			return &String{u: u, n: len(u)}
		}
	}
	b := make([]byte, len(u))
	for i, c := range u {
		b[i] = byte(c)
	}
	if len(b) == 0 {
		return emptyString
	}
	return &String{a: string(b), n: len(b)}
}

// Len returns the length in UTF-16 code units.
func (s *String) Len() int { return s.n }

func (s *String) isASCII() bool {
	s.flatten()
	return s.u == nil
}

// flatten converts a rope into a flat string in place.
func (s *String) flatten() {
	if !s.rope {
		return
	}
	// determine if all leaves are ASCII
	ascii := true
	stack := []*String{s}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n.rope {
			stack = append(stack, n.right, n.left)
		} else if n.u != nil {
			ascii = false
			break
		}
	}
	if ascii {
		var b strings.Builder
		b.Grow(s.n)
		stack = append(stack[:0], s)
		for len(stack) > 0 {
			n := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if n.rope {
				stack = append(stack, n.right, n.left)
			} else {
				b.WriteString(n.a)
			}
		}
		s.a = b.String()
	} else {
		u := make([]uint16, 0, s.n)
		stack = append(stack[:0], s)
		for len(stack) > 0 {
			n := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if n.rope {
				stack = append(stack, n.right, n.left)
			} else if n.u != nil {
				u = append(u, n.u...)
			} else {
				for i := 0; i < len(n.a); i++ {
					u = append(u, uint16(n.a[i]))
				}
			}
		}
		s.u = u
	}
	s.rope = false
	s.left, s.right = nil, nil
}

// At returns the code unit at index i.
func (s *String) At(i int) uint16 {
	s.flatten()
	if s.u != nil {
		return s.u[i]
	}
	return uint16(s.a[i])
}

// U16 returns the content as UTF-16 code units (may allocate).
func (s *String) U16() []uint16 {
	s.flatten()
	if s.u != nil {
		return s.u
	}
	u := make([]uint16, len(s.a))
	for i := 0; i < len(s.a); i++ {
		u[i] = uint16(s.a[i])
	}
	return u
}

// String converts to a Go UTF-8 string; lone surrogates become U+FFFD.
func (s *String) String() string {
	s.flatten()
	if s.u == nil {
		return s.a
	}
	return string(utf16.Decode(s.u))
}

// WTF8 converts to a lossless WTF-8 Go string.
func (s *String) WTF8() string {
	s.flatten()
	if s.u == nil {
		return s.a
	}
	return parser.EncodeWTF8(s.u)
}

// Equals compares two strings for equality.
func (s *String) Equals(o *String) bool {
	if s == o {
		return true
	}
	if s.n != o.n {
		return false
	}
	s.flatten()
	o.flatten()
	if s.u == nil {
		if o.u != nil {
			return false
		}
		return s.a == o.a
	}
	if o.u == nil {
		return false
	}
	for i, c := range s.u {
		if o.u[i] != c {
			return false
		}
	}
	return true
}

// Compare compares by code units (-1, 0, 1).
func (s *String) Compare(o *String) int {
	s.flatten()
	o.flatten()
	if s.u == nil && o.u == nil {
		return strings.Compare(s.a, o.a)
	}
	n := s.n
	if o.n < n {
		n = o.n
	}
	for i := 0; i < n; i++ {
		a, b := s.At(i), o.At(i)
		if a != b {
			if a < b {
				return -1
			}
			return 1
		}
	}
	switch {
	case s.n < o.n:
		return -1
	case s.n > o.n:
		return 1
	}
	return 0
}

// maxStringLength is the longest string V8 makes (String::kMaxLength on
// 64-bit): longer ones throw a RangeError, where holding them could run
// the process out of memory. (Only tests change it.)
var maxStringLength = 1<<29 - 24

// concat is concatStrings for script: a result longer than maxStringLength
// throws RangeError.
func (r *Runtime) concat(a, b *String) *String {
	if a.n+b.n > maxStringLength {
		panic(r.newRangeError("Invalid string length"))
	}
	return concatStrings(a, b)
}

// room throws RangeError if b is to be longer than a string can be with n
// more code units.
func (r *Runtime) room(b *stringBuilder, n int) {
	if b.len()+n > maxStringLength {
		panic(r.newRangeError("Invalid string length"))
	}
}

// concatStrings concatenates two strings.
func concatStrings(a, b *String) *String {
	if a.n == 0 {
		return b
	}
	if b.n == 0 {
		return a
	}
	n := a.n + b.n
	if n >= ropeThreshold {
		return &String{left: a, right: b, n: n, rope: true}
	}
	a.flatten()
	b.flatten()
	if a.u == nil && b.u == nil {
		return &String{a: a.a + b.a, n: n}
	}
	u := make([]uint16, 0, n)
	u = appendU16(u, a)
	u = appendU16(u, b)
	return &String{u: u, n: n}
}

func appendU16(u []uint16, s *String) []uint16 {
	s.flatten()
	if s.u != nil {
		return append(u, s.u...)
	}
	for i := 0; i < len(s.a); i++ {
		u = append(u, uint16(s.a[i]))
	}
	return u
}

// Substring returns s[i:j].
func (s *String) Substring(i, j int) *String {
	if i == 0 && j == s.n {
		return s
	}
	if i >= j {
		return emptyString
	}
	s.flatten()
	if s.u == nil {
		return &String{a: s.a[i:j], n: j - i, sliced: j-i > ropeThreshold}
	}
	sub := s.u[i:j]
	for _, c := range sub {
		if c >= 0x80 {
			return &String{u: sub, n: j - i, sliced: j-i > ropeThreshold}
		}
	}
	return newStringU16(append([]uint16(nil), sub...))
}

// IndexOf finds sub starting at from; -1 if absent.
func (s *String) IndexOf(sub *String, from int) int {
	if from < 0 {
		from = 0
	}
	if sub.n == 0 {
		if from > s.n {
			return s.n
		}
		return from
	}
	if from+sub.n > s.n {
		return -1
	}
	s.flatten()
	sub.flatten()
	if s.u == nil && sub.u == nil {
		i := strings.Index(s.a[from:], sub.a)
		if i < 0 {
			return -1
		}
		return i + from
	}
	if s.u == nil && sub.u != nil {
		return -1
	}
	first := sub.At(0)
	for i := from; i+sub.n <= s.n; i++ {
		if s.At(i) != first {
			continue
		}
		match := true
		for j := 1; j < sub.n; j++ {
			if s.At(i+j) != sub.At(j) {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

// LastIndexOf finds the last occurrence of sub at or before from.
func (s *String) LastIndexOf(sub *String, from int) int {
	if from > s.n-sub.n {
		from = s.n - sub.n
	}
	for i := from; i >= 0; i-- {
		match := true
		for j := 0; j < sub.n; j++ {
			if s.At(i+j) != sub.At(j) {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

// codePointAt returns the code point at i and its length in code units.
func (s *String) codePointAt(i int) (rune, int) {
	c := s.At(i)
	if c >= 0xd800 && c <= 0xdbff && i+1 < s.n {
		d := s.At(i + 1)
		if d >= 0xdc00 && d <= 0xdfff {
			return 0x10000 + (rune(c)-0xd800)<<10 + rune(d-0xdc00), 2
		}
	}
	return rune(c), 1
}

// stringBuilder builds JS strings efficiently.
type stringBuilder struct {
	a    []byte
	u    []uint16
	wide bool
}

func (b *stringBuilder) writeASCII(s string) {
	if b.wide {
		for i := 0; i < len(s); i++ {
			b.u = append(b.u, uint16(s[i]))
		}
	} else {
		b.a = append(b.a, s...)
	}
}

func (b *stringBuilder) toWide() {
	if b.wide {
		return
	}
	b.wide = true
	u := make([]uint16, len(b.a), len(b.a)*2+8)
	for i, c := range b.a {
		u[i] = uint16(c)
	}
	b.u = u
	b.a = nil
}

func (b *stringBuilder) writeUnit(c uint16) {
	if c >= 0x80 {
		b.toWide()
	}
	if b.wide {
		b.u = append(b.u, c)
	} else {
		b.a = append(b.a, byte(c))
	}
}

func (b *stringBuilder) writeRune(r rune) {
	if r < 0x80 {
		b.writeUnit(uint16(r))
		return
	}
	b.toWide()
	if r >= 0x10000 {
		r -= 0x10000
		b.u = append(b.u, uint16(0xd800+(r>>10)), uint16(0xdc00+(r&0x3ff)))
		return
	}
	b.u = append(b.u, uint16(r))
}

func (b *stringBuilder) writeGo(s string) {
	if parser.IsASCII(s) {
		b.writeASCII(s)
		return
	}
	for _, c := range parser.DecodeWTF8(s) {
		b.writeUnit(c)
	}
}

func (b *stringBuilder) writeString(s *String) {
	s.flatten()
	if s.u == nil {
		b.writeASCII(s.a)
		return
	}
	b.toWide()
	b.u = append(b.u, s.u...)
}

// writeRange appends s[i:j] without creating a substring.
func (b *stringBuilder) writeRange(s *String, i, j int) {
	if i >= j {
		return
	}
	s.flatten()
	if s.u == nil {
		b.writeASCII(s.a[i:j])
		return
	}
	b.toWide()
	b.u = append(b.u, s.u[i:j]...)
}

// grow reserves room for n more code units (assuming ASCII).
func (b *stringBuilder) grow(n int) {
	if !b.wide && cap(b.a)-len(b.a) < n {
		a := make([]byte, len(b.a), len(b.a)+n)
		copy(a, b.a)
		b.a = a
	}
}

func (b *stringBuilder) len() int {
	if b.wide {
		return len(b.u)
	}
	return len(b.a)
}

func (b *stringBuilder) String() *String {
	if b.wide {
		return newStringU16(b.u)
	}
	if len(b.a) == 0 {
		return emptyString
	}
	return &String{a: string(b.a), n: len(b.a)}
}

// goStringToJS is a helper converting a Go UTF-8 string; invalid bytes are
// replaced.
func goStringToJS(s string) *String {
	if parser.IsASCII(s) {
		return NewString(s)
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	return NewString(s)
}

// isWhiteSpaceOrLT reports StrWhiteSpaceChar membership (used by trim and
// string-to-number conversion).
func isWhiteSpaceOrLT(c uint16) bool {
	switch c {
	case 9, 10, 11, 12, 13, 32, 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return c >= 0x2000 && c <= 0x200a
}

// trimString trims whitespace; mode 1 = start, 2 = end, 3 = both.
func trimString(s *String, mode int) *String {
	i, j := 0, s.n
	if mode&1 != 0 {
		for i < j && isWhiteSpaceOrLT(s.At(i)) {
			i++
		}
	}
	if mode&2 != 0 {
		for j > i && isWhiteSpaceOrLT(s.At(j-1)) {
			j--
		}
	}
	return s.Substring(i, j)
}

// truncate shortens the builder to n code units.
func (b *stringBuilder) truncate(n int) {
	if b.wide {
		b.u = b.u[:n]
	} else {
		b.a = b.a[:n]
	}
}
