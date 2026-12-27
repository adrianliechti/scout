package paint

import (
	"fmt"
	"image"
	"math/rand"
	"strings"
	"testing"
)

// TestSVGClipShape compares the mask of a clip path that is one plain shape
// with that of the same shape in a group, which is painted into a layer.
func TestSVGClipShape(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	num := func() float64 { return float64(rnd.Intn(600)-60) / []float64{1, 4, 7.3}[rnd.Intn(3)] }
	pick := func(vs ...string) string { return vs[rnd.Intn(len(vs))] }
	for i := range 300 {
		shape := ""
		switch rnd.Intn(4) {
		case 0:
			shape = fmt.Sprintf(`<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f"`, num(), num(), max(num(), 1), max(num(), 1))
		case 1:
			shape = fmt.Sprintf(`<circle cx="%.2f" cy="%.2f" r="%.2f"`, num(), num(), max(num()/2, 1))
		default:
			var pts []string
			for range 3 + rnd.Intn(9) {
				pts = append(pts, fmt.Sprintf("%.2f,%.2f", num(), num()))
			}
			shape = `<polygon points="` + strings.Join(pts, " ") + `"`
		}
		shape += pick("", "", ` clip-rule="evenodd"`) + pick("", "", "", ` shape-rendering="crispEdges"`) + pick("", "", ` transform="rotate(17) scale(1.3)"`) + pick("", "", "", ` visibility="hidden"`) + "/>"
		units := pick("", "", ` clipPathUnits="objectBoundingBox" transform="scale(.01)"`)
		draw := func(kids string) *image.RGBA {
			sv := ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="100" height="80"><defs><clipPath id="c"` + units + `>` + kids + `</clipPath></defs>
<g clip-path="url(#c)"><rect x="-5" y="3.5" width="99" height="70" fill="#06c"/><path d="M0 0L100 80" stroke="#fd0" stroke-width="9"/></g></svg>`))
			if sv == nil {
				t.Fatal("no SVG")
			}
			return sv.Render(100, 80)
		}
		// (a second shape that covers nothing keeps it from being plain)
		got, want := draw(shape), draw(shape+`<path d="M-50 -50h1v1z"/>`)
		if n := differ(got, want); n > 0 {
			t.Fatalf("%d: %s %s: %d bytes differ", i, units, shape, n)
		}
	}
}

func differ(a, b *image.RGBA) (n int) {
	for i := range a.Pix {
		if a.Pix[i] != b.Pix[i] {
			n++
		}
	}
	return n
}
