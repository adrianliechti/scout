package browser

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
)

func rangeTestPage(t *testing.T, body string) *Page {
	t.Helper()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><body>`+body+`</body>`); err != nil {
		t.Fatal(err)
	}
	return p
}

func checkEvals(t *testing.T, p *Page, cases [][2]string) {
	t.Helper()
	for _, tc := range cases {
		if got := eval(t, p, tc[0]); got != tc[1] {
			t.Errorf("%s\n  = %q, want %q", tc[0], got, tc[1])
		}
	}
}

func TestComparePoints(t *testing.T) {
	doc, err := htmlparse.Parse(strings.NewReader(`<div><p>a</p><p>b<i>c</i></p></div>`))
	if err != nil {
		t.Fatal(err)
	}
	var div *html.Node
	walkDescendants(doc, func(n *html.Node) bool {
		if isTag(n, "div") {
			div = n
		}
		return true
	})
	p1, p2 := div.FirstChild, div.LastChild
	i := p2.LastChild
	cases := []struct {
		a    *html.Node
		ao   int
		b    *html.Node
		bo   int
		want int
	}{
		{p1, 0, p1, 1, -1},
		{p1, 1, p1, 1, 0},
		{div, 0, p1, 0, -1}, // before the child holding the other point
		{div, 1, p1, 1, 1},  // after it
		{p1, 0, div, 1, -1},
		{p1.FirstChild, 1, p2, 0, -1},
		{i, 0, p1, 0, 1},
		{div, 2, i.FirstChild, 1, 1},
	}
	for _, tc := range cases {
		if got := comparePoints(tc.a, tc.ao, tc.b, tc.bo); got != tc.want {
			t.Errorf("comparePoints(%s,%d, %s,%d) = %d, want %d", nodeName(tc.a), tc.ao, nodeName(tc.b), tc.bo, got, tc.want)
		}
		if got := comparePoints(tc.b, tc.bo, tc.a, tc.ao); got != -tc.want {
			t.Errorf("comparePoints reversed (%s,%d, %s,%d) = %d, want %d", nodeName(tc.b), tc.bo, nodeName(tc.a), tc.ao, got, -tc.want)
		}
	}
	if !precedes(p1, i) || precedes(i, p1) || !precedes(div, i) {
		t.Error("precedes: wrong tree order")
	}
}

func TestLiveRangeMutations(t *testing.T) {
	p := rangeTestPage(t, `<div id=d></div>`)
	checkEvals(t, p, [][2]string{
		// replace data: insert before, at, inside; delete overlapping start
		{`(() => { const t = new Text('abcdef'); d.append(t); const r = new Range(); r.setStart(t, 2); r.setEnd(t, 5);
			t.insertData(1, 'XX'); const a = [r.startOffset, r.endOffset];
			t.deleteData(0, 4); a.push(r.startOffset, r.endOffset);
			t.appendData('zz'); a.push(r.startOffset, r.endOffset);
			t.data = 'new'; a.push(r.startOffset, r.endOffset); t.remove(); return a.join() })()`, "4,7,0,3,0,3,0,0"},
		// UTF-16 offsets
		{`(() => { const t = new Text('😀ab'); const r = new Range(); r.setStart(t, 3); r.collapse(true);
			t.insertData(0, '😀'); return r.startOffset + ',' + t.length })()`, "5,6"},
		// split moves the part after the offset; ranges after the node shift
		{`(() => { d.innerHTML = 'abcdef'; const t = d.firstChild; const r = new Range(); r.setStart(t, 4); r.setEnd(d, 1);
			const n = t.splitText(3); return [r.startContainer === n, r.startOffset, r.endContainer === d, r.endOffset].join() })()`, "true,1,true,2"},
		// normalize merges ranges into the first Text node
		{`(() => { d.innerHTML = ''; d.append('ab', 'cd', 'ef'); const r = new Range(); r.setStart(d.childNodes[1], 1); r.setEnd(d, 2);
			d.normalize(); return [d.childNodes.length, r.startContainer === d.firstChild, r.startOffset, r.endContainer === d.firstChild, r.endOffset].join() })()`, "1,true,3,true,4"},
		// insert and remove shift offsets; removal moves ranges inside out
		{`(() => { d.innerHTML = '<p>1</p><p>2</p><p>3</p>'; const r = new Range(); r.setStart(d, 1); r.setEnd(d.lastChild.firstChild, 1);
			d.prepend(new Comment('x')); const a = [r.startOffset];
			d.lastChild.remove(); a.push(r.endContainer === d, r.endOffset);
			d.replaceChildren(); a.push(r.startOffset, r.endOffset); return a.join() })()`, "2,true,3,0,0"},
		// moving a node keeps ranges consistent
		{`(() => { d.innerHTML = '<a></a><b></b><i></i>'; const r = new Range(); r.setStart(d, 2); r.collapse(true);
			d.insertBefore(d.firstChild, d.lastChild); return d.innerHTML + ' ' + r.startOffset })()`, "<b></b><a></a><i></i> 1"},
		// the insert steps shift offsets before the node leaves its old place
		{`(() => { d.innerHTML = '<a></a><b></b><i></i>'; const r = new Range(); r.setStart(d, 2); r.collapse(true);
			d.insertBefore(d.lastChild, d.firstChild); return d.innerHTML + ' ' + r.startOffset })()`, "<i></i><a></a><b></b> 2"},
	})
}

func TestRangeContents(t *testing.T) {
	p := rangeTestPage(t, `<div id=d></div>`)
	checkEvals(t, p, [][2]string{
		{`(() => { d.innerHTML = '<p>ab<b>cd</b></p><p>ef</p>gh'; const r = new Range();
			r.setStart(d.firstChild.firstChild, 1); r.setEnd(d.lastChild, 1);
			const s = r.toString(); const f = r.cloneContents(); const div = document.createElement('div'); div.append(f);
			return s + ' ' + div.innerHTML + ' ' + d.innerHTML })()`, "bcdefg <p>b<b>cd</b></p><p>ef</p>g <p>ab<b>cd</b></p><p>ef</p>gh"},
		{`(() => { d.innerHTML = '<p>ab<b>cd</b></p><p>ef</p>gh'; const r = new Range();
			r.setStart(d.firstChild.firstChild, 1); r.setEnd(d.lastChild, 1);
			const f = r.extractContents(); const div = document.createElement('div'); div.append(f);
			return div.innerHTML + ' ' + d.innerHTML + ' ' + (r.startContainer === d) + r.startOffset + r.collapsed })()`, "<p>b<b>cd</b></p><p>ef</p>g <p>a</p>h true1true"},
		{`(() => { d.innerHTML = '<p>ab</p><p>cd</p>'; const r = new Range(); r.setStart(d.firstChild.firstChild, 1); r.setEnd(d.lastChild.firstChild, 1);
			r.deleteContents(); return d.innerHTML + ' ' + (r.startContainer === d) + r.startOffset })()`, "<p>a</p><p>d</p> true1"},
		{`(() => { d.innerHTML = 'hello'; const r = new Range(); r.setStart(d.firstChild, 1); r.setEnd(d.firstChild, 3);
			r.surroundContents(document.createElement('b')); return d.innerHTML + ' ' + (r.startContainer === d) + r.startOffset + r.endOffset })()`, "h<b>el</b>lo true12"},
		{`(() => { d.innerHTML = 'ab'; const r = new Range(); r.setStart(d.firstChild, 1);
			r.insertNode(document.createElement('i')); return d.innerHTML + ' ' + r.endOffset })()`, "a<i></i>b 2"},
		{`(() => { d.textContent = ''; const r = new Range(); r.selectNodeContents(d); const f = r.createContextualFragment('<b>x</b><script>window.ran = 1<\/script>');
			d.append(f); return d.innerHTML.replace(/<script.*/, '') + ' ' + window.ran })()`, "<b>x</b> 1"},
		{`(() => { d.innerHTML = '<p>a</p>'; const r = new Range(); r.setStart(d.firstChild, 0);
			try { r.setEnd(document.doctype, 0) } catch (e) { return e.name } })()`, "InvalidNodeTypeError"},
		{`(() => { try { new StaticRange({startContainer: document.doctype, startOffset: 0, endContainer: d, endOffset: 0}) } catch (e) { return e.name } })()`, "InvalidNodeTypeError"},
		{`(() => { const s = new StaticRange({startContainer: d, startOffset: 5, endContainer: d, endOffset: 1}); return [s.startOffset, s.endOffset, s.collapsed, s instanceof AbstractRange, 'commonAncestorContainer' in s].join() })()`, "5,1,false,true,false"},
	})
}

func TestRangeRegistryIsWeak(t *testing.T) {
	p := rangeTestPage(t, `<div id=d>text</div>`)
	eval(t, p, `for (let i = 0; i < 2000; i++) { const r = document.createRange(); r.selectNodeContents(d); }`)
	var before, after int
	_ = p.Do(func(c *Context) { before = len(c.ranges.live) })
	for i := 0; i < 3; i++ {
		runtime.GC()
	}
	eval(t, p, `window.kept = new Range(); kept.setStart(d.firstChild, 2); d.firstChild.insertData(0, 'x'); 0`)
	_ = p.Do(func(c *Context) { after = len(c.ranges.live) })
	if before < 2000 || after > 100 {
		t.Errorf("live ranges: %d before GC, %d after; want the dropped ones pruned", before, after)
	}
	if got := eval(t, p, `kept.startOffset`); got != "3" {
		t.Errorf("kept range offset = %s, want 3", got)
	}
}

func TestSelection(t *testing.T) {
	p := rangeTestPage(t, `<p id=a>The quick brown fox</p><p id=b>jumps</p><div id=ed contenteditable>
  <p>abc</p></div>`)
	checkEvals(t, p, [][2]string{
		{`getSelection() === getSelection() && document.getSelection() === getSelection()`, "true"},
		{`document.implementation.createHTMLDocument('').getSelection()`, "null"},
		{`(() => { const s = getSelection(), t = a.firstChild; s.setBaseAndExtent(t, 9, t, 4);
			return [s.anchorOffset, s.focusOffset, s.direction, s.type, s.toString()].join() })()`, "9,4,backward,Range,quick"},
		{`(() => { const s = getSelection(), t = a.firstChild; s.collapse(t, 4); s.extend(b.firstChild, 2);
			return [s.direction, s.toString(), s.containsNode(a, true), s.containsNode(a), s.containsNode(b, true)].join() })()`, "forward,quick brown foxju,true,false,true"},
		{`(() => { const s = getSelection(), t = a.firstChild; s.collapse(t, 0); s.modify('move', 'forward', 'word');
			const w = s.focusOffset; s.modify('extend', 'forward', 'character'); return w + ',' + s.toString() })()`, "3, "},
		{`(() => { let n = 0; document.onselectionchange = () => n++; const s = getSelection();
			s.selectAllChildren(b); s.getRangeAt(0).setStart(b, 0); s.removeAllRanges(); s.removeAllRanges();
			document.onselectionchange = null; return n })()`, "3"},
		// the selection's range is live
		{`(() => { const s = getSelection(); s.collapse(a.firstChild, 10); a.firstChild.insertData(0, '>> ');
			return s.anchorOffset })()`, "13"},
		// focusing an editing host puts the caret in its first text
		{`(() => { const s = getSelection(); s.collapse(b.firstChild, 1); ed.focus();
			return (s.anchorNode === ed.querySelector('p').firstChild) + ',' + s.anchorOffset })()`, "true,0"},
	})
}

func TestRangeRects(t *testing.T) {
	p := rangeTestPage(t, `<div id=d style="width:20px">abc ab</div><div id=e>   </div>`)
	checkEvals(t, p, [][2]string{
		{`(() => { const r = new Range(); r.selectNodeContents(d); const b = r.getBoundingClientRect(), e = d.getBoundingClientRect();
			return [b.x === e.x, b.y === e.y, b.width, b.height].join() })()`, "true,true,22.203125,35"},
		{`(() => { const r = new Range(); r.selectNodeContents(e); return r.getClientRects().length })()`, "0"},
		{`(() => { const r = new Range(); return r.getClientRects().length + ',' + r.getBoundingClientRect().width })()`, "0,0"},
	})
}
