package pdf

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
)

// maxOperations bounds how many instructions a single content stream may
// yield.
const maxOperations = 500_000

// errTooManyOperations is returned when a stream exceeds maxOperations.
var errTooManyOperations = fmt.Errorf("%w: PDF operation count", ErrLimit)

func isWhitespace(b byte) bool {
	switch b {
	case 0x00, 0x09, 0x0A, 0x0C, 0x0D, 0x20:
		return true
	}
	return false
}

func isDelimiter(b byte) bool {
	switch b {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func isRegular(b byte) bool { return !isWhitespace(b) && !isDelimiter(b) }

// A PDF string holds arbitrary bytes. Only the font that shows it knows
// its encoding. Names have no leading slash.
type (
	object    = any
	name      string
	pdfString []byte
	array     []object
	dict      map[name]object
	null      struct{}
	ref       struct{ id, gen int }
	stream    struct {
		dict
		raw     []byte
		section *io.SectionReader
	}
	operation struct {
		op   string
		args []object
	}
)

func numeric(o object) (float64, bool) {
	switch v := o.(type) {
	case int64:
		return float64(v), true
	case float64:
		return v, true
	}
	return 0, false
}

func integer(o object) (int64, bool) {
	if i, ok := o.(int64); ok {
		return i, true
	}
	v, ok := o.(float64)
	return int64(v), ok
}

type lexer struct {
	data           []byte
	pos            int
	depth          int
	objects        int
	file           bool
	invalidOperand bool
	err            error
}

// parseObject reads one value from a file, returning the number of bytes
// consumed. References are only legal here, never among drawing operands.
func parseObject(data []byte) (object, int, error) {
	l := lexer{data: data, file: true}
	l.skipSpace()
	o, ok := l.readObject()
	if l.err != nil {
		return nil, l.pos, l.err
	}
	if !ok || l.pos > len(data) {
		return nil, l.pos, errors.New("invalid PDF object")
	}
	return o, l.pos, nil
}

// walk reads one instruction at a time. The operand slice is reused after
// visit returns. Strings, dictionaries and nested arrays remain valid.
func walk(data []byte, visit func(operation) error) error {
	l := lexer{data: data}
	operands := make([]object, 0, 6)
	count := 0
	for {
		l.skipSpace()
		if l.pos >= len(l.data) {
			return l.err
		}
		obj, ok := l.readObject()
		if l.err != nil {
			return l.err
		}
		if ok {
			if len(operands) < 4096 {
				operands = append(operands, obj)
			}
			continue
		}
		kw := l.readKeyword()
		if kw == "" {
			// Skip a stray delimiter so a malformed stream cannot stall.
			l.pos++
			continue
		}
		op := operation{op: kw, args: operands}
		if kw == "BI" {
			op, ok = l.readInlineImage()
			if !ok {
				operands = operands[:0]
				continue
			}
		}
		count++
		if count > maxOperations {
			return errTooManyOperations
		}
		if l.invalidOperand {
			// Some Quartz streams use enormous coordinates for an empty
			// clipping path. Discard the offending drawing instruction only.
			l.invalidOperand = false
			operands = operands[:0]
			continue
		}
		if err := visit(op); err != nil {
			return err
		}
		operands = operands[:0]
	}
}

// skipSpace advances past whitespace and comments. A `%` outside a string runs
// to end-of-line; strings are consumed atomically by readObject, so a `%`
// reached here is always a real comment.
func (l *lexer) skipSpace() {
	for l.pos < len(l.data) {
		b := l.data[l.pos]
		switch {
		case isWhitespace(b):
			l.pos++
		case b == '%':
			for l.pos < len(l.data) && l.data[l.pos] != '\n' && l.data[l.pos] != '\r' {
				l.pos++
			}
		default:
			return
		}
	}
}

// readObject reads one operand. It returns false when the next token is a
// keyword (operator) rather than an operand.
func (l *lexer) readObject() (object, bool) {
	if l.pos >= len(l.data) {
		return nil, false
	}
	l.objects++
	if l.depth >= 128 || l.objects > 2*maxOperations {
		l.err = fmt.Errorf("%w: PDF object size or depth", ErrLimit)
		l.pos = len(l.data)
		return nil, false
	}
	if b := l.data[l.pos]; b == 't' || b == 'f' || b == 'n' {
		start := l.pos
		switch l.readKeyword() {
		case "true":
			return true, true
		case "false":
			return false, true
		case "null":
			return null{}, true
		}
		l.pos = start
	}

	switch b := l.data[l.pos]; {
	case b == '/':
		return l.readName(), true
	case b == '(':
		return l.readLiteralString(), true
	case b == '<':
		if l.pos+1 < len(l.data) && l.data[l.pos+1] == '<' {
			return l.readDict(), true
		}
		l.pos++ // consume '<'
		return l.readHexString(), true
	case b == '[':
		return l.readArray(), true
	case b == ']' || b == '>' || b == ')' || b == '}' || b == '{':
		return nil, false
	case b >= '0' && b <= '9', b == '+', b == '-', b == '.':
		value := l.readNumber()
		if id, ok := value.(int64); l.file && ok && id > 0 && id <= 0x7fffffff {
			if ref, ok := l.reference(int(id)); ok {
				return ref, true
			}
		}
		return value, true
	}
	return nil, false
}

// A reference is "number generation R". Leave adjacent ordinary numbers
// untouched when this lookahead does not match.
func (l *lexer) reference(id int) (ref, bool) {
	ahead := *l
	ahead.skipSpace()
	start := ahead.pos
	generation := 0
	for ahead.pos < len(ahead.data) && ahead.data[ahead.pos] >= '0' && ahead.data[ahead.pos] <= '9' {
		generation = generation*10 + int(ahead.data[ahead.pos]-'0')
		if generation > 65535 {
			return ref{}, false
		}
		ahead.pos++
	}
	if ahead.pos == start {
		return ref{}, false
	}
	ahead.skipSpace()
	if ahead.pos >= len(ahead.data) || ahead.data[ahead.pos] != 'R' ||
		ahead.pos+1 < len(ahead.data) && isRegular(ahead.data[ahead.pos+1]) {
		return ref{}, false
	}
	l.pos = ahead.pos + 1
	return ref{id, generation}, true
}

func (l *lexer) readKeyword() string {
	start := l.pos
	for l.pos < len(l.data) && isRegular(l.data[l.pos]) {
		l.pos++
	}
	return string(l.data[start:l.pos])
}

// readNumber parses integers and reals, tolerating the malformed forms real
// generators emit: leading `+`, repeated signs (`--5`), a bare `.5`, and a
// trailing `4.`.
func (l *lexer) readNumber() object {
	start := l.pos
	for l.pos < len(l.data) && (l.data[l.pos] == '+' || l.data[l.pos] == '-') {
		l.pos++
	}

	intStart := l.pos
	for l.pos < len(l.data) && l.data[l.pos] >= '0' && l.data[l.pos] <= '9' {
		l.pos++
	}
	intPart := l.data[intStart:l.pos]

	var fracPart []byte
	isReal := false
	if l.pos < len(l.data) && l.data[l.pos] == '.' {
		isReal = true
		l.pos++
		fracStart := l.pos
		for l.pos < len(l.data) && l.data[l.pos] >= '0' && l.data[l.pos] <= '9' {
			l.pos++
		}
		fracPart = l.data[fracStart:l.pos]
	}

	// Consume any trailing garbage attached to the token (e.g. "12abc") so the
	// next read starts on a clean boundary.
	for l.pos < len(l.data) && isRegular(l.data[l.pos]) {
		l.pos++
		isReal = true // token was not a clean number; treat as real
	}

	neg := bytes.Count(l.data[start:intStart], []byte{'-'})%2 == 1

	var mag float64
	for _, c := range intPart {
		mag = mag*10 + float64(c-'0')
	}
	if len(fracPart) > 0 {
		scale := 1.0
		var frac float64
		for _, c := range fracPart {
			frac = frac*10 + float64(c-'0')
			scale *= 10
		}
		mag += frac / scale
	}
	if neg {
		mag = -mag
	}

	if math.IsNaN(mag) || math.Abs(mag) > math.MaxFloat32 {
		if l.file {
			l.err = errors.New("pdf: numeric operand out of range")
		} else {
			l.invalidOperand = true
		}
		return int64(0)
	}
	if isReal || mag >= 1<<63 || mag < -(1<<63) {
		return mag
	}
	return int64(mag)
}

// readName reads a `/name`, resolving `#XX` hex escapes (PDF 32000-1 7.3.5).
func (l *lexer) readName() name {
	l.pos++ // consume '/'
	start := l.pos
	for l.pos < len(l.data) && isRegular(l.data[l.pos]) && l.data[l.pos] != '#' {
		l.pos++
	}
	if l.pos == len(l.data) || l.data[l.pos] != '#' {
		return name(l.data[start:l.pos])
	}
	out := append([]byte(nil), l.data[start:l.pos]...)
	for l.pos < len(l.data) && isRegular(l.data[l.pos]) {
		b := l.data[l.pos]
		if b == '#' && l.pos+2 < len(l.data) {
			hi, ok1 := hexVal(l.data[l.pos+1])
			lo, ok2 := hexVal(l.data[l.pos+2])
			if ok1 && ok2 {
				out = append(out, hi<<4|lo)
				l.pos += 3
				continue
			}
		}
		out = append(out, b)
		l.pos++
	}
	return name(out)
}

// readLiteralString reads `( ... )`, honouring balanced nesting, the standard
// escape set, octal escapes, and backslash line continuations.
func (l *lexer) readLiteralString() pdfString {
	l.pos++ // consume '('
	var out []byte
	depth := 1

	for l.pos < len(l.data) {
		b := l.data[l.pos]

		if b == '\\' {
			l.pos++
			if l.pos >= len(l.data) {
				break
			}
			e := l.data[l.pos]
			switch e {
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case '(', ')', '\\':
				out = append(out, e)
			case '\r':
				// Line continuation: swallow the newline (and a following \n).
				if l.pos+1 < len(l.data) && l.data[l.pos+1] == '\n' {
					l.pos++
				}
			case '\n':
				// Line continuation: emit nothing.
			default:
				if e >= '0' && e <= '7' {
					v := int(e - '0')
					for k := 0; k < 2 && l.pos+1 < len(l.data); k++ {
						n := l.data[l.pos+1]
						if n < '0' || n > '7' {
							break
						}
						v = v*8 + int(n-'0')
						l.pos++
					}
					out = append(out, byte(v))
				} else {
					// Unknown escape: the backslash is dropped, char kept.
					out = append(out, e)
				}
			}
			l.pos++
			continue
		}

		if b == '(' {
			depth++
		} else if b == ')' {
			depth--
			if depth == 0 {
				l.pos++
				return out
			}
		}
		out = append(out, b)
		l.pos++
	}
	return out
}

// decodeASCIIHex decodes a stream with the ASCIIHexDecode filter. It uses
// the same syntax as a PDF hex string without the initial '<'.
func decodeASCIIHex(data []byte) []byte {
	l := lexer{data: data}
	return l.readHexString()
}

// readHexString reads through '>', ignoring interior whitespace. An odd number of
// digits is padded with a trailing zero per PDF 32000-1 7.3.4.3.
func (l *lexer) readHexString() pdfString {
	var out []byte
	var cur byte
	half := false

	for l.pos < len(l.data) {
		b := l.data[l.pos]
		if b == '>' {
			l.pos++
			break
		}
		if v, ok := hexVal(b); ok {
			if half {
				out = append(out, cur<<4|v)
				half = false
			} else {
				cur = v
				half = true
			}
		}
		l.pos++
	}
	if half {
		out = append(out, cur<<4)
	}
	return out
}

func (l *lexer) readArray() array {
	l.depth++
	defer func() { l.depth-- }()
	l.pos++ // consume '['
	arr := array{}
	for l.pos < len(l.data) {
		l.skipSpace()
		if l.pos >= len(l.data) {
			break
		}
		if l.data[l.pos] == ']' {
			l.pos++
			break
		}
		obj, ok := l.readObject()
		if !ok {
			// Keywords are not legal inside an array; consume and ignore so a
			// malformed array cannot stall the lexer.
			if kw := l.readKeyword(); kw == "" {
				l.pos++
			}
			continue
		}
		arr = append(arr, obj)
	}
	return arr
}

func (l *lexer) readDict() dict {
	l.depth++
	defer func() { l.depth-- }()
	l.pos += 2 // consume '<<'
	d := dict{}
	for l.pos < len(l.data) {
		l.skipSpace()
		if l.pos >= len(l.data) {
			break
		}
		if l.data[l.pos] == '>' {
			l.pos++
			if l.pos < len(l.data) && l.data[l.pos] == '>' {
				l.pos++
			}
			break
		}
		if l.data[l.pos] != '/' {
			// Key must be a name; resync by dropping a token.
			if kw := l.readKeyword(); kw == "" {
				l.pos++
			}
			continue
		}
		key := l.readName()
		l.skipSpace()
		val, ok := l.readObject()
		if !ok {
			if kw := l.readKeyword(); kw == "" {
				l.pos++
				continue
			}
			val = null{}
		}
		d[key] = val
	}
	return d
}

// readInlineImage consumes `<dict pairs> ID <binary> EI` following a BI token
// and keeps the image data in a stream like an image XObject.
func (l *lexer) readInlineImage() (operation, bool) {
	d := dict{}
	for l.pos < len(l.data) {
		l.skipSpace()
		if l.pos >= len(l.data) {
			return operation{}, false
		}
		if l.data[l.pos] == '/' {
			key := l.readName()
			l.skipSpace()
			if val, ok := l.readObject(); ok {
				d[key] = val
			} else if kw := l.readKeyword(); kw != "" {
				d[key] = name(kw)
			}
			continue
		}
		kw := l.readKeyword()
		if kw == "ID" {
			break
		}
		if kw == "EI" {
			return operation{}, false
		}
		if kw == "" {
			l.pos++
		}
	}

	if l.pos >= len(l.data) {
		return operation{}, false
	}
	// A CR/LF pair counts as one separator.
	if bytes.HasPrefix(l.data[l.pos:], []byte("\r\n")) {
		l.pos++
	}
	if l.pos < len(l.data) && isWhitespace(l.data[l.pos]) {
		l.pos++
	}

	start := l.pos
	// In an unfiltered image even a space-delimited EI can be pixel
	// data. Prefer the known raster length when the samples are direct.
	if size := inlineSize(d); size > 0 && size < len(l.data)-start {
		end := start + size
		l.pos = end
		l.skipSpace()
		if l.pos > end && l.readKeyword() == "EI" {
			return operation{op: "BI", args: []object{&stream{dict: d, raw: l.data[start:end]}}}, true
		}
		l.pos = start
	}
	// Scan for an `EI` that is delimited on both sides — the payload is raw
	// binary and may contain the bytes "EI" incidentally.
	for l.pos < len(l.data)-1 {
		if l.data[l.pos] == 'E' && l.data[l.pos+1] == 'I' {
			beforeOK := l.pos == 0 || isWhitespace(l.data[l.pos-1])
			after := l.pos + 2
			afterOK := after >= len(l.data) || isWhitespace(l.data[after]) || isDelimiter(l.data[after])
			if beforeOK && afterOK {
				data := l.data[start:max(start, l.pos-1)]
				l.pos += 2
				return operation{op: "BI", args: []object{&stream{dict: d, raw: data}}}, true
			}
		}
		l.pos++
	}
	l.pos = len(l.data)
	return operation{}, false
}

func hexVal(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	}
	return 0, false
}
