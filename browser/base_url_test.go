package browser

import "testing"

// The document's base URL follows each change of the DOM that can change
// it, and no other makes it be looked for again.
func TestBaseURLFollowsChanges(t *testing.T) {
	_, p := newTestPage(t)
	got := eval(t, p, `(() => {
		document.write('<!DOCTYPE html><body><a id=a href=x>x</a><div id=d></div>');
		const out = [], look = () => out.push(a.href), a = document.getElementById('a'), d = document.getElementById('d');
		const base = (href) => { const b = document.createElement('base'); b.href = href; return b; };
		look();
		const one = base('https://one.test/');
		document.body.append(one); look();
		one.href = 'https://two.test/'; look();
		d.innerHTML = '<p><base href="https://three.test/"></p>'; look();
		d.firstChild.append('text'); look();
		d.firstChild.remove(); look();
		one.removeAttribute('href'); look();
		const f = document.createDocumentFragment();
		f.append('text', base('https://four.test/'));
		document.head.append(f); look();
		document.head.textContent = ''; look();
		return out.join(' ');
	})()`)
	if want := "x https://one.test/x https://two.test/x https://three.test/x https://three.test/x https://two.test/x x https://four.test/x x"; got != want {
		t.Errorf("links resolve to\n%s, want\n%s", got, want)
	}
	n := 0
	_ = p.Do(func(c *Context) {
		c.baseURL()
		for range 3 {
			_, _ = c.Evaluate(`document.body.append(document.createElement('p')); document.body.lastChild.textContent = 'x'`)
			if c.baseCacheVer != c.treeVersion {
				n++
			}
		}
	})
	if n != 0 {
		t.Errorf("%d insertions had the base URL looked for again", n)
	}
}

func BenchmarkDocumentURLCache(b *testing.B) {
	br := New(Options{})
	defer br.Close()
	p := br.NewPage()
	if err := p.SetContent(b.Context(), `<base href="https://example.test/assets/dir/"><body>`); err != nil {
		b.Fatal(err)
	}
	if err := p.Do(func(c *Context) {
		b.ReportAllocs()
		for b.Loop() {
			if c.urlCacheFor().baseText != "https://example.test/assets/dir/" {
				b.Error("wrong base")
				break
			}
		}
	}); err != nil {
		b.Fatal(err)
	}
}
