package font

import "testing"

// TestShapeSinhala shapes Sinhala with the Universal Shaping Engine in
// FreeSerif, which Chrome on Linux sets Sinhala in, when it is
// installed: the ZWJ forms of yansaya, rakaransaya and repaya, a split
// vowel's left part before its consonant, a broken cluster's dotted
// circle; the glyphs, clusters, advances and offsets are HarfBuzz's.
func TestShapeSinhala(t *testing.T) {
	f := freefont(t, "FreeSerif", 13477)
	for _, tc := range []struct{ text, want string }{
		{"ශ්\u200dරී", "2667:0:715:0:0 10810:0:0:0:-100 11447:0:0:-1:0"},
		{"ක්\u200dරමය", "2632:0:812:0:0 10810:0:0:15:-122 2661:12:719:0:0 2663:15:719:0:0"},
		{"කෝ", "2682:0:681:0:0 2632:0:812:0:0 2674:0:329:0:0 2673:0:0:0:0"},
		{"සිංහල", "2669:0:719:0:0 10766:0:0:0:0 2612:0:254:0:0 2670:9:787:0:0 2665:12:763:0:0"},
		{"ෙක", "2682:0:681:0:0 5567:0:791:0:0 2632:3:812:0:0"},
		{"ර්\u200dය", "2663:0:719:0:0 11496:0:0:-3:-2"},
		{"ක්\u200dෂ", "11452:0:1149:0:0"},
	} {
		if got := dumpShaped(f.shape(tc.text, 0, joinCtx{}, scriptSinhala, otLanguage(""), 0, nil)); got != tc.want {
			t.Errorf("%q:\n got %s\nwant %s", tc.text, got, tc.want)
		}
	}
	// the USE categories: a consonant, a pre-base vowel, the virama, a
	// space, ZWJ (which the grammar skips like CGJ), a Latin letter
	for _, tc := range []struct {
		c   rune
		cat uint8
	}{{0x0d9a, ucB}, {0x0dd9, ucVPre}, {0x0dca, ucHVM}, {0x0020, ucSP}, {0x200d, ucCGJ}, {0x0041, ucO}} {
		if got := useCategory(tc.c); got != tc.cat {
			t.Errorf("%U: %d, want %d", tc.c, got, tc.cat)
		}
	}
}
