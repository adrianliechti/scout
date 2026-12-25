package paint

import (
	"image/color"
	"testing"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
	"github.com/adrianliechti/scout/layout/layouttest"
)

func init() { layouttest.UseReferenceFonts() }

// Emoji draw in Noto Color Emoji's colors, whatever the text color, at
// its alpha; text shadows take their silhouette. Pixels are Chromium
// 158's for the same text (its bitmap scaling differs by a few levels).
func TestPaintEmoji(t *testing.T) {
	if e := font.EmojiFont(); e == nil || e.Name() != "NotoColorEmoji" {
		t.Skip("Noto Color Emoji is not installed")
	}
	img, tree, root := render(t, `<style>body{margin:0;font:48px Arial;background:#fff} div{height:60px}</style>
		<div><span id=a>😀</span></div>
		<div><span id=b style="color:red">😀</span></div>
		<div><span id=c style="color:rgba(0,0,0,0.5)">😀</span></div>
		<div><span id=d style="color:transparent">😀</span></div>
		<div><span id=e style="text-decoration:underline">😀</span></div>`, Options{})
	// text-shadow: 0 0 0 #0f0 (which the test styler doesn't parse)
	for _, ch := range tree.Box(layouttest.Find(root, "d")).Children {
		st := *ch.Style
		st.TextShadow = []layout.Shadow{{Color: color.NRGBA{0, 255, 0, 255}}}
		ch.Style = &st
	}
	img = Paint(tree, Options{})
	at := func(id string, dx, dy int) (int, int) {
		r := tree.BoundingRect(layouttest.Find(root, id))
		return int(r.X) + dx, int(r.Y) + dy
	}
	// the face's middle (Chrome: 253, 224, 48) and its mouth's edge (243,
	// 162, 79), at 30, 17 and 0 above the baseline (43 below the span's top)
	for _, id := range []string{"a", "b"} {
		if x, y := at(id, 30, 26); !near(px(img, x, y), 253, 224, 48) {
			t.Errorf("#%s face %v", id, px(img, x, y))
		}
		if x, y := at(id, 30, 43); !near(px(img, x, y), 243, 162, 79) {
			t.Errorf("#%s mouth %v", id, px(img, x, y))
		}
	}
	// half the alpha: half way to the white background
	if x, y := at("c", 30, 26); !near(px(img, x, y), 254, 239, 151) {
		t.Errorf("half alpha %v", px(img, x, y))
	}
	// transparent text, its shadow green
	if x, y := at("d", 30, 26); !near(px(img, x, y), 0, 255, 0) {
		t.Errorf("shadow %v", px(img, x, y))
	}
	// an underline is drawn under the emoji, Chrome's order
	r := tree.BoundingRect(layouttest.Find(root, "e"))
	under := false
	for y := int(r.Y + 45); y < int(r.Y+r.H); y++ {
		if c := px(img, int(r.X)+30, y); c.R < 40 && c.G < 40 && c.B < 40 {
			under = true
		}
	}
	if under {
		t.Error("the underline is drawn over the emoji")
	}
}
