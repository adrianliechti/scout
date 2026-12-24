package markdown

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// convert loads src into a page and converts its body.
func convert(t *testing.T, b *browser.Browser, src string, o Options) string {
	t.Helper()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	var out string
	if err := p.Do(func(c *browser.Context) { out = Convert(c, nil, o) }); err != nil {
		t.Fatal(err)
	}
	return out
}

func newBrowser(t *testing.T) *browser.Browser {
	b := browser.New(browser.Options{})
	t.Cleanup(b.Close)
	return b
}

type mdCase struct {
	name, html string
	want       string   // the whole output, when set
	has, lacks []string // parts of it
}

func runCases(t *testing.T, cases []mdCase, o Options) {
	t.Helper()
	b := newBrowser(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := convert(t, b, "<!DOCTYPE html><html><head><style>body{margin:0;font:16px sans-serif} "+
				".sr-only{position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap;border:0}"+
				"</style></head><body>"+tc.html+"</body></html>", o)
			if tc.want != "" && got != tc.want {
				t.Errorf("got\n%s\nwant\n%s", got, tc.want)
			}
			for _, h := range tc.has {
				if !strings.Contains(got, h) {
					t.Errorf("lacks %q:\n%s", h, got)
				}
			}
			for _, l := range tc.lacks {
				if strings.Contains(got, l) {
					t.Errorf("has %q:\n%s", l, got)
				}
			}
		})
	}
}

func TestLayoutDisplay(t *testing.T) {
	runCases(t, []mdCase{
		{name: "block spans get lines",
			html: `<a href="https://x.test/gh"><span style="display:block">GitHub</span><span style="display:block">Repository hosting</span></a>
				<div><span style="display:block">one</span><span style="display:block">two</span></div>`,
			want: "[GitHub Repository hosting](https://x.test/gh)\none\ntwo\n"},
		{name: "inline divs share a line",
			html: `<p><div style="display:inline">alpha</div> <div style="display:inline">beta</div></p>`,
			want: "alpha beta\n"},
		{name: "a margin separates words",
			html: `<p><span>Price</span><span style="margin-left:12px">NEW</span><span>er</span></p>`,
			want: "Price NEWer\n"},
		{name: "flex row is one line",
			html: `<nav style="display:flex;gap:20px"><a href="https://x.test/a">Home</a><a href="https://x.test/b">News</a><span>Sport</span></nav>`,
			want: "[Home](https://x.test/a) [News](https://x.test/b) Sport\n"},
		{name: "flex column is lines",
			html: `<div style="display:flex;flex-direction:column"><span>19</span><span>DEC</span></div>`,
			want: "19\nDEC\n"},
		{name: "list item starting with a block",
			html: `<ul><li><div>first</div></li><li><button>second</button></li></ul>`,
			want: "- first\n- second\n"},
		{name: "screen-reader text in flow",
			html: `<p><span class="sr-only">Price:</span><span>CHF</span> 12.–</p>`,
			want: "Price: CHF 12.–\n"},
	}, Options{Links: true})
}

func TestLayoutHidden(t *testing.T) {
	runCases(t, []mdCase{
		{name: "visibility hidden",
			html: `<p>shown</p><div style="visibility:hidden"><p>gone</p><p style="visibility:visible">back</p></div>`,
			has:  []string{"shown", "back"}, lacks: []string{"gone"}},
		{name: "collapsed menu",
			html: `<p>page</p><ul style="height:0;overflow:hidden"><li><a href="https://x.test/m">menu item</a></li></ul>`,
			want: "page\n"},
		{name: "off-canvas panel",
			html: `<p>page</p><nav style="position:fixed;left:0;top:0;width:300px;transform:translateX(-100%)"><a href="https://x.test/m">drawer link</a></nav>`,
			want: "page\n"},
		{name: "skip link",
			html: `<a class="sr-only" href="#main">Skip to content</a><main id="main"><p>content</p></main>`,
			want: "content\n"},
		{name: "screen-reader heading kept",
			html: `<h2 class="sr-only">Folders and files</h2><p>files</p>`,
			want: "## Folders and files\n\nfiles\n"},
		{name: "carousel slides kept",
			html: `<div style="width:300px;overflow-x:auto;white-space:nowrap"><div style="display:inline-block;width:280px">slide one</div><div style="display:inline-block;width:280px">slide two</div><div style="display:inline-block;width:280px">slide three</div></div>`,
			has:  []string{"slide one", "slide two", "slide three"}},
		{name: "icon link labelled by off-page text",
			html: `<p>follow <a href="https://x.test/fb" style="display:inline-block;width:20px;height:20px;background:#00f"><span style="position:absolute;left:-9999px">Facebook</span></a></p>`,
			want: "follow [Facebook](https://x.test/fb)\n"},
		{name: "hover-only anchor dropped",
			html: `<h2>Install <a href="https://x.test/#install" aria-label="Permalink: Install" style="opacity:0;display:inline-block;width:16px;height:16px"></a></h2>`,
			want: "## Install\n"},
		{name: "transparent card link kept",
			html: `<div style="position:relative;width:200px;height:200px"><p>Camera X</p><a href="https://x.test/p/1" aria-label="Camera X, 12 Mpx" style="position:absolute;inset:0;opacity:0"></a></div>`,
			has:  []string{"Camera X", "[Camera X, 12 Mpx](https://x.test/p/1)"}},
		{name: "tracking pixel",
			html: `<p>text</p><img src="https://x.test/t.gif" alt="pixel" width="1" height="1">`,
			want: "text\n"},
	}, Options{Links: true})
}

func TestLayoutFallback(t *testing.T) {
	// when the layout would hide more than it shows, all is shown
	hidden := strings.Repeat("<p>hidden text that is long enough to count</p>", 10)
	runCases(t, []mdCase{
		{name: "mostly hidden",
			html: `<p>shown</p><div style="visibility:hidden">` + hidden + `</div>`,
			has:  []string{"shown", "hidden text"}},
	}, Options{Links: true})
	runCases(t, []mdCase{
		{name: "no layout",
			html: `<p>shown</p><div style="visibility:hidden"><p>gone</p></div>`,
			has:  []string{"shown", "gone"}},
	}, Options{Links: true, NoLayout: true})
}

func TestLinkDestinations(t *testing.T) {
	runCases(t, []mdCase{
		{name: "parentheses",
			html: `<a href="https://x.test/Rust_(language)">Rust</a>`,
			want: "[Rust](https://x.test/Rust_%28language%29)\n"},
		{name: "space in the query",
			html: `<a href="https://x.test/?q=a b">search</a>`,
			want: "[search](https://x.test/?q=a%20b)\n"},
		{name: "image",
			html: `<img src="https://x.test/Foo_(bar).png" alt="Foo" width="100" height="100">`,
			want: "![Foo](https://x.test/Foo_%28bar%29.png)\n"},
	}, Options{Links: true, Images: true})
}

func TestTables(t *testing.T) {
	runCases(t, []mdCase{
		{name: "nested layout tables",
			html: `<table><tr><td><table><tr><td>1.</td><td><center><a href="https://x.test/v"><div style="width:10px;height:10px"></div></a></center></td><td><a href="https://x.test/s">Story</a> (site)</td></tr>
				<tr><td colspan="2"></td><td>10 points | 3 comments</td></tr><tr style="height:5px"></tr></table></td></tr></table>`,
			want: "1. [Story](https://x.test/s) (site)\n10 points | 3 comments\n"},
		{name: "data table with headers",
			html: `<table><thead><tr><th>Name</th><th>Size</th><th></th></tr></thead><tbody><tr><td>a|b</td><td>1</td><td></td></tr><tr><td>c</td><td>2</td><td></td></tr></tbody></table>`,
			want: "| Name | Size |\n| --- | --- |\n| a\\|b | 1 |\n| c | 2 |\n"},
		{name: "bordered table is data",
			html: `<table border="1"><tr><td>x</td><td>1</td></tr><tr><td>y</td><td>2</td></tr></table>`,
			want: "| x | 1 |\n| --- | --- |\n| y | 2 |\n"},
		{name: "small borderless table is layout",
			html: `<table><tr><td>left</td><td>right</td></tr><tr><td>below</td><td>more</td></tr></table>`,
			want: "left right\nbelow more\n"},
		{name: "presentation role",
			html: `<table role="presentation"><tr><th>a</th><th>b</th></tr><tr><td>c</td><td>d</td></tr></table>`,
			want: "a b\nc d\n"},
	}, Options{Links: true})
}

func TestFrontMatter(t *testing.T) {
	b := newBrowser(t)
	src := `<!DOCTYPE html><html lang="de-CH"><head><title>Headline: the story | Site</title>
<meta property="og:site_name" content="Site">
<meta name="description" content="What happened.">
<meta property="og:description" content="What happened, in short.">
<script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"WebSite","name":"Site"},
 {"@type":"NewsArticle","headline":"Headline: the story","author":[{"@type":"Person","name":"Ada"},{"@type":"Person","name":"Bob"}],"datePublished":"2026-12-19T08:09:36Z"}]}</script>
</head><body><h1>Headline: the story</h1><p>Text.</p></body></html>`
	got := convert(t, b, src, Options{Meta: true})
	want := `---
title: "Headline: the story"
site: Site
author: Ada, Bob
published: 2026-12-19T08:09:36Z
lang: de-CH
description: What happened, in short.
---

# Headline: the story

Text.
`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := convert(t, b, `<title>Plain</title><p>x</p>`, Options{Meta: true}); got != "---\ntitle: Plain\n---\n\nx\n" {
		t.Errorf("title only: got\n%s", got)
	}
	if got := convert(t, b, `<title>Plain</title><p>x</p>`, Options{Meta: true, Plain: true}); got != "x\n" {
		t.Errorf("plain: got\n%s", got)
	}
}

func TestYAMLValue(t *testing.T) {
	for in, want := range map[string]string{
		"Go (programming language)": "Go (programming language)",
		"Blick: News":               `"Blick: News"`,
		"- dash":                    `"- dash"`,
		"2048":                      `"2048"`,
		"yes":                       `"yes"`,
		`say "hi"`:                  `say "hi"`,
		`"quoted" \ text`:           `"\"quoted\" \\ text"`,
		"2026-12-19T08:09:36Z":      "2026-12-19T08:09:36Z",
	} {
		if got := yamlValue(in); got != want {
			t.Errorf("yamlValue(%q) = %s, want %s", in, got, want)
		}
	}
}

// Ruby: a base and its annotation run together as in Chrome's innerText;
// content-visibility: auto's skipped contents stay (as content scrolled
// out of view does), hidden's are left out like display: none.
func TestLayoutRubyAndContentVisibility(t *testing.T) {
	runCases(t, []mdCase{
		{name: "ruby",
			html: `<p>x<ruby>東京<rp>(</rp><rt>とうきょう</rt><rp>)</rp></ruby>y and <ruby>漢<rt>kan</rt>字<rt>ji</rt></ruby> b</p>`,
			want: "x東京とうきょうy and 漢kan字ji b\n"},
		{name: "content-visibility auto off screen",
			html: `<p>top</p><section style="content-visibility:auto;contain-intrinsic-size:auto 500px;margin-top:5000px"><h2>Far</h2><p>far text</p></section>`,
			want: "top\n\n## Far\n\nfar text\n"},
		{name: "content-visibility hidden",
			html: `<p>top</p><div style="content-visibility:hidden"><p>hidden text</p></div><div hidden=until-found><p>found later</p></div><p>end</p>`,
			want: "top\n\nend\n"},
	}, Options{Links: true})
}
