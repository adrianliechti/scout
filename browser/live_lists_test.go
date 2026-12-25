package browser

import (
	"fmt"
	"os"
	"testing"

	"github.com/adrianliechti/scout/html"
)

func BenchmarkSelectOptions(b *testing.B) {
	c := &Context{docState: &docState{}}
	sel := newElement("select", "")
	for range 1000 {
		sel.AppendChild(newElement("option", ""))
	}
	c.selectednessSetting(sel)
	b.Run("Reset", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			c.selectednessSetting(sel)
		}
	})
	b.Run("SelectedIndex", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if c.selectedIndex(sel) != 0 {
				b.Fatal("unexpected selection")
			}
		}
	})
}

func BenchmarkHTMLTextMutation(b *testing.B) {
	c := &Context{docState: &docState{}}
	parent := newElement("div", "")
	for range 64 {
		child := newElement("span", "")
		parent.AppendChild(child)
		parent = child
	}
	text := newText("x")
	parent.AppendChild(text)
	rec := &mutationRecord{typ: "childList", target: parent, added: []*html.Node{text}}
	b.ReportAllocs()
	for b.Loop() {
		c.htmlMutation(rec)
	}
}

// TestLiveListsRandom checks live lists, getElementById and queries by id,
// which are cached, against walks of a tree that changes at random.
func TestLiveListsRandom(t *testing.T) {
	src, err := os.ReadFile("testdata/livelists.js")
	if err != nil {
		t.Fatal(err)
	}
	_, p := newTestPage(t)
	setContent(t, p, `<!DOCTYPE html><body></body>`)
	for seed := 1; seed <= 60; seed++ {
		if got := eval(t, p, fmt.Sprintf("%s(%d, 250)", src, seed*7919)); got != "" {
			t.Fatalf("seed %d:\n%s", seed, got)
		}
	}
}

// A live collection survives a switch from an ambiguous name to a single
// match or no matches, and still observes the order when the nodes return.
func TestWindowNamedChanges(t *testing.T) {
	_, p := newTestPage(t)
	setContent(t, p, `<!DOCTYPE html><form id=foo name=foo></form><section><b id=foo></b></section>`)
	if got := eval(t, p, `(() => {
		const collection = window.foo, [a, b] = collection;
		const wrap = b.parentNode, states = [];
		function check(...expected) {
			const actual = window.foo;
			states.push(collection.length === expected.length &&
				expected.every((e,i) => collection[i] === e) &&
				(expected.length > 1 ? expected.every((e,i) => actual[i] === e) : actual === expected[0]));
		}
		check(a, b);
		wrap.remove();
		check(a);
		a.id = 'bar';
		check(a);
		a.name = 'bar';
		check();
		a.id = 'foo';
		check(a);
		a.name = 'foo';
		a.removeAttribute('name');
		check(a);
		document.body.prepend(wrap);
		check(b, a);
		document.body.append(wrap);
		check(a, b);
		wrap.remove();
		b.id = 'bar';
		document.body.append(wrap);
		check(a);
		a.id = '';
		check();
		const img = document.createElement('img');
		img.name = 'foo';
		document.body.append(img);
		check(img);
		img.remove();
		check();
		return states.indexOf(false);
	})()`); got != "-1" {
		t.Fatalf("incorrect Window named lookup at step %s", got)
	}
}

func BenchmarkWindowNamedLookup(b *testing.B) {
	doc := &html.Node{Type: html.DocumentNode}
	c := &Context{docState: &docState{doc: doc}}
	w := &windowNamed{c: c}
	n := newElement("div", "")
	n.Attr = []html.Attribute{{Key: "id", Val: "target"}}
	doc.AppendChild(n)
	for range 10000 {
		n.AppendChild(newElement("span", ""))
	}
	leaf := newElement("span", "")
	rec := mutationRecord{typ: "childList", target: n, added: []*html.Node{leaf}}
	b.ReportAllocs()
	for b.Loop() {
		n.AppendChild(leaf)
		c.indexIDs(&rec)
		c.mutationVersion++
		if w.lookup("target")[0] != n {
			b.Fatal("missing named element")
		}
		n.RemoveChild(leaf)
	}
}

// TestSelectOptionInserts checks which option is selected as others come
// and go.
func TestSelectOptionInserts(t *testing.T) {
	_, p := newTestPage(t)
	setContent(t, p, `<!DOCTYPE html><select id=s></select>`)
	for _, c := range [][2]string{
		{`s.add(new Option('a')); s.add(new Option('b')); s.selectedIndex + s.value`, "0a"},
		{`s.value = 'b'; s.add(new Option('c'), s.options[0]); s.selectedIndex + s.value`, "2b"},
		{`s.add(new Option('d', 'd', false, true)); s.add(new Option('e')); s.selectedIndex + s.value`, "3d"},
		{`s.remove(3); s.selectedIndex + s.value`, "0c"},
		{`s.options[1].selected = true; s.append(new Option('f')); s.options[0].remove(); s.selectedIndex + s.value`, "0a"},
		{`const g = document.createElement('optgroup'); s.append(g); g.append(s.options[0]); s.selectedIndex + s.value`, "3a"},
		{`s.selectedIndex = -1; s.append(new Option('g')); s.selectedIndex + s.value`, "0b"},
		{`s.multiple = true; s.options[1].selected = true; s.append(new Option('h', 'h', true, true)); [...s.selectedOptions].map((o) => o.value).join()`, "b,e,h"},
		{`s.multiple = false; s.append(new Option('i')); [...s.selectedOptions].map((o) => o.value).join()`, "b"},
		{`s.length = 0; s.append(new Option('j')); s.selectedIndex + s.value + s.length`, "0j1"},
	} {
		if got := eval(t, p, "{"+c[0]+"}"); got != c[1] {
			t.Errorf("%s = %s, want %s", c[0], got, c[1])
		}
	}
}

func TestSelectIndexedGrowth(t *testing.T) {
	_, p := newTestPage(t)
	setContent(t, p, `<select id=s><option>A</option><option>B</option></select>`)
	for _, tc := range [][2]string{
		{"s.options[4]=new Option('X'); s.options.length+' '+s.options[4].text", "5 X"},
		{"s.options[2]=new Option('C'); s.selectedIndex=2; s.length=4; s.value+' '+s.length", "C 4"},
		{"s.options[3]=null; s.length+':'+s.value", "3:C"},
		{"s.options[100000]=new Option('ignored'); s.options.length+':'+s.value", "3:C"},
		{"s.length=100001; s.length+':'+s.value", "3:C"},
	} {
		if got := eval(t, p, tc[0]); got != tc[1] {
			t.Errorf("%s = %v, want %s", tc[0], got, tc[1])
		}
	}
}
