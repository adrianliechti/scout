package browser

import "testing"

func TestFrameLazySource(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/": "\n\n" + `<!doctype html><base href="/first/"><script>
			const log=[];
			onload=()=>log.push('parent');
		</script><div style="height:20000px"></div>
		<iframe id=f loading=LaZy src=old onload="log.push(this.contentWindow.location.pathname)"></iframe>
		<script>f.src='current'; document.querySelector('base').href='/changed/'</script>`,
		"a.test/first/current": "\n\n<!doctype html>loaded",
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	expect(t, p, "log.join()", "parent")
	expect(t, p, "f.contentWindow.location.href", "about:blank")
	if site.saw("https://a.test/first/current") {
		t.Fatal("requested a distant frame before scrolling")
	}
	eval(t, p, "f.scrollIntoView()")
	waitEval(t, p, "log.join()", "parent,/first/current")
	if site.saw("https://a.test/first/old") || site.saw("https://a.test/changed/current") {
		t.Fatal("loaded a superseded or re-resolved source")
	}
}

func TestFrameLazyToEager(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/": "\n\n" + `<!doctype html>
			<iframe hidden loading=lazy id=f src="/a"></iframe>
			<iframe hidden loading=lazy id=g srcdoc="inner"></iframe>
			<iframe hidden loading=lazy id=h src="/removed"></iframe>`,
		"a.test/a": "\n\n<!doctype html>outer",
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	expect(t, p, "[f.contentDocument.URL,g.contentDocument.URL].join()", "about:blank,about:blank")
	eval(t, p, `f.loading='eager';g.removeAttribute('loading');h.remove();h.loading='eager'`)
	waitEval(t, p, "[f.contentDocument.body?.textContent,g.contentDocument.body?.textContent].join()", "outer,inner")
	if site.saw("https://a.test/removed") {
		t.Fatal("requested a detached frame")
	}
}

func TestFrameLazyRepeat(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/": "\n\n" + `<!doctype html><script>
			const log=[];
			onmessage=e=>log.push(e.data);
		</script><div style="overflow:auto;height:120px" id=box>
			<div style="height:16000px"></div>
			<iframe id=f loading=lazy src="/one" onload="log.push(this.contentWindow.location.pathname)"></iframe>
		</div>`,
		"a.test/one": "\n\n" + `<!doctype html><script>onbeforeunload=()=>{parent.postMessage("leaving","*")}</script>`,
		"a.test/two": "\n\n<!doctype html>two",
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	expect(t, p, "log.join()", "")
	eval(t, p, "box.scrollTop=16000")
	waitEval(t, p, "log.join()", "/one")
	eval(t, p, `box.scrollTop=0; f.src='/two'`)
	if got := evalWait(t, p, `new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(()=>r(log.join()))))`); got != "/one" {
		t.Fatalf("second frame loaded too soon: %s", got)
	}
	eval(t, p, "box.scrollTop=16000")
	waitEval(t, p, "log.join()", "/one,leaving,/two")
}

func TestFrameInitialScriptLoad(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><script>
		window.log=[];
		onload=()=>log.push("parent")
	</script><iframe id=f src="javascript:void(parent.log.push('script'))" onload="log.push('child')"></iframe>`)
	expect(t, p, "log.join()", "script,child,parent")
	eval(t, p, `f.src="javascript:void(parent.log.push('again'))"`)
	waitEval(t, p, "log.join()", "script,child,parent,again")
}

func TestFrameFormEmptyQuery(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/": "\n\n" + `<!doctype html>
			<iframe name=target id=f hidden loading=lazy src="/deferred"></iframe>
			<form action="/result?obsolete" target=target></form>`,
		"a.test/result?": "\n\n<!doctype html>result",
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	eval(t, p, "document.forms[0].submit();f.hidden=false")
	waitEval(t, p, "f.contentDocument?.URL", "https://a.test/result?")
	if site.saw("https://a.test/deferred") {
		t.Fatal("the deferred source survived a new navigation")
	}
}
