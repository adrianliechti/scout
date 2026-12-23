package browser

import (
	"strings"
	"testing"
)

// TestBrokenImageChanges compares the sizes of an img whose source and
// attributes change, among images that load and ones that don't, with
// Chrome's.
func TestBrokenImageChanges(t *testing.T) {
	const script = `(async () => {
  const c = document.createElement('canvas'); c.width = 40; c.height = 30; const good = c.toDataURL(), bad = 'data:image/png;base64,AAAA', o = [];
  const i = document.getElementById('i'), d = i.parentNode, say = (k) => { const r = i.getBoundingClientRect(); o.push(k + ' ' + [r.width, r.height].map((v) => Math.round(v * 100) / 100) + ' ' + i.width + 'x' + i.height + ' ' + d.offsetHeight + ' ' + i.complete); };
  const load = (src) => new Promise((ok) => { i.onload = () => ok('load'); i.onerror = () => ok('error'); i.src = src; say('  set'); });
  say('none');
  say(await load(good)); say(await load(bad)); i.title = 'Title'; say('title'); i.width = 60; say('width'); i.height = 50; say('height');
  say(await load(good)); say(await load(bad)); i.alt = ''; say('no alt'); i.removeAttribute('width'); say('no width'); i.removeAttribute('height'); say('no height');
  i.style.display = 'block'; say('block'); i.alt = 'Two words'; say('alt'); say(await load(good)); i.style.display = ''; say('inline');
  i.removeAttribute('src'); say('no src'); i.removeAttribute('alt'); i.removeAttribute('title'); say('nothing'); i.width = 30; i.height = 20; say('sized'); i.src = ''; say('empty'); await new Promise((r) => setTimeout(r, 30)); say('empty later');
  say(await load(good)); i.style.width = '100px'; say('styled'); say(await load(bad)); i.style.width = ''; say('unstyled');
  return o.join('\n');
})()`
	const want = `none 0,0 0x0 24 true
  set 0,0 0x0 24 false
load 40,30 40x30 37 true
  set 40,30 40x30 37 false
error 16,16 16x16 24 true
title 45.64,24 46x24 24 true
width 45.64,24 46x24 24 true
height 60,50 60x50 57 true
  set 60,50 60x50 57 true
load 60,50 60x50 57 true
  set 60,50 60x50 57 false
error 60,50 60x50 57 true
no alt 60,50 60x50 57 true
no width 0,0 0x0 24 true
no height 0,0 0x0 24 true
block 1264,0 1264x0 48 true
alt 1264,24 1264x24 72 true
  set 40,30 40x30 78 true
load 40,30 40x30 78 true
inline 40,30 40x30 37 true
no src 92.47,24 92x24 24 true
nothing 0,0 0x0 24 true
sized 30,20 30x20 27 true
empty 30,20 30x20 27 true
empty later 30,20 30x20 27 true
  set 30,20 30x20 27 true
load 30,20 30x20 27 true
styled 100,20 100x20 27 true
  set 100,20 100x20 27 false
error 100,20 100x20 27 true
unstyled 30,20 30x20 27 true`
	_, p := newTestPage(t)
	setContent(t, p, `<!DOCTYPE html><body style="margin:8px;font:16px/24px Arial"><div id=d>x<img id=i>y</div>`)
	p.SetViewport(1280, 720)
	got := strings.Split(evalAsync(t, p, "window.R = await "+script+"; R"), "\n")
	for i, w := range strings.Split(want, "\n") {
		if i >= len(got) || got[i] != w {
			t.Errorf("line %d: got %q, want %q", i+1, got[min(i, len(got)-1)], w)
		}
	}
}
