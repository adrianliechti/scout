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
