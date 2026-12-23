package font

import (
	"os"
	"testing"
)

// TestShapeThai shapes Thai in TLWG Loma, the font Chrome on Linux sets
// Thai in, when it is installed: SARA AM's NIKHAHIT goes before the tone
// mark (น้ำ), marks have no advance and sit where GPOS puts them; the
// glyphs, clusters, advances and offsets are HarfBuzz's.
func TestShapeThai(t *testing.T) {
	data, err := os.ReadFile("/usr/share/fonts/opentype/tlwg/Loma.otf")
	if err != nil {
		t.Skip(err)
	}
	f, err := Parse(data, "")
	if err != nil {
		t.Fatal(err)
	}
	if n := f.SFNT().NumGlyphs(); n != 368 {
		t.Skipf("Loma has %d glyphs, not 368: another version", n)
	}
	for _, tc := range []struct{ text, want string }{
		{"น้ำ", "229:0:1400:0:0 277:0:0:-137:0 273:0:0:-113:0 254:0:1150:0:0"},
		{"ปั้น", "231:0:1300:0:0 253:0:0:-200:0 273:0:0:-176:0 229:9:1400:0:0"},
		{"ฟุ้ง", "235:0:1450:0:0 337:0:0:-179:0 260:0:0:0:0 211:9:1000:0:0"},
		{"ทำ", "227:0:1350:0:0 277:0:0:0:0 254:0:1150:0:0"},
		{"ป่ำ", "231:0:1300:0:0 277:0:0:-240:0 272:0:0:-240:0 254:0:1150:0:0"},
		{"ภาษาไทย", "236:0:1350:0:0 254:3:1150:0:0 245:6:1350:0:0 254:9:1150:0:0 268:12:1030:0:0 227:15:1350:0:0 238:18:1200:0:0"},
	} {
		if got := dumpShaped(f.shape(tc.text, 0, joinCtx{}, scriptThai, otLanguage(""), 0, nil)); got != tc.want {
			t.Errorf("%q:\n got %s\nwant %s", tc.text, got, tc.want)
		}
	}
}
