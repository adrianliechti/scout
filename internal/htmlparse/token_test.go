package htmlparse

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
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

// Tokens share the memory of their strings and attributes, but nothing they
// can change of each other's: also those of a stream, whose buffer moves.
func TestTokensKeep(t *testing.T) {
	var src strings.Builder
	n := 3000
	for i := range n {
		fmt.Fprintf(&src, "<p id=i%d class='%s'>text %d &amp;\r\n%s</p>", i, strings.Repeat("c", i%300), i, strings.Repeat("t", i*7%600))
	}
	for name, r := range map[string]io.Reader{
		"string": strings.NewReader(src.String()),
		"stream": iotest.OneByteReader(strings.NewReader(src.String())),
	} {
		var tags, texts []Token
		z := NewTokenizer(r)
		for tt := z.Next(); tt != ErrorToken; tt = z.Next() {
			tok := z.Token()
			switch tt {
			case StartTagToken:
				tok.Attr[0].Val += "!"
				tok.Attr = append(tok.Attr, Attribute{Key: "added", Val: "x"})
				tags = append(tags, tok)
			case TextToken:
				texts = append(texts, tok)
			}
		}
		if len(tags) != n || len(texts) != n {
			t.Fatalf("%s: %d tags and %d texts", name, len(tags), len(texts))
		}
		for i := range n {
			want := []Attribute{{Key: "id", Val: fmt.Sprintf("i%d!", i)}, {Key: "class", Val: strings.Repeat("c", i%300)}, {Key: "added", Val: "x"}}
			if !slices.Equal(tags[i].Attr, want) {
				t.Fatalf("%s: tag %d has %v", name, i, tags[i].Attr)
			}
			if want := fmt.Sprintf("text %d &\n%s", i, strings.Repeat("t", i*7%600)); texts[i].Data != want {
				t.Fatalf("%s: text %d is %q", name, i, texts[i].Data)
			}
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
