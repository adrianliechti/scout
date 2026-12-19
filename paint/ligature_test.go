package paint

import (
	"os"
	"testing"

	"github.com/adrianliechti/scout/layout/font"
	"github.com/adrianliechti/scout/layout/layouttest"
)

// Text draws its font's ligature glyphs: "difficult" in Roboto inks
// 2.7px less at 32px with its ffi ligature, as wide as layout measured
// it, and the ligature's pixels differ from those of its letters.
func TestPaintLigatures(t *testing.T) {
	data, err := os.ReadFile("../layout/font/testdata/Roboto-Ligatures.ttf")
	if err != nil {
		t.Fatal(err)
	}
	f, err := font.Parse(data, "")
	if err != nil {
		t.Fatal(err)
	}
	layouttest.Faces["roboto"] = f
	defer delete(layouttest.Faces, "roboto")
	img, tree, root := render(t, `<style>body{margin:0;font-family:Roboto;font-size:32px;background-color:#fff;color:#000} div{height:50px}</style>
		<div><span id=a>difficult</span></div><div><span id=b style="font-variant-ligatures:none">difficult</span></div>
		<div><span id=c>ffi</span></div><div><span id=d style="font-variant-ligatures:none">ffi</span></div>`, Options{})
	ink := func(id string) (right int) {
		r := tree.BoundingRect(layouttest.Find(root, id))
		for x := 0; x < 200; x++ {
			for y := int(r.Y); y < int(r.Y+r.H); y++ {
				if px(img, x, y).R < 128 {
					right = x
					break
				}
			}
		}
		return right
	}
	la, lb := ink("a"), ink("b")
	if w := tree.BoundingRect(layouttest.Find(root, "a")).W; w != 105.78125 || lb-la < 2 || lb-la > 3 {
		t.Errorf("ligated text %vpx wide, ink to %d; %d without ligatures", w, la, lb)
	}
	rc := tree.BoundingRect(layouttest.Find(root, "c"))
	rd := tree.BoundingRect(layouttest.Find(root, "d"))
	same := true
	for y := 0; y < int(rc.H); y++ {
		for x := 0; x < 40; x++ {
			if px(img, x, int(rc.Y)+y) != px(img, x, int(rd.Y)+y) {
				same = false
			}
		}
	}
	if same || rc.W >= rd.W {
		t.Errorf("ffi drawn as its letters (%vpx, %vpx without the ligature)", rc.W, rd.W)
	}
}
