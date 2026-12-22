package browser

import "testing"

// TestHandlerScope: event handler attributes see the properties of their
// element, its form and its document, as in Chrome (which gave the results).
func TestHandlerScope(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!DOCTYPE html><body onclick="0"><script>window.log = []; var remove = 'global'; var title = 'T'; var id = 'global'</script>
		<form id=f name=f><input id=i name=n value=v onclick="log.push(id, value, typeof form, form.name, n.id, getAttribute('name'), title === '', typeof remove, f === form)">
		<button id=b type=button onclick="log.push(id, body.nodeName, this === event.currentTarget, method)"></button>
		<div id=d onclick="log.push(typeof method, typeof n)"></div></form>
		<p id=c onclick="onclick = null; log.push(typeof this.onclick)">x</p>
		<p id=s onclick="var id = 'local'; title = 'set'; log.push(id, this.id, this.title, window.title)">x</p>
		<p id=z onclick="function k() { return id } log.push(k(), (() => id)(), eval('id'), new Function('return id')())">x</p>
		<p id=a onclick="log.push(this.onclick.length, this.onclick.name, arguments.length, new.target)">x</p>
		<svg id=v onclick="log.push(id, namespaceURI.length)"></svg>
		<p id=t onclick="x()">x</p>`)
	for _, tc := range [][2]string{
		{`i.click()`, `i v object f i n true string true`},
		{`b.click()`, `b BODY true get`},
		{`d.click()`, `undefined undefined`},
		{`c.click(); c.click()`, `object`},
		{`s.click()`, `local s set T`},
		{`z.click()`, `z z z global`},
		{`a.click()`, `1 onclick 1 `},
		{`v.dispatchEvent(new Event('click'))`, `v 26`},
		{`document.body.onclick = null; { const x = new Image; x.setAttribute('onclick', 'log.push(complete, typeof body)'); x.click() }`, `true object`},
		{`log.push(t.onclick + '')`, "function onclick(event) {\nx()\n}"},
		{`with (document.createElement('p')) log.push(typeof id, remove, typeof append)`, `string global undefined`},
	} {
		if got := eval(t, p, tc[0]+`; log.splice(0).join(' ')`); got != tc[1] {
			t.Errorf("%s: got %q, want %q", tc[0], got, tc[1])
		}
	}
}
