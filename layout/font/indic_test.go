package font

import (
	"os"
	"strings"
	"testing"
)

// freefont returns an installed GNU FreeFont face (Chrome on Linux sets
// Indic text in them when no font-family has it), skipping the test
// when it is absent or another version than the one the expectations
// are of.
func freefont(t *testing.T, name string, numGlyphs int) *Font {
	t.Helper()
	data, err := os.ReadFile("/usr/share/fonts/truetype/freefont/" + name + ".ttf")
	if err != nil {
		t.Skip(err)
	}
	f, err := Parse(data, "")
	if err != nil {
		t.Fatal(err)
	}
	if n := f.SFNT().NumGlyphs(); n != numGlyphs {
		t.Skipf("%s has %d glyphs, not %d: another version", name, n, numGlyphs)
	}
	return f
}

// TestShapeIndic shapes Indic syllables (conjuncts, reph, pre-base
// matras, nukta, ZWJ and ZWNJ, a broken cluster's dotted circle, two-
// and three-part matras) in FreeSans and FreeSerif; the glyphs, clusters
// (bytes), advances and offsets are HarfBuzz's.
func TestShapeIndic(t *testing.T) {
	for _, set := range []struct {
		font  string
		n     int
		cases []struct {
			sc         *otScript
			text, want string
		}
	}{
		{"FreeSans", 8536, []struct {
			sc         *otScript
			text, want string
		}{
			{scriptDevanagari, "क्षि", "1484:0:226:0:0 6976:0:609:0:0"},
			{scriptDevanagari, "हिन्दी", "1484:0:226:0:0 1478:0:486:0:0 7008:6:318:0:0 1459:12:500:0:0 1485:12:226:0:0"},
			{scriptDevanagari, "कार्य", "1442:0:749:0:0 1483:0:226:0:0 1468:6:556:0:0 7076:6:0:-10:1"},
			{scriptDevanagari, "स्त्री", "7024:0:484:0:0 6979:6:600:0:0 1485:6:226:0:0"},
			{scriptDevanagari, "क्\u200cष", "1442:0:749:0:0 1498:0:0:-216:23 3:6:0:0:0 1476:9:479:0:0"},
			{scriptDevanagari, "क्\u200dष", "6991:0:483:0:0 3:0:0:0:0 1476:9:479:0:0"},
			{scriptDevanagari, "क़ि", "1484:0:226:0:0 1442:0:749:0:0 1481:0:0:-319:29"},
			{scriptDevanagari, "र्कि", "1484:0:226:0:0 1442:0:749:0:0 7076:0:0:-265:1"},
			{scriptDevanagari, "ि", "1484:0:226:0:0 4573:0:800:0:0"},
			{scriptBengali, "রবীন্দ্রনাথ", "1591:0:398:0:0 1587:3:398:0:0 1601:3:180:0:0 8159:9:194:0:0 1582:15:418:0:0 7791:15:0:-6:18 1584:24:443:0:0 1599:24:193:0:0 1581:30:477:0:0"},
			{scriptBengali, "ক্ষে", "6920:0:288:0:0 6928:0:664:0:0"},
			{scriptTamil, "தமிழ்", "1744:0:649:0:0 1748:3:721:0:0 8084:3:140:0:0 1754:9:733:0:0 1771:9:0:-99:0"},
			{scriptTamil, "கொ", "1765:0:681:0:0 1737:0:635:0:0 1760:0:507:0:0"},
			{scriptMalayalam, "ബന്ധപ്പെട്ട", "1836:0:1203:0:0 7375:3:1652:0:0 1861:12:714:0:0 1834:12:855:0:0 7468:12:0:0:-326 7327:24:586:0:0"},
			{scriptGurmukhi, "ਪੰਜਾਬੀ", "1677:0:645:0:0 1717:0:0:-183:0 1664:6:653:0:0 1691:6:286:0:0 1679:12:624:0:0 1693:12:301:0:0"},
		}},
		{"FreeSerif", 13477, []struct {
			sc         *otScript
			text, want string
		}{
			{scriptDevanagari, "क्षि", "1915:0:341:0:0 11130:0:773:0:0"},
			{scriptDevanagari, "कार्य", "1873:0:710:0:0 1914:0:300:0:0 1899:6:694:0:0 10936:6:0:-7:-3"},
			{scriptDevanagari, "क़ि", "1915:0:284:0:0 1873:0:743:0:0 1912:0:0:-513:173"},
			{scriptDevanagari, "ि", "1915:0:341:0:0 5567:0:791:0:0"},
			{scriptBengali, "রবীন্দ্রনাথ", "2022:0:442:0:0 2018:3:443:0:0 2032:3:202:0:0 10521:9:706:0:0 12886:9:0:-39:100 2015:24:448:0:0 2030:24:202:0:0 2012:30:477:0:0"},
			{scriptTamil, "கொ", "2377:0:690:0:0 2349:0:686:0:0 2372:0:452:0:0"},
			{scriptMalayalam, "ബന്ധപ്പെട്ട", "2536:0:1023:0:0 11385:3:1264:0:0 2561:12:538:0:0 2534:12:780:0:0 11641:12:0:0:-308 10323:24:477:0:0"},
			{scriptGujarati, "ગુજરાતી", "2173:0:730:0:0 2210:0:0:58:-14 2178:6:946:0:0 2197:9:517:0:0 2207:9:245:0:0 2186:15:663:0:0 2209:15:286:0:0"},
			{scriptOriya, "ଓଡ଼ିଆ", "2258:0:689:0:0 2272:3:741:0:0 2294:3:0:-172:-1 2297:3:0:-28:-20 2249:12:968:0:0"},
			{scriptKannada, "ಕನ್ನಡ", "2425:0:450:0:0 2444:3:556:0:0 11862:3:135:8:0 2437:12:637:0:0"},
		}},
	} {
		t.Run(set.font, func(t *testing.T) {
			f := freefont(t, set.font, set.n)
			for _, tc := range set.cases {
				if got := dumpShaped(f.shape(tc.text, 0, joinCtx{}, tc.sc, otLanguage(""), 0, nil)); got != tc.want {
					t.Errorf("%s %q:\n got %s\nwant %s", tc.sc.name, tc.text, got, tc.want)
				}
			}
		})
	}
}

// TestRunComplex measures and sets Devanagari through a run: a syllable
// whose matra is drawn before its conjunct is one cluster, its glyphs in
// visual order; the run keeps the span it shaped across clusters and
// copies.
func TestRunComplex(t *testing.T) {
	f := freefont(t, "FreeSans", 8536)
	c := NewComposite([]Part{{Font: f}}, faces[Serif][0], false)
	r := c.NewRun(20)
	s := "क्षि हिन्दी"
	var clusters []string
	var glyphs [][]uint16
	w := 0.0
	for i := 0; i < len(s); {
		gs, n, kern, adv := r.Glyphs(s[i:], nil)
		clusters = append(clusters, s[i:i+n])
		var ids []uint16
		for _, g := range gs {
			ids = append(ids, g.ID)
		}
		glyphs = append(glyphs, ids)
		w += kern + adv
		i += n
	}
	if got := strings.Join(clusters, "|"); got != "क्षि| |हि|न्|दी" {
		t.Errorf("clusters %s", got)
	}
	// ि before क्ष; ि before ह
	if len(glyphs[0]) != 2 || glyphs[0][0] != 1484 || glyphs[0][1] != 6976 || glyphs[2][0] != 1484 {
		t.Errorf("glyphs %v", glyphs)
	}
	// (226+609 + 226+486+318+500+226) font units, and a space
	want := float64(226+609+226+486+318+500+226)*20/1000 + f.Advance(' ', 20)
	if w < want-1e-9 || w > want+1e-9 {
		t.Errorf("width %v, want %v", w, want)
	}
	if m := c.Measure(s, 20); m < want-1e-9 || m > want+1e-9 {
		t.Errorf("Measure %v, want %v", m, want)
	}
	// a copy of the run measures the rest alike
	r = c.NewRun(20)
	n, _ := r.Cluster(s)
	cp := r
	n2, w2 := cp.Cluster(s[n:])
	n3, w3 := r.Cluster(s[n:])
	if n2 != n3 || w2 != w3 {
		t.Errorf("copies: %d %v, %d %v", n2, w2, n3, w3)
	}
}

// TestShapeLanguage shapes Devanagari in the Sanskrit language system of
// FreeSans, which forms रृ otherwise than the default one (HarfBuzz's
// glyphs), and maps languages to their tags.
func TestShapeLanguage(t *testing.T) {
	for _, tc := range []struct {
		lang string
		want [2]uint32
	}{
		{"", [2]uint32{tagENG}}, {"mr", [2]uint32{tag("MAR ")}}, {"ne-NP", [2]uint32{tag("NEP ")}},
		{"ml", [2]uint32{tag("MAL "), tag("MLR ")}}, {"SA", [2]uint32{tag("SAN ")}}, {"sat", [2]uint32{tag("SAT ")}},
		{"xx", [2]uint32{}},
	} {
		if got := otLanguage(tc.lang); got != tc.want {
			t.Errorf("%q: %v, want %v", tc.lang, got, tc.want)
		}
	}
	f := freefont(t, "FreeSans", 8536)
	for _, tc := range []struct{ lang, want string }{
		{"", "1469:0:435:0:0 1488:0:0:42:35"},
		{"hi", "1469:0:435:0:0 1488:0:0:42:35"},
		{"sa", "1432:0:921:0:0 7076:0:0:-327:-1"},
	} {
		if got := dumpShaped(f.shape("रृ", 0, joinCtx{}, scriptDevanagari, otLanguage(tc.lang), 0, nil)); got != tc.want {
			t.Errorf("%q:\n got %s\nwant %s", tc.lang, got, tc.want)
		}
	}
}
