package browser

import (
	"slices"
	"testing"
	"time"
)

// The same event measured by two frames belongs to the same 100µs tick
// even when their navigation start times are at different offsets in it.
func TestFramePerformanceClock(t *testing.T) {
	base := time.Unix(100, 0)
	for _, start := range []time.Duration{0, 30, 99, 110, 186} {
		c := &Context{docState: &docState{timeOrigin: base.Add(start * time.Microsecond)}}
		for _, at := range []time.Duration{99, 100, 118, 199, 200, 201} {
			stamp := base.Add(at * time.Microsecond)
			want := float64(max(0, at/100-start/100)) / 10
			if got := c.relativeTime(stamp); got != want {
				t.Errorf("origin %dµs, stamp %dµs: got %gms, want %gms", start, at, got, want)
			}
		}
	}
}

// A cross-document navigation from a parser script finishes the running
// script but abandons the rest of the input. Navigating from load still
// fires the first element load. Both cases delay the parent until /next.
func TestFrameNavigationDuringParsing(t *testing.T) {
	for _, tc := range []struct{ name, navigate, want string }{
		{"assign", "location.href='/next'", "complete,/next,parent"},
		{"replace", "location.replace('/next')", "complete,/next,parent"},
		{"fragment", "location.hash='here'", "loading,parsed,DOMContentLoaded,load,/first,parent"},
		{"canceled", "navigation.onnavigate = e => e.preventDefault(); location.href='/next'", "loading,parsed,DOMContentLoaded,load,/first,parent"},
		{"setSrc", "frameElement.src='/next'", "complete,/next,parent"},
		{"stop", "stop()", "complete,parent"},
		{"timer", "setTimeout(() => { parent.log.push(document.readyState); location.href='/next' }, 0)", "loading,parsed,loading,/next,parent"},
		{"interactive", "document.onreadystatechange = () => { if (document.readyState == 'interactive') location.href='/next'; }", "loading,parsed,/next,parent"},
		{"dcl", "document.addEventListener('DOMContentLoaded', () => location.href='/next')", "loading,parsed,DOMContentLoaded,/next,parent"},
		{"dclMicrotask", "document.addEventListener('DOMContentLoaded', () => queueMicrotask(() => location.href='/next'))", "loading,parsed,DOMContentLoaded,/next,parent"},
		{"complete", "document.onreadystatechange = () => { if (document.readyState == 'complete') location.href='/next'; }", "loading,parsed,DOMContentLoaded,/next,parent"},
		{"pageshow", "onpageshow = () => { parent.log.push('pageshow'); location.href='/next'; }", "loading,parsed,DOMContentLoaded,load,/first,pageshow,/next,parent"},
		{"onload", "onload = () => location.href='/next'", "loading,parsed,DOMContentLoaded,load,/first,/next,parent"},
		{"superseded", "document.onreadystatechange = () => location.replace('/next'); location.href='/wrong'", "complete,/next,parent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := &policySite{pages: map[string]string{
				"a.test/": "\n\n" + `<!doctype html><script>
                    window.log = [];
                    onload = () => log.push("parent");
                </script><iframe src="/first" onload="log.push(this.contentWindow.location.pathname)"></iframe>`,
				"a.test/first": "\n\n" + `<!doctype html><script>
                    document.addEventListener("DOMContentLoaded", () => parent.log.push("DOMContentLoaded"));
                    addEventListener("load", () => parent.log.push("load"));
                    ` + tc.navigate + `;
                    parent.log.push(document.readyState);
                </script><script>parent.log.push("parsed")</script>`,
				"a.test/next": "\n\n<!doctype html>next",
			}}
			p, _ := policyPage(t, site, Options{}, "https://a.test/")
			expect(t, p, "log.join(',')", tc.want)
			if site.saw("https://a.test/wrong") {
				t.Error("fetched the superseded navigation")
			}
		})
	}
}

func TestFrameAbortedParser(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/": "\n\n" + `<!doctype html><iframe id=f src="/first"></iframe>`,
		"a.test/first": "\n\n" + `<!doctype html><p>kept</p><script>
			stop(); document.open(); document.write("<p>ignored")
		</script><i>skipped</i>`,
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	expect(t, p, `const doc=f.contentDocument; doc.open(); doc.write("ignored"); doc.close();
		[doc.readyState, doc.querySelector("p").textContent, doc.querySelector("i")].join()`, "complete,kept,")
	eval(t, p, `const fresh=document.body.appendChild(document.createElement("iframe")).contentDocument;
		fresh.open(); fresh.write("<p id=first>unfinished"); fresh.open();
		fresh.write("<p id=second>replacement</p>"); fresh.close()`)
	expect(t, p, `[fresh.readyState, fresh.getElementById("first"), fresh.body.textContent].join()`, "complete,,replacement")
}

func TestFrameFormTargetsLoadingChild(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/": "\n\n" + `<!doctype html><form target=child action=/last></form><iframe name=child src="/first"></iframe>`,
		"a.test/first": "\n\n" + `<!doctype html><script>
			parent.document.forms[0].submit()
			parent.firstState = document.readyState
		</script>`,
		"a.test/last": "\n\n<!doctype html>last",
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	expect(t, p, "firstState", "loading")
	waitEval(t, p, "frames[0].location.pathname", "/last")
	expect(t, p, "history.length", "2")
}

func TestFrameLoadListenerNavigatesAgain(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/": "\n\n" + `<!doctype html><script>
            window.log = [];
            function loaded(frame) {
                const path = frame.contentWindow.location.pathname;
                log.push(path);
                if (path === '/first') frame.src = '/last';
            }
            onload = () => log.push("parent");
        </script><iframe src="/first" onload="loaded(this)"></iframe>`,
		"a.test/first": "\n\n<!doctype html>first",
		"a.test/last":  "\n\n<!doctype html>last",
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	expect(t, p, "log.join(',')", "/first,/last,parent")
	expect(t, p, "history.length", "1")
}

// The initial about:blank can be edited while a navigation is already
// fetching, or its commit task is waiting in the event loop.
func TestFrameCancelPendingNavigation(t *testing.T) {
	for _, tc := range []struct{ name, source, action, want string }{
		{"open", "f.src='/other'", "write()", "/home,parent,written"},
		{"srcdoc", "f.srcdoc='replaced'", "write()", "/home,parent,written"},
		{"javascript", "f.src=\"javascript:'replaced'\"", "write()", "/home,parent,written"},
		{"stop", "f.src='/other'", "f.contentWindow.stop()", "parent,"},
		{"remove", "f.src='/other'", "f.remove()", "parent,"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := &policySite{pages: map[string]string{
				"a.test/home": "\n\n" + `<!doctype html><body><script>
                    window.log = [];
                    onload = () => log.push("parent");
                    const f = document.createElement("iframe");
                    f.onload = () => log.push(f.contentWindow.location.pathname);
                    function write() {
                        const doc = f.contentDocument;
                        doc.open(); doc.write("<p>written"); doc.close();
                    }
                    ` + tc.source + `;
                    document.body.append(f);
                    ` + tc.action + `;
                </script>`,
				"a.test/other": "\n\n<!doctype html>other",
			}}
			p, _ := policyPage(t, site, Options{}, "https://a.test/home#anchor")
			expect(t, p, `[...log, f.contentDocument?.body?.textContent].join()`, tc.want)
			expect(t, p, `history.length`, "1")
			if tc.action == "write()" {
				expect(t, p, `f.contentDocument.URL`, "https://a.test/home")
			}
		})
	}
}

// An iframe redirect does not add a step. The previous step belongs to
// its sibling, even when no script has read either frame's history.
func TestFrameHistoryAcrossSiblings(t *testing.T) {
	const home = "https://a.test/"
	site := &policySite{pages: map[string]string{
		"a.test/":      "\n\n" + `<!doctype html><iframe id=a src="/one"></iframe><iframe id=b></iframe>`,
		"a.test/one":   "\n\n<!doctype html>one",
		"a.test/two":   "\n\n<!doctype html>two",
		"a.test/go":    "\n\n<!doctype html><script>location.assign('/final')</script>",
		"a.test/final": "\n\n<!doctype html>final",
	}}
	p, _ := policyPage(t, site, Options{}, home)
	expect(t, p, "history.length", "1")
	eval(t, p, `a.src = "/two"`)
	waitEval(t, p, `frames[0].location.pathname`, "/two")
	eval(t, p, `b.src = "/go"`)
	waitEval(t, p, `frames[1].location.pathname`, "/final")
	expect(t, p, `[history.length, frames[0].history.length, frames[1].history.length,
        navigation.entries().length, frames[0].navigation.entries().length,frames[1].navigation.entries().length].join()`, "2,2,2,1,2,1")
	expect(t, p, `performance.getEntriesByType("resource").filter(e => e.initiatorType === "iframe")
        .map(e => new URL(e.name).pathname).join()`, "/one,/two,/go")
	eval(t, p, "history.back()")
	waitEval(t, p, "frames[0].location.pathname", "/one")
	if urls, idx := p.HistoryEntries(); idx != 0 || !slices.Equal(urls, []string{home, home}) {
		t.Fatalf("browser history after Back = %q at %d", urls, idx)
	}
	p.GoHistory(1)
	waitEval(t, p, "frames[0].location.pathname", "/two")
	expect(t, p, "frames[1].location.pathname", "/final")
	expect(t, p, `performance.getEntriesByType("resource").filter(e => e.initiatorType === "iframe").length`, "3")
}

func TestFrameHistoryAutomaticState(t *testing.T) {
	const home = "https://a.test/"
	site := &policySite{pages: map[string]string{
		"a.test/":      "\n\n<!doctype html><iframe src=/child></iframe>",
		"a.test/child": "\n\n<!doctype html><script>history.pushState(1,'','#init')</script>",
	}}
	p, _ := policyPage(t, site, Options{}, home)
	expect(t, p, "history.length", "2")
	if urls, i := p.HistoryEntries(); i != 0 || !slices.Equal(urls, []string{home}) {
		t.Fatalf("automatic iframe step in browser controls: %v at %d", urls, i)
	}
	eval(t, p, "history.back()")
	waitEval(t, p, "frames[0].location.hash", "")
	eval(t, p, "history.forward()")
	waitEval(t, p, "frames[0].location.hash", "#init")
	eval(t, p, "frames[0].location.hash='later'")
	p.GoHistory(-1)
	waitEval(t, p, "frames[0].location.hash", "#init")
	p.GoHistory(1)
	waitEval(t, p, "frames[0].location.hash", "#later")
}

func TestJointHistoryStepOrder(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/":      "\n\n<!doctype html><iframe src=/child></iframe><iframe src=/other></iframe>",
		"a.test/child": "\n\nchild",
		"a.test/other": "\n\nother",
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	eval(t, p, `
        history.pushState(1,"","/parent");
        frames[0].history.pushState(2,"","#a");
        frames[1].history.pushState(3,"","#b");
        frames[0].history.replaceState(4,"","#c");
        history.go(-2);
    `)
	const states = `[history.length, history.state, frames[0].history.state, frames[1].history.state].join()`
	waitEval(t, p, states, "4,1,,")
	eval(t, p, "frames[0].history.forward()")
	waitEval(t, p, states, "4,1,4,")
	eval(t, p, `history.pushState(5,"","/later");history.forward()`)
	expect(t, p, states, "4,5,4,")
	expect(t, p, "frames[1].navigation.canGoForward", "false")
	eval(t, p, `for(let i=0;i<60;i++) (i%2 ? frames[0] : window).history.pushState(i,"")`)
	if urls, i := p.HistoryEntries(); len(urls) != maxHistoryEntries || i != maxHistoryEntries-1 {
		t.Fatalf("joint history has %d entries at %d", len(urls), i)
	}
	eval(t, p, "history.go(-50)")
	expect(t, p, states, "50,58,59,")
}

func TestFrameRestoresSrcdocHistory(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/":      "\n\n<!doctype html><iframe id=f src=/start></iframe>",
		"a.test/start": "\n\nstart",
		"a.test/end":   "\n\nend",
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	eval(t, p, `f.srcdoc="<p>first</p>"`)
	waitEval(t, p, "frames[0].location.href", "about:srcdoc")
	eval(t, p, `frames[0].location.hash="anchor"; f.srcdoc="<p>second</p>"`)
	waitEval(t, p, "f.contentDocument.body.textContent", "second")
	expect(t, p, "history.length", "4")
	eval(t, p, "history.back()")
	waitEval(t, p, "frames[0].location.href", "about:srcdoc#anchor")
	expect(t, p, "f.contentDocument.body.textContent", "first")
	policyLoad(t, p, "https://a.test/end")
	expect(t, p, "history.length", "4")
	p.GoHistory(-1)
	waitEval(t, p, `document.querySelector('iframe')?.contentDocument?.body?.textContent`, "first")
	expect(t, p, "frames[0].location.href", "about:srcdoc#anchor")
	expect(t, p, "frames[0].navigation.canGoForward", "false")
}

func TestFrameQueuedHistoryTraversal(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/":      "\n\n<!doctype html><iframe id=f src=/frame></iframe>",
		"a.test/frame": "\n\nframe",
		"a.test/other": "\n\nother",
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	expect(t, p, `
        const child = f.contentWindow, events = [];
        child.onpopstate = e => events.push(e.state);
        for (const s of [1,2,3]) child.history.pushState(s, "", "/"+s);
        history.go(-2);
        child.history.forward();
        child.location.pathname
    `, "/3")
	waitEval(t, p, "events.join()", "1,2")
	expect(t, p, `
        child.history.back();
        child.history.pushState(4, "", "/4");
        child.location.pathname
    `, "/4")
	waitEval(t, p, "child.location.pathname", "/1")
	eval(t, p, `f.src="/other"; history.forward()`)
	waitEval(t, p, "events.join()", "1,2,1,2")
	if err := p.WaitIdle(t.Context(), 30*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	expect(t, p, "f.contentWindow.location.pathname", "/2")
}

func TestFrameHistoryImageData(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/":      "\n\n<!doctype html><iframe src=/frame></iframe>",
		"a.test/frame": "\n\nframe",
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	expect(t, p, `
        const pixels = new ImageData(2, 3, {colorSpace: "display-p3"});
        pixels.data[5] = 47;
        const original = {a:pixels, b:pixels};
        original.loop = original;
        frames[0].history.pushState(original, "");
        pixels.data[5] = 99;
        frames[0].eval('const copy=history.state; [copy===copy.loop, copy.a===copy.b, copy.a instanceof ImageData, copy.a.width, copy.a.height, copy.a.colorSpace, copy.a.data[5]].join()')
    `, "true,true,true,2,3,display-p3,47")
}

// A denied traversal must not become the starting point for the
// following, allowed traversal in the same tree.
func TestFrameBlockedTraversal(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/": "\n\n" + `<!doctype html><iframe src=/frame sandbox="allow-scripts"></iframe>`,
		"a.test/frame": "\n\n" + `<!doctype html><script>
            onmessage = () => { history.back(); parent.postMessage("done", "*"); };
        </script>`,
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	eval(t, p, `
        for (let i=0; i<3; ++i) history.pushState(i,"");
        onmessage = () => history.go(-2);
        frames[0].postMessage("back","*");
    `)
	waitEval(t, p, "history.state", "0")
}
