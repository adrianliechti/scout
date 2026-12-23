package layout_test

import (
	"math"
	"os"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
	"github.com/adrianliechti/scout/layout/layouttest"
)

// robotoFace registers the Roboto subset of the font tests (fi, fl, ffi
// and ffl ligatures) as the family "Roboto".
func robotoFace(t testing.TB) {
	t.Helper()
	data, err := os.ReadFile("font/testdata/Roboto-Ligatures.ttf")
	if err != nil {
		t.Fatal(err)
	}
	f, err := font.Parse(data, "")
	if err != nil {
		t.Fatal(err)
	}
	layouttest.Faces["roboto"] = f
	t.Cleanup(func() { delete(layouttest.Faces, "roboto") })
}

const roboto = `<style>body { margin: 0; font-family: Roboto; font-size: 16px } div { margin-bottom: 10px }</style>`

// lineTexts returns the texts of the fragments of #id's text, by line.
func lineTexts(d *doc, id string) []string {
	var out []string
	for _, ch := range d.box(id).Children {
		for _, f := range ch.Frags {
			out = append(out, f.Text)
		}
	}
	return out
}

// Widths are Chrome 158's for the same font loaded as a web font: 16px
// "difficult" is 52.890625px with its ffi ligature, 54.25px without;
// letter spacing turns the ligature off unless font-feature-settings
// turns it on, and spaces a ligature once.
func TestLigatureWidths(t *testing.T) {
	robotoFace(t)
	d := lay(t, roboto+`<span id=a>difficult</span><br>
		<span id=b style="letter-spacing:0.01px">difficult</span><br>
		<span id=c style="font-variant-ligatures:none">difficult</span><br>
		<span id=d style="font-feature-settings:'liga' 0">difficult</span><br>
		<span id=e>office flow</span><br>
		<span id=f style="font-variant-ligatures:no-common-ligatures">difficult</span><br>
		<span id=g style="font-variant-ligatures:no-contextual">difficult</span><br>
		<span id=h>ffl fi ff fl ffi</span><br>
		<span id=i style="letter-spacing:1px">difficult</span><br>
		<span id=j><span id=k style="letter-spacing:1px;font-feature-settings:'liga' 1">difficult</span></span><br>
		<span id=l style="font-family:Arial">difficult</span><br>
		<span id=m style="font-family:Arial">office flow</span>`)
	for id, want := range map[string]float64{"a": 52.890625, "b": 54.34375, "c": 54.25, "d": 54.25, "e": 73.84375,
		"f": 54.25, "g": 52.890625, "h": 72.265625, "i": 63.25, "k": 59.890625,
		"l": 49.515625, "m": 70.859375} { // (Liberation Sans has no 'liga': Chrome's widths with it)
		d.eq("width of #"+id, d.find(id).W, want)
	}
}

// A ligature doesn't cross a soft wrap opportunity: under word-break:
// break-all each letter is measured alone (Chrome too breaks inside a
// ligature there, shaping each side alone). overflow-wrap splits a word
// inside a ligature the same way, the rest starting with a ligature
// again (Chrome: "dif" 18.484375, "fic" 17.25, "ult" 17.953125; the
// last is the rest of the word less the line before, rounded apart).
func TestLigatureLineBreaks(t *testing.T) {
	robotoFace(t)
	d := lay(t, roboto+`<div id=ba1 style="width:24.5px;word-break:break-all">difficult</div>
		<div id=ba2 style="width:20px;word-break:break-all">difficult</div>
		<div id=ow1 style="width:24.5px;overflow-wrap:anywhere">difficult</div>
		<div id=ow2 style="width:20px;overflow-wrap:anywhere">difficult</div>
		<div id=ow3 style="width:20px;overflow-wrap:break-word">difficult</div>
		<div id=wide style="width:200px;word-break:break-all">difficult</div>`)
	for id, want := range map[string]string{"ba1": "diff|icu|lt", "ba2": "dif|fic|ult", "ow1": "diff|icu|lt",
		"ow2": "dif|fic|ult", "ow3": "dif|fic|ult", "wide": "difficult"} {
		if got := strings.Join(lineTexts(d, id), "|"); got != want {
			t.Errorf("#%s lines %q, want %q", id, got, want)
		}
	}
	var ws []float64
	for _, ch := range d.box("ow2").Children {
		for _, f := range ch.Frags {
			ws = append(ws, f.W)
		}
	}
	for i, want := range []float64{18.484375, 17.25, 17.953125} {
		if i >= len(ws) || math.Abs(ws[i]-want) > 1.0/64+1e-9 {
			t.Errorf("overflow-wrap fragment widths %v, want %v at %d", ws, want, i)
			break
		}
	}
	// break-all text measures its letters alone; nowrap text ligates
	d = lay(t, roboto+`<span id=ba style="word-break:break-all">difficult</span><br>
		<span id=nw style="word-break:break-all;white-space:nowrap">difficult</span>`)
	d.eq("break-all width", d.find("ba").W, 54.25)
	d.eq("nowrap break-all width", d.find("nw").W, 52.890625)
}

// Carets, selection rectangles and caretPositionFromPoint split a
// ligature's advance evenly over its characters, as Chrome does (whose
// caret offsets inside ffi are 17.453125 and 22.015625, floored to
// 1/64 px).
func TestLigatureCarets(t *testing.T) {
	robotoFace(t)
	root, s := layouttest.Parse(roboto + `<span id=a>difficult</span>`)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 800, ViewportHeight: 600})
	text := layouttest.Find(root, "a").FirstChild
	chrome := []float64{0, 9.015625, 12.90625, 17.453125, 22.015625, 26.5625, 34.9375, 43.765625, 47.65625, 52.890625}
	for off, want := range chrome {
		r, ok := tree.CaretRect(text, off)
		if !ok || math.Abs(r.X-want) > 1.0/64+1e-9 {
			t.Errorf("caret %d at %v, want %v", off, r.X, want)
		}
	}
	if rs := tree.TextRects(text, 3, 4); len(rs) != 1 || math.Abs(rs[0].W-4.5625) > 1.0/64+1e-9 {
		t.Errorf("rects of the second f: %v", rs)
	}
	for x, want := range map[float64]int{16: 3, 20: 4, 25: 5, 52: 9} {
		if off, ok := tree.TextOffsetAt(text, x, 5); !ok || off != want {
			t.Errorf("offset at x %v: %d, want %d", x, off, want)
		}
	}
}

// text-overflow cuts a ligature whole: Chrome shows "di…" in a 33px box,
// though "dif" and the ellipsis would fit.
func TestLigatureEllipsis(t *testing.T) {
	robotoFace(t)
	d := lay(t, roboto+`<div id=e style="width:33px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis">difficult</div>`)
	fr := d.box("e").Children[0].Frags[0]
	if text, _, _, _ := fr.Shown(); !fr.IsCut() || text != "di" {
		t.Errorf("truncated to %q", text)
	}
}

func TestParseLigatures(t *testing.T) {
	const common = font.Liga | font.Clig
	for _, tc := range []struct {
		variant, rendering, settings string
		off, on                      font.Features
		spaced                       font.Features // of these, what letter spacing leaves
	}{
		{"normal", "auto", "normal", 0, 0, 0},
		{"none", "auto", "normal", common | font.Calt, 0, 0},
		{"no-common-ligatures discretionary-ligatures", "auto", "normal", common, 0, 0},
		{"no-contextual", "auto", "normal", font.Calt, 0, 0},
		{"contextual", "auto", "normal", 0, 0, 0},
		{"normal", "auto", `"liga" 0`, font.Liga, 0, 0},
		{"normal", "auto", `'liga' off, "rlig" 0`, font.Liga | font.Rlig, 0, 0},
		{"none", "auto", `"liga"`, font.Clig | font.Calt, font.Liga, font.Liga},
		{"normal", "auto", `"liga" 0, "liga" 2, "kern" 0`, font.Kern, font.Liga, font.Liga},
		{"normal", "auto", `"clig" on`, 0, font.Clig, font.Clig},
		{"normal", "auto", `"calt"`, 0, font.Calt, font.Calt},
		{"normal", "auto", `"calt" 0, "ss01"`, font.Calt, 0, 0},
		{"normal", "optimizespeed", "normal", common | font.Calt, 0, 0},
		{"contextual", "optimizespeed", "normal", common, 0, 0},
		{"common-ligatures", "optimizespeed", "normal", font.Calt, 0, 0},
		{"normal", "optimizespeed", `"calt"`, common, font.Calt, font.Calt},
		{"normal", "optimizelegibility", "normal", 0, 0, 0},
	} {
		off, on := layout.ParseLigatures(tc.variant, "auto", tc.rendering, tc.settings)
		if off != tc.off || on != tc.on {
			t.Errorf("%q, %q, %q: off %b on %b, want %b %b", tc.variant, tc.rendering, tc.settings, off, on, tc.off, tc.on)
		}
		s := layout.NewStyle()
		s.LigaturesOff, s.LigaturesOn, s.LetterSpacing = off, on, 1
		f, _ := s.Font()
		if got := s.NewRun(f, 16).Ligatures & (common | font.Calt); got != tc.spaced {
			t.Errorf("%q, %q, %q with letter spacing: %b, want %b", tc.variant, tc.rendering, tc.settings, got, tc.spaced)
		}
	}
}
