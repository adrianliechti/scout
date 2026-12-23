package browser

import (
	"fmt"
	"strings"
	"testing"
)

// TestCompositorPlainBoxes changes boxes that paint nothing themselves, for
// which nothing is painted again, and others.
func TestCompositorPlainBoxes(t *testing.T) {
	const page = `<!DOCTYPE html><style>table, td { border-collapse:separate; border-spacing:0 }</style><body style="margin:0;height:2000px;background:#fed">
		<div id=a style="position:absolute;left:20px;top:20px;width:200px;height:120px;%s"><b style="background:#8af">text</b></div>
		<table style="position:absolute;top:160px"><tr id=r><td>one<td>two</table><div id=e contenteditable style="position:absolute;top:200px;left:20px;width:100px;height:40px"></div>`
	for _, c := range []struct {
		style, change string
		paints        bool
	}{
		{"", `a.style.color = 'red'; a.firstChild.style.color = 'black'`, false}, // (the text has its own)
		{"", `a.style.width = '260px'`, false},
		{"", `a.style.height = '300px'`, false},
		{"", `a.style.cursor = 'pointer'; a.className = 'x'`, false},
		{"", `a.style.background = 'rgba(0, 0, 0, .1)'`, true},
		{"background:#cfc", `a.style.background = 'none'`, true},
		{"background:#cfc", `a.style.width = '260px'`, true},
		{"", `a.style.border = '2px solid'`, true},
		{"", `a.style.boxShadow = '0 0 5px #000'`, true},
		{"", `a.style.outline = '2px solid'`, true},
		{"", `a.style.backdropFilter = 'invert(1)'`, true},
		{"backdrop-filter:invert(1)", `a.style.backdropFilter = 'invert(.5)'`, true},
		{"backdrop-filter:invert(1)", `a.style.width = '260px'`, true},
		{"columns:2;column-gap:20px", `a.innerHTML = 'a<br>b'; a.style.columnRule = '3px solid red'`, true},
		{"", `r.style.background = '#fff'`, true},
		{"", `document.body.style.background = '#def'`, true},
		{"", `e.focus()`, true}, // (the caret)
	} {
		t.Run(c.style+" "+c.change, func(t *testing.T) {
			t.Parallel()
			_, p := newTestPage(t)
			p.SetViewport(420, 330)
			loadHTML(t, p, fmt.Sprintf(page, c.style))
			cp, w := p.NewCompositor(nil), newTestWindow(t)
			frame := func() int {
				f, err := cp.Frame(CompositeOptions{Scale: 1})
				if err != nil {
					t.Fatal(err)
				}
				w.apply(f)
				return len(f.Tiles) + len(f.Contents)
			}
			for frame() > 0 {
			}
			if got := eval(t, p, c.change); strings.HasPrefix(got, "ERR") {
				t.Fatal(got)
			}
			if n := frame(); c.paints != (n > 0) && c.change != `e.focus()` {
				t.Errorf("%d tiles painted", n)
			}
			w.check(p, c.change)
		})
	}
}
