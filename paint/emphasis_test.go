package paint

import (
	"image"
	"slices"
	"testing"
)

// Emphasis marks: over and under horizontal text, at half the font size,
// centered on each character but punctuation and spaces (& takes one);
// on the right of vertical-rl text, turned with it. The boxes of the
// marks' pixels are Chromium 158's for the same page.
func TestPaintEmphasis(t *testing.T) {
	img, _, _ := render(t, `<style>body{margin:0;font:40px Arial;background:#fff} div{height:80px;color:#fff}</style>
<div style="text-emphasis: dot red">Hi, &amp;</div>
<div style="text-emphasis: circle red; text-emphasis-position: under">Hi</div>
<div style="writing-mode: vertical-rl; height: 100px; width: 80px; text-emphasis: dot red">Hi</div>`, Options{})
	got := redBoxes(img, image.Rect(0, 0, 300, 300))
	want := []image.Rectangle{image.Rect(12, 6, 17, 11), image.Rect(31, 6, 36, 11), image.Rect(71, 6, 76, 11),
		image.Rect(10, 130, 19, 139), image.Rect(29, 130, 38, 139), image.Rect(69, 172, 74, 177), image.Rect(69, 191, 74, 196)}
	if !slices.Equal(got, want) {
		t.Errorf("marks at %v\nwant %v", got, want)
	}
}

// redBoxes returns the bounding boxes of the groups of red pixels in r,
// top to bottom (by 20 px bands), left to right.
func redBoxes(img *image.RGBA, r image.Rectangle) []image.Rectangle {
	red := func(x, y int) bool {
		c := img.RGBAAt(x, y)
		return c.R > 150 && c.G < 120 && c.B < 120
	}
	seen := map[image.Point]bool{}
	var out []image.Rectangle
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			p := image.Pt(x, y)
			if seen[p] || !red(x, y) {
				continue
			}
			box := image.Rectangle{Min: p, Max: p.Add(image.Pt(1, 1))}
			seen[p] = true
			stack := []image.Point{p}
			for len(stack) > 0 {
				q := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				box = box.Union(image.Rectangle{Min: q, Max: q.Add(image.Pt(1, 1))})
				for dy := -1; dy <= 1; dy++ {
					for dx := -1; dx <= 1; dx++ {
						n := q.Add(image.Pt(dx, dy))
						if n.In(r) && !seen[n] && red(n.X, n.Y) {
							seen[n] = true
							stack = append(stack, n)
						}
					}
				}
			}
			out = append(out, box)
		}
	}
	slices.SortStableFunc(out, func(a, b image.Rectangle) int {
		if a.Min.Y/20 != b.Min.Y/20 {
			return a.Min.Y/20 - b.Min.Y/20
		}
		return a.Min.X - b.Min.X
	})
	return out
}
