package font

import (
	"fmt"
	"os"
	"testing"
)

// TestShapeKhmerMyanmar shapes Khmer and Myanmar in GNU Unifont, the font
// Chrome on Linux sets them in when no other has them, when it is
// installed: COENG RO and a pre-base vowel go to the start of a Khmer
// syllable, a broken one gets a dotted circle; Unifont has no Myanmar
// features ('mym2'), so the default shaper leaves Myanmar as it is. The
// glyphs, clusters and advances are HarfBuzz's.
func TestShapeKhmerMyanmar(t *testing.T) {
	data, err := os.ReadFile("/usr/share/fonts/opentype/unifont/unifont.otf")
	if err != nil {
		t.Skip(err)
	}
	f, err := Parse(data, "")
	if err != nil {
		t.Fatal(err)
	}
	if n := f.SFNT().NumGlyphs(); n != 57088 {
		t.Skipf("Unifont has %d glyphs, not 57088: another version", n)
	}
	for _, tc := range []struct {
		sc         *otScript
		text, want string
	}{
		{scriptKhmer, "ស្រី", "6099:0:0:0:0 6043:0:64:0:0 6048:0:64:0:0 6073:0:0:0:0"},
		{scriptKhmer, "កើត", "6082:0:0:0:0 6017:0:64:0:0 6079:0:0:0:0 6032:6:64:0:0"},
		{scriptKhmer, "ព្រះ", "6099:0:0:0:0 6043:0:64:0:0 6039:0:64:0:0 6088:0:0:0:0"},
		{scriptKhmer, "ិ", "9677:0:32:0:0 6072:0:0:0:0"},
		{scriptMyanmar, "မြန်မာ", "4122:0:64:0:0 4157:0:0:0:0 4117:6:64:0:0 4155:6:0:0:0 4122:12:64:0:0 4141:12:0:0:0"},
		{scriptMyanmar, "ကြော", "4097:0:64:0:0 4157:0:0:0:0 4146:0:0:0:0 4141:0:0:0:0"},
	} {
		if got := dumpShaped(f.shape(tc.text, 0, joinCtx{}, tc.sc, otLanguage(""), 0, nil)); got != tc.want {
			t.Errorf("%s %q:\n got %s\nwant %s", tc.sc.name, tc.text, got, tc.want)
		}
	}
}

// TestMyanmarMachine checks the Myanmar grammar's syllables: a kinzi and
// medials in one syllable with their consonant.
func TestMyanmarMachine(t *testing.T) {
	var b otBuffer
	b.reset()
	for _, c := range "သင်္ချိုင်းမြန်" {
		cat, _ := indicCategories(c)
		b.info = append(b.info, otGlyph{cp: c, cat: cat})
	}
	b.findSyllables(myanmarMachine, myanmarMachineTypes, sylKMBroken)
	var lens []int
	for start := 0; start < len(b.info); {
		end := b.nextSyllable(start)
		lens = append(lens, end-start)
		start = end
	}
	// သ | င်္ချို (kinzi, medial ya, vowels) | င်း (asat, visarga) | မြ | န်
	if fmt.Sprint(lens) != "[1 7 3 2 2]" || b.hasBroken {
		t.Errorf("syllables %v, broken %v", lens, b.hasBroken)
	}
}
