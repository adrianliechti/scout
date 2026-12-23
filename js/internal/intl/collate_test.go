package intl

import (
	"math/rand/v2"
	"testing"
)

// TestASCIICollation compares the weights for ASCII strings with the
// general way.
func TestASCIICollation(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	letters := "aAbBcChHlLjJzZyYsS09 _-.$\x01"
	word := func() string {
		b := make([]byte, rnd.IntN(6))
		for i := range b {
			if rnd.IntN(8) == 0 {
				b[i] = byte(rnd.IntN(128))
			} else {
				b[i] = letters[rnd.IntN(len(letters))]
			}
		}
		return string(b)
	}
	fast := 0
	for _, tag := range []string{"en-US", "de", "fr-CA", "da", "cs", "lt", "et", "tr", "zh", "mt"} {
		for _, sens := range []string{"base", "accent", "case", "variant", ""} {
			for _, first := range []string{"", "upper", "lower"} {
				c := NewCollator(tag, CollatorOptions{Usage: "sort", Sensitivity: sens, CaseFirst: first, Collation: "default"})
				if c.ascii != nil {
					fast++
				}
				for range 300 {
					a, b := word(), word()
					if rnd.IntN(3) == 0 { // (often equal but for case)
						b = ""
						for _, r := range a {
							if r >= 'a' && r <= 'z' && rnd.IntN(2) == 0 {
								r -= 32
							}
							b += string(r)
						}
					}
					want := 0
					if a != b {
						want = c.compareElements(c.elements(a), c.elements(b))
					}
					if got := c.Compare(a, b); got != want {
						t.Fatalf("%s %+v: Compare(%q, %q) = %d, want %d", tag, c.O, a, b, got, want)
					}
				}
			}
		}
	}
	if fast == 0 {
		t.Error("no collator has weights for ASCII")
	}
}
