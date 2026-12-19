package engine

import (
	_ "embed"
	"encoding/base64"
	"strings"
)

// hoverJS returns the cursor to show over an element and the link under
// it, on two lines.
const hoverJS = `function () {
	let cursor = getComputedStyle(this).cursor;
	const a = this.closest('a[href], area[href]');
	if (!cursor || cursor === 'auto') {
		cursor = 'default';
		if (a) cursor = 'pointer';
		else if (this.isContentEditable || this.closest('textarea') ||
			(this.localName === 'input' && !/^(button|submit|reset|checkbox|radio|image|range|color|file|hidden)$/.test(this.type))) cursor = 'text';
	}
	return cursor + '\n' + (a ? a.href : '');
}`

// scrollKeyJS scrolls the page for a key when no element has the focus,
// and reports whether it did.
const scrollKeyJS = `function (key, shift) {
	const active = document.activeElement;
	if (active && active !== document.body && active !== document.documentElement) return false;
	const page = innerHeight * 0.875;
	switch (key) {
	case 'ArrowDown': scrollBy(0, 40); break;
	case 'ArrowUp': scrollBy(0, -40); break;
	case 'PageDown': scrollBy(0, page); break;
	case 'PageUp': scrollBy(0, -page); break;
	case ' ': scrollBy(0, shift ? -page : page); break;
	case 'Home': scrollTo(0, 0); break;
	case 'End': scrollTo(0, document.documentElement.scrollHeight); break;
	default: return false;
	}
	return true;
}`

// selectionJS returns the selected text: of the focused field, or of the
// page.
const selectionJS = `function () {
	const a = document.activeElement;
	if (a && (a.localName === 'textarea' || a.localName === 'input') && typeof a.selectionStart === 'number') {
		return a.value.slice(a.selectionStart, a.selectionEnd);
	}
	return String(getSelection());
}`

// selectAllJS selects the text of the focused field, or of the page.
const selectAllJS = `function () {
	const a = document.activeElement;
	if (a && (a.localName === 'textarea' || a.localName === 'input') && a.select) {
		a.select();
		return;
	}
	if (a && a.isContentEditable) {
		getSelection().selectAllChildren(a);
		return;
	}
	getSelection().selectAllChildren(document.body);
}`

// Use the same compact portrait for the app icon and the start tab.
//
//go:embed mascot.svg
var mascotSVG []byte

//go:embed standing.svg
var standingSVG []byte

func svgURL(data []byte) string {
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(data)
}

var startURL = dataURL(strings.NewReplacer(
	"{{mascot}}", svgURL(mascotSVG),
	"{{standing}}", svgURL(standingSVG),
).Replace(startPage))

const startPage = `<!doctype html>
<html>
<head>
<meta charset="utf-8">
<title>Scout</title>
<link rel="icon" type="image/svg+xml" href="{{mascot}}">
<style>
  body { margin: 0; font: 16px/1.5 -apple-system, "Helvetica Neue", Helvetica, Arial, sans-serif; color: #1d1d1f; background: #fbf4e8; }
  main { max-width: 600px; margin: 0 auto; padding: 64px 24px; }
  header { display: flex; align-items: center; justify-content: center; gap: 16px; margin-bottom: 24px; }
  header img { height: 174px; }
  h1 { margin: 0; font-size: 64px; line-height: 1.1; letter-spacing: -2.5px; color: #291b13; }
  p { margin: 4px 0 0; color: #6e6e73; }
  @media (max-height: 560px) {
    main { padding: 16px 24px; }
    header { margin-bottom: 16px; }
    header img { height: 112px; }
    h1 { font-size: 46px; }
  }
  form { display: flex; gap: 8px; margin-bottom: 40px; }
  input { flex: 1; font: inherit; padding: 10px 14px; border: 1px solid #d2d2d7; border-radius: 10px; background: #fff; }
  button { font: inherit; padding: 10px 18px; border: 0; border-radius: 10px; background: #427235; color: #fff; }
  ul { list-style: none; margin: 0; padding: 0; display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
  li a { display: block; padding: 14px 16px; border-radius: 12px; background: #fff; box-shadow: 0 1px 3px rgba(0,0,0,.08); color: #1d1d1f; text-decoration: none; }
  li a span { display: block; color: #6e6e73; font-size: 13px; }
</style>
</head>
<body>
<main>
  <header>
    <img src="{{standing}}" alt="">
    <div>
      <h1>Scout</h1>
      <p>A browser engine in pure Go.</p>
    </div>
  </header>
  <form action="https://html.duckduckgo.com/html/">
    <input name="q" placeholder="Search DuckDuckGo">
    <button>Search</button>
  </form>
  <ul>
    <li><a href="https://en.wikipedia.org/wiki/Giant_panda">Wikipedia<span>Giant panda</span></a></li>
    <li><a href="https://news.ycombinator.com">Hacker News<span>news.ycombinator.com</span></a></li>
    <li><a href="https://go.dev">The Go language<span>go.dev</span></a></li>
    <li><a href="https://example.com">Example Domain<span>example.com</span></a></li>
  </ul>
</main>
</body>
</html>
`

const errorPage = `<!doctype html>
<html>
<head>
<meta charset="utf-8">
<title>Can't open the page</title>
<style>
  body { margin: 0; font: 16px/1.5 -apple-system, "Helvetica Neue", Helvetica, Arial, sans-serif; color: #1d1d1f; }
  main { max-width: 560px; margin: 0 auto; padding: 96px 24px; }
  h1 { font-size: 24px; margin: 0 0 8px; }
  p { margin: 0 0 8px; color: #6e6e73; overflow-wrap: anywhere; }
</style>
</head>
<body>
<main>
  <h1>Can't open the page</h1>
  <p>{{url}}</p>
  <p>{{error}}</p>
</main>
</body>
</html>
`
