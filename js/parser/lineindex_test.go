package parser

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// The columns of a LineIndex are those counted from the line's start, also
// far into a long line with characters of every UTF-8 length.
func TestLineIndexPosition(t *testing.T) {
	src := "a\nb\r\nc\rd\u2028e\u2029" + strings.Repeat("xé€😀", 700) + "\n" + strings.Repeat("y", 3*unitStep)
	src += strings.Repeat("z", unitStep-len(src)%unitStep) // (ends with a step)
	var ix LineIndex
	line, col := 1, 1
	for i := 0; i <= len(src); {
		if l, c := ix.Position(src, i); l != line || c != col {
			t.Fatalf("offset %d: %d:%d, want %d:%d", i, l, c, line, col)
		}
		if i == len(src) {
			break
		}
		r, n := utf8.DecodeRuneInString(src[i:])
		switch {
		case r == '\n', r == '\r' && src[i+1] != '\n', r == '\u2028', r == '\u2029':
			line, col = line+1, 1
		case r >= 0x10000:
			col += 2
		default:
			col++
		}
		i += n
	}
	var empty LineIndex
	if l, c := empty.Position("", 5); l != 1 || c != 1 {
		t.Errorf("empty text: %d:%d", l, c)
	}
}
