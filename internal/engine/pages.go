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

// contextMenuJS describes the right-clicked element for its context menu
// (ContextMenu, as JSON). A password's text is neither shown nor copied.
const contextMenuJS = `function () {
	const el = this.nodeType === 1 ? this : this.parentElement;
	if (!el) return '{}';
	const a = el.closest('a[href], area[href]');
	const img = el.closest('img');
	const field = el.closest('textarea, input');
	const text = field && (field.localName === 'textarea' ||
		!/^(button|submit|reset|checkbox|radio|image|range|color|file|hidden)$/.test(field.type));
	let selection = '';
	if (text) {
		if (field.type !== 'password' && typeof field.selectionStart === 'number')
			selection = field.value.slice(field.selectionStart, field.selectionEnd);
	} else {
		selection = String(getSelection());
	}
	return JSON.stringify({
		Link: a ? a.href : '',
		Image: img ? img.currentSrc || img.src : '',
		Selection: selection.trim() ? selection : '',
		Editable: !!(el.isContentEditable || (text && !field.readOnly && !field.disabled)),
	});
}`

// captureJS describes the document for a picture of all of it (Tab.Capture,
// as JSON): its size and its links, in CSS px of the document from where
// the picture starts (left: the leftmost content of a right-to-left page).
// Links in fixed content are where the picture paints it, scrolled to the
// top; a link to a part of the page has its Target there.
const captureJS = `function () {
	const de = document.documentElement;
	const rtl = getComputedStyle(de).direction === 'rtl';
	const left = rtl ? Math.min(0, de.clientWidth - de.scrollWidth) : 0;
	const fixedness = new Map();
	const fixed = (el) => {
		if (!el || el === de) return false;
		let f = fixedness.get(el);
		if (f === undefined) {
			f = getComputedStyle(el).position === 'fixed' || fixed(el.parentElement);
			fixedness.set(el, f);
		}
		return f;
	};
	const top = (el) => el.getBoundingClientRect().top + (fixed(el) ? 0 : scrollY);
	const page = location.href.split('#')[0];
	const links = [];
	for (const a of document.querySelectorAll('a[href]')) {
		if (links.length >= 4000) break;
		const href = a.href;
		let target = -1;
		const hash = href.indexOf('#');
		if (hash >= 0 && href.slice(0, hash) === page) {
			let id = href.slice(hash + 1);
			try { id = decodeURIComponent(id); } catch {}
			const el = id && (document.getElementById(id) || document.getElementsByName(id)[0]);
			if (!id || id.toLowerCase() === 'top') target = 0;
			else if (el) target = Math.max(0, top(el));
		}
		if (target < 0 && !/^(https?|mailto|tel|ftp|file):/i.test(href)) continue;
		const x = fixed(a) ? 0 : scrollX, y = fixed(a) ? 0 : scrollY;
		for (const r of a.getClientRects()) {
			if (r.width >= 1 && r.height >= 1)
				links.push({ X: r.left + x - left, Y: r.top + y, W: r.width, H: r.height, URL: href, Target: target });
		}
	}
	const body = document.body;
	return JSON.stringify({
		Width: Math.max(de.scrollWidth, innerWidth),
		Height: Math.max(de.scrollHeight, body ? body.scrollHeight : 0, innerHeight),
		Title: document.title,
		Links: links,
	});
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

// (its search form is for a provider, see Tab.startPage)
var startPageHTML = strings.NewReplacer(
	"{{mascot}}", svgURL(mascotSVG),
	"{{standing}}", svgURL(standingSVG),
).Replace(startTemplate)

const startTemplate = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="color-scheme" content="light dark">
<title>Scout</title>
<link rel="icon" type="image/svg+xml" href="{{mascot}}">
<style>
  body { margin: 0; background: #faf9f6; color: #252622; font: 16px -apple-system, "Helvetica Neue", Arial, sans-serif; }
  main { min-height: 100vh; display: flex; flex-direction: column; align-items: center; justify-content: center; }
  img { height: 156px; margin-bottom: 24px; }
  form { display: flex; align-items: center; width: calc(100% - 40px); max-width: 480px; margin: 0 0 8vh;
    background: #fff; border: 1px solid #deded8; border-radius: 26px; box-shadow: 0 2px 6px rgba(30,25,15,.05); }
  form:focus-within { border-color: #57804a; box-shadow: 0 0 0 3px rgba(101,148,84,.2); }
  input, button { background: transparent; border: 0; font: inherit; color: inherit; }
  input { flex: 1; min-width: 0; padding: 0 0 0 20px; height: 48px; outline: none; }
  input::placeholder { color: #6c706c; }
  button { display: flex; justify-content: center; align-items: center; width: 40px; height: 40px; padding: 0;
    margin-right: 5px; border-radius: 50%; color: #596258; cursor: pointer; }
  button:hover { background: #eff1ec; }
  @media (prefers-color-scheme: dark) {
    body { background: #1a1c20; color: #f0f1f2; }
    form { background: #292c31; border-color: #41464e; box-shadow: none; }
    form:focus-within { border-color: #95bb81; }
    input::placeholder, button { color: #b4bac1; }
    button:hover { background: #3b3f45; }
  }
  @media (max-height: 420px) {
    img { height: 100px; margin-bottom: 16px; }
    form { margin-bottom: 0; }
  }
  @media (max-height: 200px) { img { display: none; } }
</style>
</head>
<body>
<main>
  <img src="{{standing}}" alt="">
  <form role="search" action="{{action}}">
    <input name="q" aria-label="Search {{search}}" placeholder="Search {{search}}">
    <button type="submit" aria-label="Search">
      <svg aria-hidden="true" width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round">
        <circle cx="10.5" cy="10.5" r="7.5"/><path d="m16 16 5 5"/>
      </svg>
    </button>
  </form>
</main>
</body>
</html>
`

// historyURL is the tab's page while the window shows the History page in
// its place: blank, with the History page's title and icon.
var historyURL = dataURL(strings.ReplaceAll(historyPage, "{{icon}}", svgURL([]byte(historyIcon))))

const historyIcon = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="#5f6670" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/><path d="M12 7v5l3 2"/></svg>`

const historyPage = `<!doctype html>
<html>
<head>
<meta charset="utf-8">
<meta name="color-scheme" content="light dark">
<title>History</title>
<link rel="icon" type="image/svg+xml" href="{{icon}}">
</head>
<body></body>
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

const certificatePage = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="color-scheme" content="light dark">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<title>Certificate warning</title>
<style>
  body { margin: 0; background: #faf9f6; color: #252622; font: 16px/1.5 -apple-system, "Helvetica Neue", Arial, sans-serif; }
  main { max-width: 540px; margin: 0 auto; padding: 12vh 24px 32px; overflow-wrap: anywhere; }
  svg { color: #ad510b; }
  h1 { font-size: 25px; margin: 12px 0; line-height: 1.25; }
  p { margin: 0 0 12px; }
  details { font-size: 14px; color: #585c62; }
  summary { cursor: pointer; font-weight: 600; padding: 4px 0; }
  details p { margin: 8px 0; }
  code { font-size: 13px; }
  div { display: flex; flex-wrap: wrap; gap: 10px; margin-top: 24px; }
  button { font: 600 14px -apple-system, "Helvetica Neue", Arial, sans-serif; color: inherit; background: transparent;
    border: 1px solid #bbbdbe; padding: 10px 16px; border-radius: 8px; cursor: pointer; }
  button:hover { background: #ebebea; }
  #leave { color: white; background: #1868c8; border-color: #1868c8; }
  #leave:hover { background: #1055aa; }
  button:focus-visible, summary:focus-visible { outline: 2px solid #4389dc; outline-offset: 3px; }
  @media (max-width: 420px) {
    main { padding-top: 7vh; }
    button { box-sizing: border-box; width: 100%; min-height: 44px; }
  }
  @media (prefers-color-scheme: dark) {
    body { background: #1a1c20; color: #f0f1f2; }
    svg { color: #ffb569; }
    details { color: #b4bac1; }
    button { border-color: #606770; }
    button:hover { background: #333840; }
  }
</style>
</head>
<body>
<main>
  <svg aria-hidden="true" width="40" height="40" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
    <path d="M12 2 3.5 5v6c0 5.5 4.5 9.5 8.5 11 4-1.5 8.5-5.5 8.5-11V5L12 2Z"/><path d="M12 7v5m0 4h.01"/>
  </svg>
  <h1>Can’t verify this site’s identity</h1>
  <p>Scout couldn’t verify the certificate for <strong>{{host}}</strong>. Someone could be impersonating this site and reading what you send.</p>
  <p>Only continue if you trust this certificate. Scout will accept it for this address until you quit.</p>
  <details>
    <summary>Certificate details</summary>
    <p>{{url}}</p>
    <p>{{error}}</p>
    <p>SHA-256 fingerprint<br><code>{{fingerprint}}</code></p>
  </details>
  <div>
    <button id="leave" type="button">Go back</button>
    <button id="accept" type="button">Accept until Scout quits</button>
  </div>
</main>
</body>
</html>
`

const certificateButtonsJS = `function (accept, url, back, start, exit) {
	const leave = document.getElementById('leave');
	if (!back && !exit) leave.textContent = 'Go to start page';
	leave.onclick = () => back ? history.back() : exit ? exit() : location.replace(start);
	document.getElementById('accept').addEventListener('click', e => {
		if (e.isTrusted && accept()) location.replace(url);
	});
}`
