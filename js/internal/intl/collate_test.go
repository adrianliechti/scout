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
						want = c.compareElements(c.elements(a, nil), c.elements(b, nil))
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

func TestCollatorEquivalentInputs(t *testing.T) {
	for _, tc := range []struct{ locale, a, b string }{
		{"en", "ô", "o\u0302"},
		{"fr", "ḋ\u0323", "d\u0323\u0307"},
		{"fr-CA", "q\u0307\u0323", "q\u0323\u0307"},
		{"sv", "Å", "A\u030a"},
		{"en", "𝅗𝅥", "\U0001d157\U0001d165"},
		{"zh", "\U0002f82b", "北"},
	} {
		if got := NewCollator(tc.locale, CollatorOptions{}).Compare(tc.a, tc.b); got != 0 {
			t.Errorf("%s: %q vs %q = %d", tc.locale, tc.a, tc.b, got)
		}
	}
	if NewCollator("de", CollatorOptions{Usage: "search"}).Compare("AE", "Ä") >= 0 ||
		NewCollator("de", CollatorOptions{Usage: "sort"}).Compare("AE", "Ä") <= 0 {
		t.Error("German search and sort must treat an umlaut differently")
	}
}

func TestSharedASCIIWeights(t *testing.T) {
	for _, tag := range []string{"en", "de", "sv", "mt", "et", "lt", "az", "tr", "cs", "hu"} {
		t.Run(tag, func(t *testing.T) {
			t.Parallel()
			for _, first := range []string{"lower", "upper"} {
				for _, sensitivity := range []string{"variant", "case"} {
					c := NewCollator(tag, CollatorOptions{CaseFirst: first, Sensitivity: sensitivity})
					for _, a := range []string{"Z", "I", "aa", "Ch", "CS", "DY", "AbCd"} {
						for _, b := range []string{"z", "i", "a", "d", "y", "dY", "abcD"} {
							want := c.compareElements(c.elements(a, nil), c.elements(b, nil))
							if got := c.Compare(a, b); got != want {
								t.Fatalf("%q %q: got %d want %d", a, b, got, want)
							}
						}
					}
				}
			}
		})
	}
}

// Compare typical product names with and without locale tailoring.
func BenchmarkCollatorCompare(b *testing.B) {
	for _, tc := range []struct {
		name, locale, a, b string
		options            CollatorOptions
	}{
		{"ascii", "en", "Browser tab", "Browser test", CollatorOptions{}},
		{"accent", "de-CH", "Günstig Zürich", "Günstig Zofingen", CollatorOptions{}},
		{"numeric", "en", "Product 200", "Product 120", CollatorOptions{Numeric: true}},
		{"phonebook", "de", "Ähre", "Aehren", CollatorOptions{Collation: "phonebk"}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			c := NewCollator(tc.locale, tc.options)
			b.ReportAllocs()
			for b.Loop() {
				c.Compare(tc.a, tc.b)
			}
		})
	}
}
