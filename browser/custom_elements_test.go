package browser

import (
	"context"
	"testing"
	"time"
)

// Expected values in these tests are Chrome 160's for the same scripts.

func setContent(t *testing.T, p *Page, src string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
}

// A node moved within its document is removed and inserted: a custom
// element gets disconnectedCallback and connectedCallback. moveBefore keeps
// it connected, with connectedMoveCallback.
func TestCustomElementMoveCallbacks(t *testing.T) {
	_, p := newTestPage(t)
	setContent(t, p, `<!DOCTYPE html><div id=a></div><div id=b></div>`)
	eval(t, p, `window.log = [];
		customElements.define('x-el', class extends HTMLElement {
			connectedCallback() { log.push('connected'); }
			disconnectedCallback() { log.push('disconnected'); }
		});
		customElements.define('x-mover', class extends HTMLElement {
			connectedCallback() { log.push('connected'); }
			disconnectedCallback() { log.push('disconnected'); }
			connectedMoveCallback() { log.push('moved'); }
		}); ''`)
	for _, tc := range []struct{ name, src, want string }{
		{"append moves", `log.length = 0; const el = document.createElement('x-el'); a.append(el); log.push('|'); b.append(el); return log.join(' ')`,
			"connected | disconnected connected"},
		{"insertBefore moves", `log.length = 0; const el = document.createElement('x-el'); a.append(el); log.push('|'); b.insertBefore(el, null); return log.join(' ')`,
			"connected | disconnected connected"},
		{"moveBefore keeps it connected", `log.length = 0; const el = document.createElement('x-mover'); a.append(el); log.push('|'); b.moveBefore(el, null); return log.join(' ')`,
			"connected | moved"},
	} {
		if got := eval(t, p, `(() => { `+tc.src+` })()`); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A customized built-in extends the exact interface of the element it
// extends; an autonomous custom element extends HTMLElement.
func TestCustomElementConstructorInterface(t *testing.T) {
	_, p := newTestPage(t)
	setContent(t, p, `<!DOCTYPE html><body>`)
	eval(t, p, `window.make = f => { try { f(); return 'constructed'; } catch (e) { return e.name + ': ' + e.message; } };
		customElements.define('x-a', class extends HTMLButtonElement {});
		customElements.define('x-b', class extends HTMLDivElement {}, { extends: 'button' });
		customElements.define('x-c', class extends HTMLElement {}, { extends: 'section' });
		customElements.define('x-d', class extends HTMLElement {}, { extends: 'button' });
		customElements.define('x-e', class extends HTMLButtonElement {}, { extends: 'button' }); ''`)
	for _, tc := range []struct{ name, want string }{
		{"x-a", "TypeError: Failed to construct 'HTMLButtonElement': Illegal constructor: autonomous custom elements must extend HTMLElement"},
		{"x-b", "TypeError: Failed to construct 'HTMLDivElement': Illegal constructor: localName does not match the HTML element interface"},
		{"x-c", "constructed"},
		{"x-d", "TypeError: Failed to construct 'HTMLElement': Illegal constructor: localName does not match the HTML element interface"},
		{"x-e", "constructed"},
	} {
		if got := eval(t, p, `make(() => new (customElements.get('`+tc.name+`'))())`); got != tc.want {
			t.Errorf("new %s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	// An upgrade fails the same way: the error is reported and the element
	// stays as it was.
	got := eval(t, p, `(() => {
		const errors = [];
		window.addEventListener('error', e => errors.push(e.message));
		class F extends HTMLElement { constructor() { super(); this.made = true; } }
		customElements.define('x-f', F, { extends: 'button' });
		const host = document.createElement('div');
		host.innerHTML = '<button is=x-f>b</button>';
		document.body.append(host);
		const button = host.firstChild;
		return [errors.length, String(button.made), button instanceof F].join(' ');
	})()`)
	if want := "1 undefined false"; got != want {
		t.Errorf("upgrade: got %q, want %q", got, want)
	}
}

// A moved frame loads again, with a new window; a moved style sheet gets a
// new CSSStyleSheet and keeps applying.
func TestMovedFrameAndStyle(t *testing.T) {
	_, p := newTestPage(t)
	setContent(t, p, `<!DOCTYPE html><div id=a><iframe id=f srcdoc="<p>in frame"></iframe><style id=s>p { color: rgb(1, 2, 3) }</style></div><div id=b></div><p id=p>x</p>`)
	waitFor(t, p, `f.contentDocument.body.textContent`, "in frame")
	eval(t, p, `window.loads = 0; f.addEventListener('load', () => loads++); window.before = f.contentWindow; b.append(f); ''`)
	waitFor(t, p, `loads`, "1")
	if got := eval(t, p, `[before === f.contentWindow, f.contentDocument.body.textContent].join(' ')`); got != "false in frame" {
		t.Errorf("moved frame: got %q, want %q", got, "false in frame")
	}
	got := eval(t, p, `(() => { const sheet = s.sheet; b.append(s); return [sheet === s.sheet, getComputedStyle(p).color, document.styleSheets.length].join(' '); })()`)
	if want := "false rgb(1, 2, 3) 1"; got != want {
		t.Errorf("moved style: got %q, want %q", got, want)
	}
}
