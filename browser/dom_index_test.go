package browser

import (
	"context"
	"strconv"
	"testing"
	"time"
)

func TestDOMIndex(t *testing.T) {
	for _, k := range []string{"", "00", "03", "1.0", "-1", "+1", "-0", " 0", "2 ", "1e2", "4294967295", "11111111111111111111111111111", "3/", "getPropertyValue"} {
		if _, ok := domIndex(k); ok {
			t.Errorf("treated %q as an index", k)
		}
	}
	for _, k := range []string{"0", "1", "10", "2147483647", "4294967294"} {
		if _, err := strconv.Atoi(k); err != nil {
			continue // not representable by a Go int
		}
		if i, ok := domIndex(k); !ok || strconv.Itoa(i) != k {
			t.Errorf("domIndex(%q) = %d, %v", k, i, ok)
		}
	}
}

func TestDOMNamedAndIndexedProperties(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><form><input name="03"><input name="-1"><input name="4294967295"></form>`); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{
		`Array.from(document.forms[0].elements).every((el,i) => document.forms[0].elements[el.name] === document.forms[0].elements[i])`,
		`(() => {
			const el = document.forms[0], s = el.style, c = getComputedStyle(el)
			s.backgroundColor = 'red'
			s.cssFloat = 'left'
			s['03'] = undefined
			c.note = 'own'
			const other = getComputedStyle(el)
			const ok = c !== other && c.note === 'own' && !('note' in other) &&
				s[0] === 'background-color' && s['background-color'] === 'red' &&
				('03' in s) && s['03'] === undefined && s.cssFloat === 'left' &&
				c.getPropertyValue('background-color') === 'rgb(255, 0, 0)'
			delete s['03']
			delete c.note
			s.backgroundColor = 'blue'
			return ok && !('03' in s) && !('note' in c) && c.backgroundColor === 'rgb(0, 0, 255)'
		})()`,
		`(() => {
			try { CSSStyleDeclaration.prototype.getPropertyValue.call({},'color') }
			catch (e) { return e instanceof TypeError }
			return false
		})()`,
	} {
		if got := eval(t, p, src); got != "true" {
			t.Errorf("%s = %s", src, got)
		}
	}
}

func TestCSSJSPropertyNames(t *testing.T) {
	for k, want := range map[string]string{
		"cssFloat": "float", "marginTop": "margin-top", "margin-top": "margin-top",
		"webkitTransform": "-webkit-transform", "WebkitTransform": "-webkit-transform",
		"--variable": "", "getPropertyValue": "", "Color": "", "margin-Top": "", " color": "",
	} {
		if name, ok := cssJSPropName(k); ok != (want != "") || name != want {
			t.Errorf("cssJSPropName(%q) = %q, %v; want %q", k, name, ok, want)
		}
	}
}
