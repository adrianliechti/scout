package linebreak

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Cases of the UCD's auxiliary/LineBreakTest.txt, their comments removed:
// one of nine of those of up to four characters, and all longer ones.
func TestUnicode(t *testing.T) {
	b, err := os.ReadFile("testdata/LineBreakTest.txt")
	if err != nil {
		t.Fatal(err)
	}
	bad := 0
	for i, line := range strings.Split(string(b), "\n") {
		line, _, _ = strings.Cut(line, "#")
		var s strings.Builder
		var want, got []int
		for _, v := range strings.Fields(line) {
			switch v {
			case "÷":
				want = append(want, s.Len())
			case "×":
			default:
				r, err := strconv.ParseInt(v, 16, 32)
				if err != nil {
					t.Fatal(err)
				}
				s.WriteRune(rune(r))
			}
		}
		var st State
		for n, c := range s.String() {
			if st.Next(c, s.String()[n+len(string(c)):]) {
				got = append(got, n)
			}
		}
		if s.Len() > 0 {
			got = append(got, s.Len())
		}
		if !slices.Equal(got, want) {
			if bad++; bad < 40 {
				t.Errorf("line %d: %s: got %v, want %v", i+1, line, got, want)
			}
		}
	}
	if bad > 0 {
		t.Errorf("%d failures", bad)
	}
}
