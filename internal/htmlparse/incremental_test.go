package htmlparse

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html/atom"

	"github.com/adrianliechti/scout/html"
)

func render(t *testing.T, n *Node) string {
	t.Helper()
	var b bytes.Buffer
	if err := html.Render(&b, n); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// parseChunks parses the chunks of src incrementally.
func parseChunks(src []string) (*Node, error) {
	ps := NewParser(nil, true)
	for _, s := range src {
		ps.Write(s)
		for ps.Pump() != nil {
		}
	}
	ps.Close()
	for ps.Pump() != nil {
	}
	return ps.Document(), ps.Err()
}

func TestFragmentCDATA(t *testing.T) {
	const src = "<![CDATA[x]]>y<![CDATA[z]]>"
	for _, tc := range []struct{ ns, tag, want string }{
		{"svg", "title", "xyz"},
		{"svg", "path", "xyz"},
		{"svg", "template", "xyz"},
		{"math", "mn", "xyz"},
		{"", "div", "<!--[CDATA[x]]-->y<!--[CDATA[z]]-->"},
	} {
		ctx := &Node{Type: ElementNode, Namespace: tc.ns, Data: tc.tag, DataAtom: atom.Lookup([]byte(tc.tag))}
		nodes, err := ParseFragment(strings.NewReader(src), ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got string
		for _, n := range nodes {
			got += render(t, n)
		}
		if got != tc.want {
			t.Errorf("whole fragment in %s = %q, want %q", tc.tag, got, tc.want)
		}
		ps, err := NewFragmentParser(ctx, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range chars(src) {
			ps.Write(s)
			ps.Pump()
		}
		ps.Close()
		ps.Pump()
		if got, want := render(t, ps.Root()), "<html>"+tc.want+"</html>"; got != want {
			t.Errorf("streamed fragment in %s = %q, want %q", tc.tag, got, want)
		}
	}
}

func TestTemplateFragmentForms(t *testing.T) {
	ctx := &Node{Type: ElementNode, Data: "template", DataAtom: atom.Template}
	nodes, err := ParseFragment(strings.NewReader("<form><form><div>a</form>b"), ctx)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("fragment: %v, %d nodes", err, len(nodes))
	}
	if got, want := render(t, nodes[0]), "<form><form><div>a</div></form>b</form>"; got != want {
		t.Errorf("template content = %q, want %q", got, want)
	}
}

func TestEmptyEndTagDoesNotSplitText(t *testing.T) {
	doc, err := parseChunks(chars("<head>\n  </>\n  <title>x</title></head><pre></>\nx</pre>"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := render(t, doc), "<html><head>\n  \n  <title>x</title></head><body><pre>x</pre></body></html>"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func BenchmarkIncrementalTextRuns(b *testing.B) {
	const chunk = "<![CDATA[0123456789abcdef]]>"
	src := []byte("<svg>" + strings.Repeat(chunk, 4096) + "</svg>")
	b.ReportAllocs()
	for b.Loop() {
		p := NewDocumentParser(&Hooks{}, true, src)
		p.Pump()
		if err := p.Err(); err != nil {
			b.Fatal(err)
		}
	}
}

func chars(s string) []string {
	var out []string
	for _, r := range s {
		out = append(out, string(r))
	}
	return out
}

func TestIncrementalMatchesWhole(t *testing.T) {
	cases := []string{
		"<p>One<p>Two",
		"<!DOCTYPE html><title>a &amp; b</title><script>if (a < b) x = '</p>'</script><p>x&notin;y &not z",
		"<pre>\n\nA</pre><textarea>\nB</textarea>",
		"<table><tr><td>a<b>b</td></tr></table>x\r\ny\rz",
		"<svg><script>1</script><foreignObject><p>t</p></foreignObject></svg>",
		"<b><p>x</b>y</p><!-- c --><plaintext>a<b>",
		"<a href=x>1<div>2</a>3</div>",
		"<template><td>x</td></template><body a=b><body c=d>",
	}
	for _, src := range cases {
		want, err := ParseWithOptions(strings.NewReader(src))
		if err != nil {
			t.Fatal(err)
		}
		got, err := parseChunks(chars(src))
		if err != nil {
			t.Fatal(err)
		}
		if w, g := render(t, want), render(t, got); w != g {
			t.Errorf("%q:\n whole: %s\n chars: %s", src, w, g)
		}
	}
}

// TestHtml5libIncremental parses the html5lib tree-construction inputs in
// $HTML5LIB_DIR one character at a time and compares with whole parses.
func TestHtml5libIncremental(t *testing.T) {
	dir := os.Getenv("HTML5LIB_DIR")
	if dir == "" {
		t.Skip("HTML5LIB_DIR not set")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.dat"))
	total, bad := 0, 0
	for _, f := range files {
		for _, src := range datInputs(t, f) {
			total++
			want, err := ParseWithOptions(strings.NewReader(src))
			if err != nil {
				continue
			}
			got, err := parseChunks(chars(src))
			if err != nil {
				bad++
				t.Logf("%s %q: %v", filepath.Base(f), src, err)
				continue
			}
			doc := NewDocumentParser(nil, true, []byte(src))
			for doc.Pump() != nil {
				doc.EnterScript()
				doc.LeaveScript()
			}
			if err := doc.Err(); err != nil || render(t, want) != render(t, doc.Document()) {
				t.Errorf("%s %q: document parser differs: %v", filepath.Base(f), src, err)
			}
			if w, g := render(t, want), render(t, got); w != g {
				bad++
				t.Logf("%s %q:\n whole: %s\n chars: %s", filepath.Base(f), src, w, g)
			}
		}
	}
	t.Logf("%d/%d differ", bad, total)
}

func datInputs(t *testing.T, path string) []string {
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	var cur []string
	in, fragment := false, false
	flush := func() {
		if cur != nil && !fragment {
			out = append(out, strings.Join(cur, "\n"))
		}
		cur, fragment = nil, false
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "#data":
			flush()
			in, cur = true, []string{}
		case strings.HasPrefix(line, "#"):
			if line == "#document-fragment" {
				fragment = true
			}
			if line == "#script-off" {
				fragment = true // skip
			}
			in = false
		case in:
			cur = append(cur, line)
		}
	}
	flush()
	return out
}

// dumpTree writes n's children in the html5lib tree-construction format.
func dumpTree(b *strings.Builder, n *Node, depth int) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		indent := "| " + strings.Repeat("  ", depth)
		switch c.Type {
		case ElementNode:
			name := c.Data
			if c.Namespace == "svg" || c.Namespace == "math" {
				name = c.Namespace + " " + name
			}
			b.WriteString(indent + "<" + name + ">\n")
			attrs := slices.Clone(c.Attr)
			slices.SortFunc(attrs, func(x, y Attribute) int {
				return strings.Compare(attrName(x), attrName(y))
			})
			for _, a := range attrs {
				b.WriteString(indent + "  " + attrName(a) + "=\"" + a.Val + "\"\n")
			}
			if c.DataAtom == atom.Template && c.Namespace == "" {
				b.WriteString(indent + "  content\n")
				dumpTree(b, c, depth+2)
				continue
			}
		case TextNode:
			b.WriteString(indent + "\"" + c.Data + "\"\n")
		case CommentNode:
			b.WriteString(indent + "<!-- " + c.Data + " -->\n")
		case RawNode:
			b.WriteString(indent + "<?" + c.Namespace + " " + c.Data + "?>\n")
		case DoctypeNode:
			b.WriteString(indent + "<!DOCTYPE " + c.Data)
			var pub, sys string
			for _, a := range c.Attr {
				if a.Key == "public" {
					pub = a.Val
				} else if a.Key == "system" {
					sys = a.Val
				}
			}
			if pub != "" || sys != "" {
				b.WriteString(" \"" + pub + "\" \"" + sys + "\"")
			}
			b.WriteString(">\n")
		}
		dumpTree(b, c, depth+1)
	}
}

func attrName(a Attribute) string {
	if a.Namespace != "" {
		return a.Namespace + " " + a.Key
	}
	return a.Key
}

// TestHtml5libExpected compares whole and character-at-a-time parses of
// the document tests in $HTML5LIB_DIR with their expected trees.
func TestHtml5libExpected(t *testing.T) {
	dir := os.Getenv("HTML5LIB_DIR")
	if dir == "" {
		t.Skip("HTML5LIB_DIR not set")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.dat"))
	total, bad := 0, 0
	for _, f := range files {
		for _, tc := range datCases(t, f) {
			total++
			want := tc.doc
			doc, err := ParseWithOptions(strings.NewReader(tc.data), ParseOptionEnableScripting(tc.scripting))
			if err != nil {
				bad++
				continue
			}
			var b strings.Builder
			dumpTree(&b, doc, 0)
			if got := b.String(); got != want {
				bad++
				t.Logf("%s %q:\n want:\n%s got:\n%s", filepath.Base(f), tc.data, want, got)
			}
		}
	}
	t.Logf("%d/%d differ", bad, total)
}

type datCase struct {
	data, doc string
	scripting bool
}

func datCases(t *testing.T, path string) []datCase {
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []datCase
	for _, block := range strings.Split("\n"+string(src), "\n#data\n")[1:] {
		sections := map[string]string{}
		key, lines := "#data", []string{}
		flush := func() { sections[key] = strings.Join(lines, "\n") }
		for _, line := range strings.Split(block, "\n") {
			if strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "#!") && len(line) > 1 && line[1] >= 'a' && line[1] <= 'z' && !strings.Contains(line, " ") {
				flush()
				key, lines = line, nil
				continue
			}
			lines = append(lines, line)
		}
		flush()
		if _, ok := sections["#document-fragment"]; ok {
			continue
		}
		_, off := sections["#script-off"]
		doc := strings.TrimRight(sections["#document"], "\n") + "\n"
		out = append(out, datCase{data: sections["#data"], doc: doc, scripting: !off})
	}
	return out
}

// Keep both an outer write and the tail of the network input pending.
func TestScriptInsertionPoints(t *testing.T) {
	for _, extra := range []string{"", strings.Repeat("x", 10000)} {
		ps := NewParser(nil, true)
		ps.Write("<body>start<script>1</script>end")
		if ps.Pump() == nil {
			t.Fatal("missing outer script")
		}
		ps.EnterScript()
		ps.Insert("a<script>2</script>b")
		ps.Insert("c")
		ps.Write("!")
		ps.Close()
		if ps.Pump() == nil {
			t.Fatal("missing inner script")
		}
		ps.EnterScript()
		ps.Insert("[" + extra)
		ps.Insert("]")
		if s := ps.Pump(); s != nil || ps.Done() {
			t.Fatal("read past inner insertion point")
		}
		ps.LeaveScript()
		if s := ps.Pump(); s != nil || ps.Done() {
			t.Fatal("read past outer insertion point")
		}
		ps.Insert("d")
		ps.LeaveScript()
		if s := ps.Pump(); s != nil || !ps.Done() || ps.Err() != nil {
			t.Fatalf("incomplete parse: %v", ps.Err())
		}
		want := "<html><head></head><body>start<script>1</script>a<script>2</script>[" + extra + "]bcdend!</body></html>"
		if got := render(t, ps.Document()); got != want {
			t.Fatalf("input order lost, got %.120q (%d bytes)", got, len(got))
		}
	}
}

func BenchmarkParserScriptHandoffs(b *testing.B) {
	src := strings.Repeat("<script>0</script>", 128) + strings.Repeat("tail ", 100000)
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		p := NewParser(nil, true)
		p.Write(src)
		p.Close()
		n := 0
		for p.Pump() != nil {
			p.EnterScript()
			p.LeaveScript()
			n++
		}
		if n != 128 || p.Err() != nil {
			b.Fatal(n, p.Err())
		}
	}
}

// A scanner and the parser consume the same immutable bytes. Their
// mutable lookahead and markup inserted by scripts must remain private.
func TestDocumentSource(t *testing.T) {
	const a = "<body><script>outer()</script>"
	const inserted = "<script>inner()</script><i>x</i>"
	tail := "<b>déjà</b>" + strings.Repeat("long tail ", 5000) + "<q>end</q>"
	src := []byte(a + tail)
	var p *Parser
	got := map[string]int{}
	p = NewDocumentParser(&Hooks{Insert: func(_, n, _ *Node) {
		if off, ok := p.SourceTagEnd(); ok && n.Type == ElementNode {
			got[n.Data] = off
		}
	}}, true, src)
	if p.Pump() == nil {
		t.Fatal("missing first script")
	}
	p.EnterScript()
	scan := p.Speculate(nil)
	p.Insert(inserted)
	if p.Pump() == nil {
		t.Fatal("missing inserted script")
	}
	p.EnterScript()
	p.Insert("<u>nested</u>")
	p.LeaveScript()
	// The rest of the inserted input is still pending at this point.
	p.LeaveScript()
	for _, ps := range []*Parser{scan, p} {
		if ps.Pump() != nil || !ps.Done() || ps.Err() != nil {
			t.Fatalf("incomplete parse: %v", ps.Err())
		}
	}
	if !strings.Contains(render(t, p.Document()), "inner()</script><u>nested</u><i>x</i><b>déjà") ||
		strings.Contains(render(t, scan.Document()), "inner()") || string(src) != a+tail {
		t.Fatalf("document or scanner input changed: %.150q, %.150q", render(t, p.Document()), render(t, scan.Document()))
	}
	for _, name := range []string{"script", "b", "q"} {
		tag := "<" + name + ">"
		want := strings.Index(a+tail, tag) + len(tag)
		if got[name] != want {
			t.Errorf("%s end at %d, want %d", name, got[name], want)
		}
	}
	for _, name := range []string{"u", "i"} {
		if _, ok := got[name]; ok {
			t.Errorf("generated tag %s got a document position", name)
		}
	}
}

func BenchmarkDocumentParser(b *testing.B) {
	input := []byte(strings.Repeat("<script>0</script>", 128) + strings.Repeat("tail ", 100000))
	b.SetBytes(int64(len(input)))
	b.ReportAllocs()
	for b.Loop() {
		p := NewDocumentParser(nil, true, input)
		n := 0
		for p.Pump() != nil {
			p.EnterScript()
			p.LeaveScript()
			n++
		}
		if n != 128 || p.Err() != nil {
			b.Fatal(n, p.Err())
		}
	}
}

// A speculative parser can drop script text but must discover exactly
// the same following elements, including around escaped script data.
func TestScannerScriptBoundaries(t *testing.T) {
	for _, data := range []string{
		"", "<", "<!", "<!-", "<!--", "<!-->", "<!--<script", "test < 2 && x < 3",
		"<script></scripture>", "<!--<script></script><meta name=fake>-->",
		"<!--<ScRiPt >data</sCrIpT >-->", "<!---<script/><!--</script><link>--->",
		"<!--<script>--></script><link rel=preload><script>", "a\x00b\r\nc💚",
	} {
		text := "<script>" + data + "</sCrIpT ><link rel=stylesheet><script>2</script><body>text"
		parse := func(step int, skip bool) string {
			hooks := &Hooks{}
			if skip {
				hooks.SkipScriptText = func(int) {}
			}
			ps := NewParser(hooks, true)
			for i := 0; i < len(text); i += step {
				ps.Write(text[i:min(len(text), i+step)])
				for ps.Pump() != nil {
				}
			}
			ps.Close()
			for ps.Pump() != nil {
			}
			if err := ps.Err(); err != nil {
				t.Fatal(err)
			}
			if !skip {
				var strip func(*Node)
				strip = func(n *Node) {
					if n.Type == ElementNode && n.Data == "script" {
						for n.FirstChild != nil {
							n.RemoveChild(n.FirstChild)
						}
					}
					for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
						strip(ch)
					}
				}
				strip(ps.Document())
			}
			return render(t, ps.Document())
		}
		want := parse(len(text), false)
		for i := 1; i <= len(text); i++ {
			if got := parse(i, true); got != want {
				t.Fatalf("for %q in chunks of %d: got %q, want %q", data, i, got, want)
			}
		}
	}
}
