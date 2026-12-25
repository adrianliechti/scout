package htmlparse

import (
	"strings"
	"testing"
)

// Attribute names compare without ASCII case only. The first spelling
// wins, including on elements with enough attributes to need an index.
func TestTokenAttributes(t *testing.T) {
	for _, extra := range []string{"", " a b c d e f g h i j k l"} {
		src := "<A ClAss='first &amp; best'" + extra + " cLAss=second É=1 é=2 name='a\x00b' HREF=/x href=/y>"
		z := NewTokenizer(strings.NewReader(src + "<A CLASS=next>"))
		if z.Next() != StartTagToken || string(z.Raw()) != src {
			t.Fatal("changed the raw bytes of the tag")
		}
		tok := z.Token()
		if z.Next() != StartTagToken || z.Token().Attr[0].Val != "next" {
			t.Fatal("lost attribute on the next element")
		}
		if tok.Data != "a" || len(tok.Attr) != 5+len(strings.Fields(extra)) {
			t.Fatalf("token: %+v", tok)
		}
		want := map[string]string{"class": "first & best", "É": "1", "é": "2", "name": "a�b", "href": "/x"}
		for _, a := range tok.Attr {
			if a.Val != want[a.Key] {
				t.Errorf("attribute %q: got %q, want %q", a.Key, a.Val, want[a.Key])
			}
			delete(want, a.Key)
		}
		if len(want) > 0 {
			t.Errorf("missing: %v", want)
		}
	}
}

func BenchmarkTokenizeCards(b *testing.B) {
	src := strings.Repeat(`<div class="card" data-id="3"><a href="/p?a=1&amp;b=2"><img loading=lazy src="/p.jpg" width=200 height=160 alt="a card"></a><b>Title</b></div>`, 1000)
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		z := NewTokenizer(strings.NewReader(src))
		for z.Next() != ErrorToken {
			z.Token()
		}
	}
}
