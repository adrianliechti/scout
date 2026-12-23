package font

import (
	"os"
	"testing"
)

// naskh returns the test subset of Noto Naskh Arabic at a weight.
func naskh(t *testing.T, wght float64) *Font {
	t.Helper()
	data, err := os.ReadFile("testdata/NotoNaskhArabic-Subset.ttf")
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse(data, "")
	if err != nil {
		t.Fatal(err)
	}
	return f.Instance(map[string]float64{"wght": wght})
}

// TestShapeArabic shapes Arabic words: joined forms (of letters without
// presentation forms too), marks placed by GPOS and ordered by UTR 53,
// ZWNJ and ZWJ, a mark alone, the variation of the anchors with the weight
// and pieces of words in their context. The glyphs, clusters (bytes),
// advances and offsets are HarfBuzz 15's.
func TestShapeArabic(t *testing.T) {
	for _, tc := range []struct {
		wght                      float64
		before, text, after, want string
	}{
		{400, "", "السلام", "", "2:0:238:0:0 38:2:212:0:0 18:4:663:0:0 37:6:310:0:0 5:8:300:0:0 40:10:489:0:0"},
		{400, "", "ب\u0650س\u0652م\u0650", "", "10:0:275:0:0 86:0:0:70:-31 95:0:0:39:-201 18:4:663:0:0 94:4:0:294:-222 43:8:528:0:0 95:8:0:238:-62"},
		{400, "", "الل\u064e\u0651ه\u0650", "", "2:0:238:0:0 38:2:212:0:0 36:4:245:0:0 91:4:0:-1:-18 93:4:0:-3:104 49:10:452:0:0 95:10:0:149:-62"},
		{700, "", "الل\u064e\u0651ه\u0650", "", "2:0:284:0:0 38:2:217:0:0 36:4:245:0:0 91:4:0:-6:13 93:4:0:-6:148 49:10:466:0:0 95:10:0:140:-74"},
		{400, "", "پښتو", "", "11:0:343:0:0 88:0:0:48:-8 18:2:663:0:0 82:2:0:285:-420 86:2:0:262:-31 9:4:360:0:0 83:4:0:53:-444 55:6:468:0:0"},
		{400, "", "کوردی", "", "31:0:415:0:0 55:2:468:0:0 14:4:386:0:0 12:6:414:0:0 56:8:618:0:0"},
		{400, "", "(نص)", "", "105:0:346:0:0 10:1:275:0:0 82:1:0:65:-308 21:3:1099:0:0 104:5:346:0:0"},
		{400, "", "کت\u200cاب", "", "31:0:415:0:0 7:2:817:0:0 83:2:0:229:-434 1:4:0:0:0 2:7:238:0:0 6:9:772:0:0 86:9:0:308:-31"},
		{400, "", "ك\u200d", "", "31:0:415:0:0 1:0:0:0:0"},
		{400, "", "ك\u0650\u0651\u0654", "", "28:0:558:0:0 90:0:0:157:0 85:0:0:157:-289 91:0:0:124:-325 95:0:0:162:-62"},
		{400, "", "\u0650", "", "80:0:603:0:0 95:0:0:200:-106"},
		{400, "", "كت", "اب", "31:0:415:0:0 9:2:360:0:0 83:2:0:53:-444"},
		{400, "كت", "اب", "", "3:0:253:0:0 6:2:772:0:0 86:2:0:308:-31"},
		{400, "س", "س", "س", "18:0:663:0:0"},
	} {
		ctx := Context(0).After(tc.before).Before(tc.after, 0)
		jc := joinCtx{pre: uint8(ctx & ctxPre), post: uint8(ctx & ctxPost >> 3)}
		pre := rune(0)
		if tc.before != "" {
			pre = 'a'
		}
		if got := dumpShaped(naskh(t, tc.wght).shape(tc.text, pre, jc, scriptArabic, otLanguage(""), 0, nil)); got != tc.want {
			t.Errorf("%q in %q..%q at %v:\n got %s\nwant %s", tc.text, tc.before, tc.after, tc.wght, got, tc.want)
		}
	}
}

// TestArabicPieces: a word set in pieces keeps its joined forms, letter
// spacing goes to spaces only, and brackets are mirrored.
func TestArabicPieces(t *testing.T) {
	f := naskh(t, 400)
	width := func(ls float64, pieces ...string) float64 {
		w := 0.0
		for i, p := range pieces {
			var ctx Context
			for _, q := range pieces[:i] {
				ctx = ctx.After(q)
			}
			var after Context
			for j := len(pieces) - 1; j > i; j-- {
				after = Context(0).Before(pieces[j], after)
			}
			run := f.NewRun(100)
			run.LetterSpacing = ls
			run.SetContext(ctx.Before("", after), p)
			for p != "" {
				n, cw := run.Cluster(p)
				w, p = w+cw, p[n:]
			}
		}
		return w
	}
	whole := width(0, "كتاب كتاب")
	if got := width(0, "ك", "تا", "ب كت", "اب"); got != whole {
		t.Errorf("in pieces: %v, want %v", got, whole)
	}
	if got := width(3, "كتاب كتاب"); got != whole+3 {
		t.Errorf("letter-spacing: %v, want %v", got, whole+3)
	}
	if got, want := width(3, "كتاب ", "(12)"), width(0, "كتاب ", "(12)")+3; got != want {
		t.Errorf("letter-spacing of digits after: %v, want %v", got, want)
	}
	if got, want := width(3, "(12)", " كتاب"), width(0, "(12)", " كتاب")+3; got != want {
		t.Errorf("letter-spacing of digits before: %v, want %v", got, want)
	}
	run := f.NewRun(100)
	open, _, _, _ := run.GlyphsRTL("(نص)", nil)
	if want := f.glyph(')').g; open[0].ID != want {
		t.Errorf("open bracket: glyph %d, want %d", open[0].ID, want)
	}
}
