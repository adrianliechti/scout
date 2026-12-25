package browser

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestStyleAttributeSharing(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><section style="--gap: 3px">
		<div id=a style="padding: var(--gap)"></div>
		<div id=b style="padding: var(--gap)"></div>
		<div id=x data-w=31 style="width: attr(data-w px)"></div>
		<div id=y data-w=54 style="width: attr(data-w px)"></div>
	</section>
	<section style="--gap: 8px"><div id=d style="padding: var(--gap)"></div></section>`)
	snap := func(want string) {
		t.Helper()
		if got := eval(t, p, `[...[a,b,d].map(e=>getComputedStyle(e).paddingLeft),
			...[x,y].map(e=>getComputedStyle(e).width)].join(" ")`); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	snap("3px 3px 8px 31px 54px")
	p.Do(func(c *Context) {
		a, b := c.elementByID(c.doc, "a"), c.elementByID(c.doc, "b")
		if c.cssInlineBlock(a) != c.cssInlineBlock(b) || c.cssStyleOf(a, "").vals != c.cssStyleOf(b, "").vals {
			t.Error("identical declarations with the same inputs were not shared")
		}
	})
	eval(t, p, `a.style.paddingLeft="11px"; x.dataset.w="29"; b.parentNode.style.setProperty("--gap", "7px")`)
	snap("11px 7px 8px 29px 54px")
	eval(t, p, `a.setAttribute("style", b.getAttribute("style")); d.parentNode.appendChild(b)`)
	snap("7px 8px 8px 29px 54px")
}

// TestStyleSharing checks that elements sharing computed values (and
// layout styles) get the same computed styles and boxes as without
// sharing, before and after mutations.
func TestStyleSharing(t *testing.T) {
	page := `<!DOCTYPE html><style>
.r:nth-child(odd) td { color: red } .big { font-size: 20px } td { padding: .5em }
a { text-decoration: underline } .c { display: contents } .flex { display: flex }
.v { --w: 30px } .u td { width: var(--w, 10px) } li::before { content: counter(list-item) ". " }
.hide td:first-child { display: none } u { text-decoration-color: green }
</style>
<table border=1 cellpadding=3>
<tr class=r><td>a<td>b<td><a href=#>l</a></tr>
<tr class=r><td>a<td>b<td><a href=#>l</a></tr>
<tr class="r big"><td>a<td>b<td><a href=#>l</a></tr>
<tr class=r style="color:blue"><td>a<td>b<td><a href=#>l</a></tr>
<tr class="r v u"><td>a<td width=50>b<td><a href=#>l</a></tr>
<tr class="r u"><td>a<td width=60>b<td><a href=#>l</a></tr>
<tr class=r><td>a<td>b<td><input value=x></tr>
<tr class=r><td>a<td>b<td><input value=longer></tr>
</table>
<table><tr><td>other table<td>cell</tr></table>
<div class=flex><div class=c><span>flex item</span></div></div>
<div><div class=c><span>inline</span></div></div>
<u><p><a>deco</a></p></u><p><a>deco</a></p>
<ol><li>a<li>b<li class=big>c</ol>
<div lang=de><p>x</p></div><div><p>x</p></div>`
	mutate := `(() => {
		const rows = document.querySelectorAll('tr.r');
		rows[1].classList.add('big'); rows[2].classList.remove('big'); rows[3].classList.add('hide');
		rows[0].cells[1].style.fontWeight = 'bold';
		document.querySelector('.flex').classList.remove('flex');
		document.querySelector('ol').insertAdjacentHTML('afterbegin', '<li>z');
		document.querySelectorAll('td[width]')[0].setAttribute('width', '60');
	})()`
	snap := `(() => [...document.body.querySelectorAll('*')].map(e => {
		const cs = getComputedStyle(e), r = e.getBoundingClientRect();
		const b = getComputedStyle(e, '::before').content;
		return e.tagName + ' ' + [r.x, r.y, r.width, r.height].join(',') + ' ' + b + ' ' + [...cs].map(p => p + ':' + cs.getPropertyValue(p)).join(';');
	}).join('\n'))()`
	run := func(noShare bool) (before, after string) {
		cssNoShare = noShare
		defer func() { cssNoShare = false }()
		_, p := newTestPage(t)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := p.SetContent(ctx, page); err != nil {
			t.Fatal(err)
		}
		before = eval(t, p, snap)
		eval(t, p, mutate)
		after = eval(t, p, snap)
		return
	}
	b0, a0 := run(true)
	b1, a1 := run(false)
	diff := func(what, want, got string) {
		if want == got {
			return
		}
		wl, gl := strings.Split(want, "\n"), strings.Split(got, "\n")
		for i := range min(len(wl), len(gl)) {
			if wl[i] != gl[i] {
				t.Errorf("%s: element %d differs with sharing:\n got  %.300s\n want %.300s", what, i, gl[i], wl[i])
				return
			}
		}
		t.Errorf("%s: %d elements, want %d", what, len(gl), len(wl))
	}
	diff("before", b0, b1)
	diff("after mutations", a0, a1)
	if strings.Count(b1, "\n") < 60 {
		t.Fatalf("snapshot too small: %d", strings.Count(b1, "\n"))
	}
}

// TestLargeTableSharesStyles checks that a table's rows compute their
// styles once: 2000 rows of cells share a few computed values and layout
// styles (laying them out separately took a second and 100 MB).
func TestLargeTableSharesStyles(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var b strings.Builder
	for i := 0; i < 2000; i++ {
		b.WriteString(`<tr><td>1</td><td>row</td><td><a href="#1">link</a></td></tr>`)
	}
	if err := p.SetContent(ctx, `<table border=1>`+b.String()+`</table>`); err != nil {
		t.Fatal(err)
	}
	p.Do(func(c *Context) {
		tree := c.layoutTree()
		vals := map[*cssVals]bool{}
		styles := map[any]bool{}
		cells := 0
		for n, es := range c.css.styles {
			if n.Data == "td" || n.Data == "a" || n.Data == "tr" {
				cells++
				vals[es.vals] = true
				styles[tree.Box(n).Style] = true
			}
		}
		if cells != 10000 || len(vals) > 4 || len(styles) > 4 {
			t.Errorf("%d rows, cells and links: %d computed values, %d layout styles", cells, len(vals), len(styles))
		}
	})
}
