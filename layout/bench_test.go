package layout_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

// newsPage builds a news-site-like page of about n elements: a flex
// header, a grid of teaser cards with images and text, lists, a table
// and a footer.
func newsPage(n int) string {
	var sb strings.Builder
	sb.WriteString(`<!DOCTYPE html><html><head><style>
body { font-family: Arial; margin: 0; font-size: 16px; line-height: 1.5 }
.hdr { display: flex; align-items: center; justify-content: space-between; padding: 8px 16px }
.nav { display: flex; gap: 12px }
.grid { display: grid; grid-template-columns: repeat(3, 1fr); gap: 16px; padding: 16px }
.card { border: 1px solid #ddd; padding: 8px }
.card img { width: 100%; height: 120px }
.meta { font-size: 12px; color: #666 }
.side { float: right; width: 300px }
.ft { display: flex; flex-wrap: wrap }
.ft a { width: 25% }
</style></head><body>`)
	sb.WriteString(`<div class=hdr><a class=logo>heise online</a><div class=nav>`)
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&sb, `<a href="#">Section %d</a>`, i)
	}
	sb.WriteString(`</div></div><div class=side><ul>`)
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&sb, `<li><a>Most read article number %d with a title</a></li>`, i)
	}
	sb.WriteString(`</ul></div><div class=grid>`)
	count := 80
	for i := 0; count < n-200; i++ {
		fmt.Fprintf(&sb, `<article class=card><a href="#"><img src="x.jpg" alt=""></a><h3><a>Teaser headline %d about technology and science news</a></h3><p>Some teaser text that runs over a couple of lines, with <b>bold</b> and <i>italic</i> words and a <a>link</a> in it.</p><div class=meta><span>heise+</span> <time>12:3%d</time> <span>Comments: %d</span></div></article>`, i, i%10, i)
		count += 14
	}
	sb.WriteString(`</div><table>`)
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&sb, `<tr><td>Row %d</td><td>Value with text</td><td>%d</td></tr>`, i, i*7)
	}
	sb.WriteString(`</table><div class=ft>`)
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&sb, `<a>Footer link %d</a>`, i)
	}
	sb.WriteString(`</div></body></html>`)
	return sb.String()
}

func countElements(n *html.Node) int {
	c := 0
	if n.Type == html.ElementNode {
		c = 1
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		c += countElements(ch)
	}
	return c
}

func BenchmarkLayoutNews(b *testing.B) {
	root, s := layouttest.Parse(newsPage(3000))
	b.ReportMetric(float64(countElements(root)), "elements")
	// resolve styles once: the benchmark measures layout
	for n := range walk(root) {
		s.Style(n)
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		layout.Layout(root, s, layout.Options{ViewportWidth: 1280, ViewportHeight: 720})
	}
}

func BenchmarkHitTestNews(b *testing.B) {
	root, s := layouttest.Parse(newsPage(3000))
	t := layout.Layout(root, s, layout.Options{ViewportWidth: 1280, ViewportHeight: 720})
	t.DisplayList()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		t.HitTest(float64(i%1280), float64(i%720), 0, float64(i%3000))
	}
}

func walk(n *html.Node) func(func(*html.Node) bool) {
	return func(yield func(*html.Node) bool) {
		var rec func(n *html.Node) bool
		rec = func(n *html.Node) bool {
			if n.Type == html.ElementNode && !yield(n) {
				return false
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if !rec(c) {
					return false
				}
			}
			return true
		}
		rec(n)
	}
}

// Inner scroll containers keep the layout but change the positions,
// transforms and clips of the display items.
func BenchmarkRepositionNews(b *testing.B) {
	root, s := layouttest.Parse(newsPage(3000))
	t := layout.Layout(root, s, layout.Options{ViewportWidth: 1280, ViewportHeight: 720})
	n := len(t.DisplayList())
	b.ReportAllocs()
	for b.Loop() {
		t = t.Reposition()
		if len(t.DisplayList()) != n {
			b.Fatal("different item count")
		}
	}
}

// A compositor with a frame already in flight snapshots the layout
// before starting the next paint.
func BenchmarkCloneNews(b *testing.B) {
	root, s := layouttest.Parse(newsPage(3000))
	t := layout.Layout(root, s, layout.Options{ViewportWidth: 1280, ViewportHeight: 720})
	c, _ := t.Clone(nil, nil)
	b.ReportAllocs()
	for b.Loop() {
		c, _ = t.Clone(nil, c)
	}
}
