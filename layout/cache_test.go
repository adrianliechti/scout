package layout_test

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

// nestedPage nests depth containers, cycling through a column flex
// container, a row flex container, a grid and a table, each with a text
// sibling of the next one. Flex and grid containers measure their items
// before laying them out: without the layout cache, the work is
// exponential in the depth.
func nestedPage(depth int) string {
	var sb strings.Builder
	sb.WriteString(`<!DOCTYPE html><html><head><style>
body { font-family: Arial; margin: 0; font-size: 14px; line-height: 1.4 }
.col { display: flex; flex-direction: column; gap: 4px; padding: 2px }
.row { display: flex; align-items: stretch; gap: 6px; padding: 2px }
.row > .grow { flex: 1 }
.grid { display: grid; grid-template-columns: auto 1fr; gap: 3px }
td { vertical-align: middle; padding: 1px }
.pad { padding: 0 5% }
</style></head><body>`)
	for i := 0; i < depth; i++ {
		switch i % 4 {
		case 0:
			fmt.Fprintf(&sb, `<div class=col><p>Column %d with <span class=pad>padded</span> text</p>`, i)
		case 1:
			fmt.Fprintf(&sb, `<div class=row><span>Row %d</span><div class=grow>`, i)
		case 2:
			fmt.Fprintf(&sb, `<div class=grid><b>Grid %d</b><div>`, i)
		case 3:
			fmt.Fprintf(&sb, `<table><tr><td>Cell %d<br>with<br>three lines</td><td>`, i)
		}
	}
	sb.WriteString(`<p>The innermost text, long enough to wrap onto a second line in the narrower containers.</p>`)
	for i := depth - 1; i >= 0; i-- {
		switch i % 4 {
		case 0:
			sb.WriteString(`</div>`)
		case 1, 2:
			sb.WriteString(`</div></div>`)
		case 3:
			sb.WriteString(`</td></tr></table>`)
		}
	}
	sb.WriteString(`</body></html>`)
	return sb.String()
}

// mixedPage combines what the layout cache must keep apart: items measured
// under several constraints (column flex with min-height auto, stretched
// rows, baseline alignment, wrapping), grid items with auto rows, table
// cells stretched to their rows, percentages of definite and indefinite
// heights, aspect ratios, and inline content whose intrinsic sizes are
// computed after its layout (flex items of a fixed width).
const mixedPage = `<!DOCTYPE html><html><head><style>
body { font-family: Arial; margin: 0; font-size: 16px }
.col { display: flex; flex-direction: column; height: 300px }
.col > div { flex: 1; min-height: auto }
.row { display: flex; align-items: baseline; flex-wrap: wrap; gap: 8px }
.stretch { display: flex; height: 120px }
.stretch > div { width: 30% }
.half { height: 50%; background-color: #eee }
.grid { display: grid; grid-template-columns: 100px 1fr 2fr; gap: 4px }
.span2 { grid-column: span 2 }
.ratio { aspect-ratio: 2; width: 50% }
.ib { display: inline-block; padding: 0 10% }
td { vertical-align: middle }
.fl { float: left; width: 40% }
.abs { position: absolute; top: 10%; right: 0; width: 25% }
.rel { position: relative }
</style></head><body>
<div class=col><div>First <span class=ib>inline block</span></div><div><div class=half>half of an auto height</div></div><div>Third</div></div>
<div class=row><span style="font-size: 30px">Big</span><span>small</span><div class=col style="height: auto"><div>a</div><div>b</div></div><span class=ib>padded inline block with text</span></div>
<div class=stretch><div><div class=half>half of a stretched height</div></div><div class=ratio></div><div><p>text that wraps in a narrow item of a stretched row</p></div></div>
<div class=grid><div>one</div><div class=span2>two spanning<br>two columns</div><div class=row><span>a</span><span>b</span></div><div><div class=half>half</div></div><div>three lines<br>of<br>text</div></div>
<table><tr><td>a<br>b<br>c</td><td><div class=row><span>middle</span><span class=ib>aligned</span></div></td><td><div class=col style="height: auto"><div>x</div><div>y</div></div></td></tr></table>
<div style="display: flex; flex-direction: column"><div style="display: flex"><div style="width: 100%">an item of a fixed width with <span>an inline box</span></div><p style="width: 200px">and <b>bold</b> text</p></div></div>
<div class=rel><div class=fl>float with <span class=ib>an inline block</span></div><p>Text beside the float, <span class=ib>padded</span>, long enough to wrap around it.</p><div class=abs><div class=row><span>abs</span><span>row</span></div></div></div>
</body></html>`

// randomPage nests random containers (flex, grid, table, block, inline
// block) with random sizes, percentages and alignments around text.
func randomPage(r *rand.Rand) string {
	pick := func(vs ...string) string { return vs[r.IntN(len(vs))] }
	size := func(prop string) string {
		return pick("", "", prop+": "+pick("120px", "50%", "100%", "30%", "min-content")+"; ")
	}
	edges := func() string {
		return pick("", "", "padding: 2% 3px; ", "margin: 1% 2px; ", "padding: 4px; border: 1px solid")
	}
	// what else says where lines go in an item or a cell given its height
	lines := func() string {
		return pick("", "", "", "text-align: right; ", "align-content: center; ", "direction: rtl; ", "text-indent: 10%; ",
			"overflow: hidden; text-overflow: ellipsis; white-space: nowrap; ", "display: list-item; margin-left: 30px; ",
			"display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; overflow: hidden; ", "contain: layout; ")
	}
	var sb strings.Builder
	var node func(depth int)
	node = func(depth int) {
		if depth > 4 || r.IntN(5) == 0 {
			switch r.IntN(4) {
			case 0:
				sb.WriteString(pick("a few words", "x", "a longer run of text that wraps in narrow boxes"))
			case 1:
				fmt.Fprintf(&sb, `<span style="padding: 0 %s">inline %s</span>`, pick("0", "5%", "4px"), pick("box", "box with more words"))
			case 2:
				sb.WriteString(`one<br>two<br>three`)
			default:
				fmt.Fprintf(&sb, `<div style="%s%s">leaf</div>`, size("width"), size("height"))
			}
			return
		}
		kids := 1 + r.IntN(3)
		style := size("width") + size("height") + size("min-height") + pick("", "padding: 3px 2%; ", "margin: 2px; ")
		switch r.IntN(6) {
		case 0, 1:
			style += "display: flex; flex-direction: " + pick("row", "column") + "; align-items: " +
				pick("stretch", "flex-start", "center", "baseline") + "; flex-wrap: " + pick("nowrap", "wrap") + "; "
			sb.WriteString(`<div style="` + style + `">`)
			for range kids {
				fmt.Fprintf(&sb, `<div style="%s%s%s">`, pick("", "flex: 1; ", "flex: 0 0 40%; ", "flex: 0 1 100px; "), size("width")+size("height"), edges()+lines())
				node(depth + 1)
				sb.WriteString(`</div>`)
			}
			sb.WriteString(`</div>`)
		case 2:
			style += "display: grid; grid-template-columns: " + pick("auto 1fr", "100px 1fr 2fr", "1fr", "min-content auto") + "; align-items: " + pick("stretch", "start", "center") + "; "
			sb.WriteString(`<div style="` + style + `">`)
			for range kids + 1 {
				sb.WriteString(`<div style="` + size("height") + edges() + lines() + `">`)
				node(depth + 1)
				sb.WriteString(`</div>`)
			}
			sb.WriteString(`</div>`)
		case 3:
			fmt.Fprintf(&sb, `<table style="%s"><tr>`, size("width")+size("height"))
			for range kids {
				fmt.Fprintf(&sb, `<td style="vertical-align: %s; %s">`, pick("top", "middle", "bottom", "baseline"), edges())
				node(depth + 1)
				sb.WriteString(`</td>`)
			}
			sb.WriteString(`</tr></table>`)
		case 4:
			sb.WriteString(`<div style="display: inline-block; ` + style + `">`)
			node(depth + 1)
			sb.WriteString(`</div> text`)
		default:
			sb.WriteString(`<div style="` + style + `">`)
			for range kids {
				node(depth + 1)
			}
			sb.WriteString(`</div>`)
		}
	}
	sb.WriteString(`<!DOCTYPE html><html><body style="margin: 0; font-family: Arial">`)
	for range 3 {
		node(0)
	}
	sb.WriteString(`</body></html>`)
	return sb.String()
}

// The layout cache must not change any layout: every box has the same
// geometry with it and without it.
func TestLayoutCacheUnchanged(t *testing.T) {
	defer layout.SetCache(true)
	check := func(name, src string, w float64) bool {
		t.Helper()
		root, s := layouttest.Parse(src)
		opt := layout.Options{ViewportWidth: w, ViewportHeight: 720}
		layout.SetCache(false)
		want := layout.Layout(root, s, opt).Geometry()
		layout.SetCache(true)
		got := layout.Layout(root, s, opt).Geometry()
		if got == want {
			return true
		}
		gl, wl := strings.Split(got, "\n"), strings.Split(want, "\n")
		for i := range min(len(gl), len(wl)) {
			if gl[i] != wl[i] {
				t.Errorf("%s at %gpx: line %d differs with the cache:\n got  %s\n want %s", name, w, i+1, gl[i], wl[i])
				break
			}
		}
		return false
	}
	for name, src := range map[string]string{"nested": nestedPage(9), "mixed": mixedPage, "news": newsPage(1000)} {
		for _, w := range []float64{1280, 390} {
			check(name, src, w)
		}
	}
	r := rand.New(rand.NewPCG(1, 2))
	for i := range 500 {
		src := randomPage(r)
		if !check(fmt.Sprintf("random page %d", i), src, []float64{1280, 390}[i%2]) {
			t.Logf("the page:\n%s", src)
			break
		}
	}
}

// Nested flex and grid containers lay out each box a bounded number of
// times, not a number exponential in their depth.
func TestLayoutNestedLinear(t *testing.T) {
	root, s := layouttest.Parse(nestedPage(40))
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 1280, ViewportHeight: 720})
	boxes := 0
	tree.Root.Walk(func(*layout.Box) bool { boxes++; return true })
	if n := tree.Layouts(); n > 10*boxes {
		t.Errorf("%d layouts for %d boxes", n, boxes)
	}
}

func BenchmarkLayoutNested(b *testing.B) {
	root, s := layouttest.Parse(nestedPage(24))
	for n := range walk(root) {
		s.Style(n)
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		layout.Layout(root, s, layout.Options{ViewportWidth: 1280, ViewportHeight: 720})
	}
}
