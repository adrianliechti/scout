package regexp

import (
	"math/rand"
	"slices"
	"testing"
	"unicode/utf16"
)

// interpreted returns re without what is known of how matches start, so that
// nothing but the program decides.
func interpreted(re *Regexp) *Regexp {
	plain := &Regexp{ngroups: re.ngroups, names: re.names, flags: re.flags, unicode: re.unicode,
		prog: re.prog, classes: re.classes, lits: re.lits, brefs: re.brefs, nregs: re.nregs}
	plain.once.Do(func() {})
	for i := range plain.code {
		plain.code[i].uses.Store(-1)
	}
	return plain
}

// generated returns a regular expression with its program.
func generated(pattern, flags string) (*Regexp, error) {
	re, err := Compile(utf16.Encode([]rune(pattern)), flags)
	if err == nil {
		re.once.Do(re.generate)
	}
	return re, err
}

func randomPattern(rnd *rand.Rand, depth int) string {
	atoms := []string{"a", "b", "c", "[ab]", "[^a]", ".", "\\w", "\\b", "^", "$", "(?=a)", "(?!b)", "(?<=a)", "é", "\\u{1f600}", "\\W", "ab", ""}
	if depth <= 0 {
		return atoms[rnd.Intn(len(atoms))]
	}
	switch rnd.Intn(6) {
	case 0, 1:
		return randomPattern(rnd, depth-1) + randomPattern(rnd, depth-1)
	case 2:
		return "(?:" + randomPattern(rnd, depth-1) + "|" + randomPattern(rnd, depth-1) + ")"
	case 3:
		return "(" + randomPattern(rnd, depth-1) + ")" + []string{"*", "+", "?", "{2}", "{1,2}", "*?"}[rnd.Intn(6)]
	case 4:
		return "(?i:" + randomPattern(rnd, depth-1) + ")"
	}
	return atoms[rnd.Intn(len(atoms))]
}

// What is known of how matches start only makes finding them faster.
func TestFilters(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	filters := 0
	for range 20000 {
		pattern := randomPattern(rnd, 4)
		flags := []string{"", "i", "u", "m", "iu", "s"}[rnd.Intn(6)]
		re, err := generated(pattern, flags)
		if err != nil {
			continue
		}
		plain := interpreted(re)
		if re.ahead != nil {
			filters++
		}
		for range 8 {
			var u []uint16
			chars := []rune("aabbcCAé😀\n _")
			wide := rnd.Intn(2) == 0
			for range rnd.Intn(12) {
				if c := chars[rnd.Intn(len(chars))]; wide || c < 128 {
					u = append(u, utf16.Encode([]rune{c})...)
				}
			}
			start, sticky := rnd.Intn(len(u)+1), rnd.Intn(4) == 0
			s := ""
			if !wide {
				s = string(utf16.Decode(u))
				u = nil
			} else if u == nil {
				u = []uint16{}
			}
			var m, p Machine
			got, want := m.Exec(re, s, u, start, sticky, nil), p.Exec(plain, s, u, start, sticky, nil)
			if !slices.Equal(got, want) {
				t.Fatalf("/%s/%s of %q %x from %d (sticky: %v): %v, want %v", pattern, flags, s, u, start, sticky, got, want)
			}
		}
	}
	if filters < 1000 {
		t.Errorf("only %d patterns had a lookahead", filters)
	}
}

func TestBufferBoundaries(t *testing.T) {
	for _, tc := range []struct {
		source, flags, input string
		want                 []int
	}{
		{`\A.\z`, "mu", "😀", []int{0, 2}},
		{`\Ax`, "mu", "\nx", nil},
		{`x\z`, "mv", "x\n", nil},
		{`\Z`, "u", "x\r\n", []int{1, 1}},
		{`\Z`, "v", "x\n\n", []int{2, 2}},
		{`\Z`, "mu", "x\ny\u2028", []int{3, 3}},
		{`\Z`, "u", "", []int{0, 0}},
		{`x\r\Z\n`, "u", "x\r\n", []int{0, 3}},
		{`(?<=x\Z).`, "sv", "x\u2029", []int{1, 2}},
		{`\A\Z\z`, "m", "AZz", []int{0, 3}},
	} {
		re, err := Compile(utf16.Encode([]rune(tc.source)), tc.flags)
		if err != nil {
			t.Fatal(err)
		}
		if got := re.Match(utf16.Encode([]rune(tc.input)), 0, false, nil); !slices.Equal(tc.want, got) {
			t.Errorf("/%s/%s on %q: %v, want %v", tc.source, tc.flags, tc.input, got, tc.want)
		}
	}
}
