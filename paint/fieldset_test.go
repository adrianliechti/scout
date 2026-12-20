package paint

import (
	"image/color"
	"testing"
)

// TestFieldsetLegendGap checks a fieldset's border and background around
// its rendered legend, as Chrome paints them: from the middle of a legend
// taller than the border, and the border not behind the legend (in
// vertical-rl, on the right). The pixels are Chromium's.
func TestFieldsetLegendGap(t *testing.T) {
	img, _, _ := render(t, `<style>body{margin:0} fieldset{margin:0;border:2px solid #000;padding:0 10px;background:#00f}
	legend{padding:0;width:50px;height:18px}</style>
	<fieldset style="width:200px;height:40px"><legend></legend></fieldset>
	<fieldset style="writing-mode:vertical-rl;height:200px;width:40px"><legend style="width:18px;height:50px"></legend></fieldset>`, Options{})
	white, black, blue := color.RGBA{255, 255, 255, 255}, color.RGBA{0, 0, 0, 255}, color.RGBA{0, 0, 255, 255}
	for _, c := range []struct {
		x, y int
		want color.RGBA
	}{
		{5, 4, white},   // above the border: the box is inset by (18 - 2) / 2
		{5, 9, black},   // the top border, through the legend's middle
		{30, 9, blue},   // not behind the legend: the background shows
		{61, 9, blue},   // (the legend is 12..62)
		{63, 9, black},  // after it
		{150, 9, black}, // after it
		{1, 5, white},   // the left border starts at the inset top
		{1, 20, black},
		{100, 30, blue},
		// vertical-rl, 64 wide at y 44: the right border is inset by 8
		{63, 65, white},
		{55, 70, blue}, // behind the legend (y 46..96)
		{55, 120, black},
		{1, 120, black},
	} {
		if got := img.RGBAAt(c.x, c.y); got != c.want {
			t.Errorf("(%d, %d) = %v, want %v", c.x, c.y, got, c.want)
		}
	}
}
