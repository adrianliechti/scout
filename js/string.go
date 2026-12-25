package js

import (
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"github.com/adrianliechti/scout/js/parser"
)

// String is an immutable JavaScript string (a sequence of UTF-16 code
// units). Strings whose code units are all ASCII have a byte for each,
// others 16 bits. Concatenations mostly produce ropes that are flattened
// lazily.
//
// Programs make many of them, so that it is small: p is what form says.
type String struct {
	p     unsafe.Pointer // *byte, *uint16 or *String (what a rope has left)
	right *String        // of a rope
	size  uint32         // length in code units
	hash  uint32         // mapHash, or 0 if that is unknown
	atom  Atom           // cached atom, 0 if unknown
	form  stringForm
	// shared strings are package-level constants used by every Runtime; they
	// never cache runtime-specific atoms.
	shared bool
	marked bool // see ropes
}

type stringForm uint8

const (
	stringASCII stringForm = iota
	stringWide             // UTF-16, with at least one unit >= 0x80
	stringRope
)

// ascii returns the content of an ASCII string.
func (s *String) ascii() string { return unsafe.String((*byte)(s.p), s.Len()) }

// units returns the content of a wide string.
func (s *String) units() []uint16 { return unsafe.Slice((*uint16)(s.p), s.Len()) }

func (s *String) isWide() bool { return s.form == stringWide }

func wideString(u []uint16) *String {
	return &String{p: unsafe.Pointer(unsafe.SliceData(u)), size: uint32(len(u)), form: stringWide}
}

// A directly written string can share an allocation with its bytes.
// Match the allocator's 16-byte steps through 128 bytes of text.
type asciiBuffer[B any] struct {
	String
	b B
}

func (s *String) initASCII(b []byte) (*String, []byte) {
	s.p, s.size = unsafe.Pointer(unsafe.SliceData(b)), uint32(len(b))
	return s, b
}

// shortASCII is for n < ropeLong. Keep this small enough to inline in
// concatStrings regardless of how many larger sizes newASCII handles.
func shortASCII(n int) (*String, []byte) {
	if n <= 16 {
		s := new(asciiBuffer[[16]byte])
		return s.initASCII(s.b[:n])
	}
	s := new(asciiBuffer[[ropeLong - 1]byte])
	return s.initASCII(s.b[:n])
}

// newASCII makes an ASCII string of n characters, for the caller to fill in.
func newASCII(n int) (*String, []byte) {
	if n < ropeLong {
		return shortASCII(n)
	}
	switch {
	case n <= 48:
		s := new(asciiBuffer[[48]byte])
		return s.initASCII(s.b[:n])
	case n <= 64:
		s := new(asciiBuffer[[64]byte])
		return s.initASCII(s.b[:n])
	case n <= 80:
		s := new(asciiBuffer[[80]byte])
		return s.initASCII(s.b[:n])
	case n <= 96:
		s := new(asciiBuffer[[96]byte])
		return s.initASCII(s.b[:n])
	case n <= 112:
		s := new(asciiBuffer[[112]byte])
		return s.initASCII(s.b[:n])
	case n <= 128:
		s := new(asciiBuffer[[128]byte])
		return s.initASCII(s.b[:n])
	}
	return new(String).initASCII(make([]byte, n))
}

// copyASCII makes a string of a copy of b.
func copyASCII(b []byte) *String {
	if len(b) == 0 {
		return emptyString
	}
	s, to := newASCII(len(b))
	copy(to, b)
	return s
}

// At ropeLong or more, joining two strings always defers copying their
// characters. Between ropeShort and ropeLong it depends on how often
// recent results were read (see ropes).
const (
	ropeLong  = 33
	ropeShort = 17
)

// ropes decides whether short strings are made as ropes.
type ropes struct {
	made int    // ropes, of which every ropeSample-th is marked
	flat int    // how many strings not to make as ropes
	read uint32 // ropesRead when the first of them was made
}

const (
	ropeSample  = 16
	ropeSamples = 64 // to decide on
	ropeFlat    = 1 << 14
)

// ropesRead counts the marked ropes that were read, those of all runtimes.
var ropesRead atomic.Uint32

// rope reports whether to make the next one, and whether to mark it.
func (p *ropes) rope() (rope, marked bool) {
	if p.flat > 0 {
		p.flat--
		return false, false
	}
	if p.made == 0 {
		p.read = ropesRead.Load()
	}
	if p.made++; p.made%ropeSample != 0 {
		return true, false
	}
	if p.made == ropeSample*ropeSamples {
		if p.made = 0; ropesRead.Load()-p.read > ropeSamples/2 {
			p.flat = ropeFlat
		}
	}
	return true, true
}

var emptyString = &String{shared: true}

// sharedString creates a package-level constant string.
func sharedString(s string) *String {
	return &String{p: unsafe.Pointer(unsafe.StringData(s)), size: uint32(len(s)), shared: true}
}

// NewString creates a string from a Go string (UTF-8 or WTF-8).
func NewString(s string) *String {
	if parser.IsASCII(s) {
		if s == "" {
			return emptyString
		}
		return asciiString(s)
	}
	return newStringU16(parser.DecodeWTF8(s))
}

func asciiString(s string) *String {
	return &String{p: unsafe.Pointer(unsafe.StringData(s)), size: uint32(len(s))}
}

// newStringU16 creates a string from UTF-16 code units (taking ownership).
func newStringU16(u []uint16) *String {
	for _, c := range u {
		if c >= 0x80 {
			return wideString(u)
		}
	}
	if len(u) == 0 {
		return emptyString
	}
	s, b := newASCII(len(u))
	for i, c := range u {
		b[i] = byte(c)
	}
	return s
}

// Len returns the length in UTF-16 code units.
func (s *String) Len() int { return int(s.size) }

func (s *String) isASCII() bool {
	s.flatten()
	return !s.isWide()
}

// flatten converts a rope into a flat string in place.
func (s *String) flatten() {
	if s.form == stringRope {
		s.join()
	}
}

// join puts the parts of a rope together, from its end. Most ropes have grown at
// that, and so there is nothing to remember: later has what is to the left of a
// right part that is a rope itself.
func (s *String) join() {
	var buf [8]*String
	if s.marked {
		s.marked = false
		ropesRead.Add(1)
	}
	later, n, end := buf[:0], s, s.Len()
	b := make([]byte, end)
	for {
		switch n.form {
		case stringRope:
			later = append(later, (*String)(n.p))
			n = n.right
			continue
		case stringWide:
			s.joinWide()
			return
		}
		end -= copy(b[end-n.Len():], n.ascii())
		if len(later) == 0 {
			break
		}
		n = later[len(later)-1]
		later = later[:len(later)-1]
	}
	s.p, s.right, s.form = unsafe.Pointer(unsafe.SliceData(b)), nil, stringASCII
}

// joinWide is join if a part is wide.
func (s *String) joinWide() {
	u := make([]uint16, 0, s.Len())
	stack := []*String{s}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n.form == stringRope {
			stack = append(stack, n.right, (*String)(n.p))
		} else {
			u = appendU16(u, n)
		}
	}
	s.p, s.right, s.form = unsafe.Pointer(unsafe.SliceData(u)), nil, stringWide
}

// At returns the code unit at index i.
func (s *String) At(i int) uint16 {
	s.flatten()
	if s.isWide() {
		return s.units()[i]
	}
	return uint16(s.ascii()[i])
}

// U16 returns the content as UTF-16 code units (may allocate).
func (s *String) U16() []uint16 {
	s.flatten()
	if s.isWide() {
		return s.units()
	}
	return appendU16(make([]uint16, 0, s.Len()), s)
}

// String converts to a Go UTF-8 string; lone surrogates become U+FFFD.
func (s *String) String() string {
	s.flatten()
	if !s.isWide() {
		return s.ascii()
	}
	return string(utf16.Decode(s.units()))
}

// WTF8 converts to a lossless WTF-8 Go string.
func (s *String) WTF8() string {
	s.flatten()
	if !s.isWide() {
		return s.ascii()
	}
	return parser.EncodeWTF8(s.units())
}

// Equals compares two strings for equality.
func (s *String) Equals(o *String) bool {
	if s == o {
		return true
	}
	if s.Len() != o.Len() {
		return false
	}
	s.flatten()
	o.flatten()
	if s.form != o.form {
		return false
	}
	if !s.isWide() {
		return s.ascii() == o.ascii()
	}
	return slices.Equal(s.units(), o.units())
}

// Compare compares by code units (-1, 0, 1).
func (s *String) Compare(o *String) int {
	s.flatten()
	o.flatten()
	if !s.isWide() && !o.isWide() {
		return strings.Compare(s.ascii(), o.ascii())
	}
	n := s.Len()
	if o.Len() < n {
		n = o.Len()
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
	case s.Len() < o.Len():
		return -1
	case s.Len() > o.Len():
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
	if a.Len()+b.Len() > maxStringLength {
		panic(r.newRangeError("Invalid string length"))
	}
	if n := a.Len() + b.Len(); n >= ropeShort && a.Len() > 0 && b.Len() > 0 {
		rope, marked := true, false
		if n < ropeLong {
			rope, marked = r.ropes.rope()
		}
		if rope {
			s := r.kinds.rope.zero(r)
			s.p, s.right, s.size, s.form, s.marked = unsafe.Pointer(a), b, uint32(n), stringRope, marked
			return s
		}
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
	if a.Len() == 0 {
		return b
	}
	if b.Len() == 0 {
		return a
	}
	n := a.Len() + b.Len()
	if n >= ropeLong {
		return &String{p: unsafe.Pointer(a), right: b, size: uint32(n), form: stringRope}
	}
	a.flatten()
	b.flatten()
	if !a.isWide() && !b.isWide() {
		s, to := shortASCII(n)
		copy(to, a.ascii())
		copy(to[a.Len():], b.ascii())
		return s
	}
	u := make([]uint16, 0, n)
	u = appendU16(u, a)
	u = appendU16(u, b)
	return wideString(u)
}

func appendU16(u []uint16, s *String) []uint16 {
	s.flatten()
	if s.isWide() {
		return append(u, s.units()...)
	}
	for _, c := range []byte(s.ascii()) {
		u = append(u, uint16(c))
	}
	return u
}

// Substring returns s[i:j].
func (s *String) Substring(i, j int) *String {
	if i == 0 && j == s.Len() {
		return s
	}
	if i >= j {
		return emptyString
	}
	s.flatten()
	if !s.isWide() {
		return asciiString(s.ascii()[i:j])
	}
	sub := s.units()[i:j]
	for _, c := range sub {
		if c >= 0x80 {
			return wideString(sub)
		}
	}
	return newStringU16(append([]uint16(nil), sub...))
}

// IndexOf finds sub starting at from; -1 if absent.
func (s *String) IndexOf(sub *String, from int) int {
	if from < 0 {
		from = 0
	}
	if sub.Len() == 0 {
		if from > s.Len() {
			return s.Len()
		}
		return from
	}
	if from+sub.Len() > s.Len() {
		return -1
	}
	s.flatten()
	sub.flatten()
	if !s.isWide() && !sub.isWide() {
		i := strings.Index(s.ascii()[from:], sub.ascii())
		if i < 0 {
			return -1
		}
		return i + from
	}
	if !s.isWide() && sub.isWide() {
		return -1
	}
	first := sub.At(0)
	for i := from; i+sub.Len() <= s.Len(); i++ {
		if s.At(i) != first {
			continue
		}
		match := true
		for j := 1; j < sub.Len(); j++ {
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
	if from > s.Len()-sub.Len() {
		from = s.Len() - sub.Len()
	}
	for i := from; i >= 0; i-- {
		match := true
		for j := 0; j < sub.Len(); j++ {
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
	if c >= 0xd800 && c <= 0xdbff && i+1 < s.Len() {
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
	if !s.isWide() {
		b.writeASCII(s.ascii())
		return
	}
	b.toWide()
	b.u = append(b.u, s.units()...)
}

// writeRange appends s[i:j] without creating a substring.
func (b *stringBuilder) writeRange(s *String, i, j int) {
	if i >= j {
		return
	}
	s.flatten()
	if !s.isWide() {
		b.writeASCII(s.ascii()[i:j])
		return
	}
	b.toWide()
	b.u = append(b.u, s.units()[i:j]...)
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
	return copyASCII(b.a)
}

// take is String for a builder that is not used again.
func (b *stringBuilder) take() *String {
	if n := len(b.a); !b.wide && n > 32 && cap(b.a)-n <= n/4 {
		return &String{p: unsafe.Pointer(&b.a[0]), size: uint32(n)}
	}
	return b.String()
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
	i, j := 0, s.Len()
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
