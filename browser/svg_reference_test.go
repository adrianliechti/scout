package browser

import (
	"fmt"
	"testing"
)

// An effect can reference an SVG element that has no box, in a document
// with a drawing that shows HTML.
func TestEffectReferencesWithoutBox(t *testing.T) {
	for name, def := range map[string][2]string{
		"mask":     {`<mask id="r"><rect width="50" height="50" fill="#fff"/></mask>`, "mask:url(#r)"},
		"clipPath": {`<clipPath id="r"><rect width="50" height="50"/></clipPath>`, "clip-path:url(#r)"},
		"filter":   {`<filter id="r"><feGaussianBlur stdDeviation="2"/></filter>`, "filter:url(#r)"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, p := newTestPage(t)
			p.SetViewport(300, 300)
			loadHTML(t, p, fmt.Sprintf(`<!DOCTYPE html>
				<svg width="100" height="100"><foreignObject width="100" height="100"><p>text</p></foreignObject></svg>
				<svg width="0" height="0"><defs>%s</defs></svg>
				<div style="width:100px;height:100px;background:red;%s">a</div>`, def[0], def[1]))
			cp, w := p.NewCompositor(nil), newTestWindow(t)
			for {
				f, err := cp.Frame(CompositeOptions{Scale: 1})
				if err != nil {
					t.Fatal(err)
				}
				w.apply(f)
				if len(f.Tiles)+len(f.Contents) == 0 {
					break
				}
			}
			w.check(p, name)
			if p.Crashed() {
				t.Error("page crashed")
			}
		})
	}
}
