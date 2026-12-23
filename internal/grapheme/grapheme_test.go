package grapheme

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestNext(t *testing.T) {
	if Next("") != 0 || Next("\xffx") != 1 {
		t.Fatal("empty or malformed UTF-8")
	}
	for _, want := range []string{"A", "\r\n", "e\u0301", "🏳️‍🌈", "🇨🇭", "👩🏽‍💻", "क्ष", "각", "界"} {
		if got := Next(want + "a"); got != len(want) {
			t.Errorf("Next(%q) = %d, want %d", want, got, len(want))
		}
	}
}

// The UCD's auxiliary/GraphemeBreakTest.txt with per-case comments removed.
func TestUnicode(t *testing.T) {
	b, err := os.ReadFile("testdata/GraphemeBreakTest.txt")
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(b), "\n") {
		line, _, _ = strings.Cut(line, "#")
		var s strings.Builder
		var want, got []int
		for _, v := range strings.Fields(line) {
			switch v {
			case "÷":
				if s.Len() > 0 {
					want = append(want, s.Len())
				}
			case "×":
			default:
				r, err := strconv.ParseInt(v, 16, 32)
				if err != nil {
					t.Fatal(err)
				}
				s.WriteRune(rune(r))
			}
		}
		for n := 0; n < s.Len(); {
			n += Next(s.String()[n:])
			got = append(got, n)
		}
		if !slices.Equal(got, want) {
			t.Errorf("line %d: %s: got %v, want %v", i+1, line, got, want)
		}
		from := 0
		for _, to := range want {
			for at := from; at < to; at++ {
				f, e := from, to
				if at == from {
					f, e = at, at
				}
				if a, b := Around(s.String(), at); a != f || b != e {
					t.Errorf("line %d: %s: around %d: got %d-%d, want %d-%d", i+1, line, at, a, b, f, e)
				}
			}
			from = to
		}
	}
}

func BenchmarkNext(b *testing.B) {
	for name, s := range map[string]string{"ASCII": "An ordinary chat message. ", "Mixed": "Hello 👩🏽‍💻, Grüezi 🇨🇭. こんにちは。"} {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(s)))
			for b.Loop() {
				for rest := s; len(rest) > 0; {
					rest = rest[Next(rest):]
				}
			}
		})
	}
}
