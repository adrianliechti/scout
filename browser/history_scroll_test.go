package browser

import "testing"

func TestFrameHistoryScrollOrder(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/": "\n\n" + `<!doctype html><iframe src="/frame" width=320 height=200></iframe>`,
		"a.test/frame": "\n\n" + `<!doctype html><style>
			body {margin:0;height:1400px}
			#target {position:absolute;top:1300px}
		</style><a id=go href="#target">go</a><div id=target>target</div>`,
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	eval(t, p, `const w=frames[0], log=[];
		for (const type of ['popstate','hashchange']) {
			w.addEventListener(type, () => log.push([type,w.scrollY,w.history.scrollRestoration].join()));
		}
		w.scrollTo(0,210);
		w.document.getElementById('go').click()`)
	waitEval(t, p, "log.join('|')", "popstate,210,auto|hashchange,1200,auto")
	eval(t, p, `log.length=0; w.history.scrollRestoration='manual'; w.scrollTo(0,440); history.back()`)
	waitEval(t, p, "log.join('|')", "popstate,440,auto|hashchange,210,auto")
	eval(t, p, `log.length=0; w.history.forward()`)
	waitEval(t, p, "log.join('|')", "popstate,210,manual|hashchange,210,manual")
}

func TestHistoryScrollDuringPopstate(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/": "\n\n" + `<!doctype html><body style="margin:0;height:4000px">`,
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	eval(t, p, `scrollTo(0,210);
		history.pushState(null, '', '#two');
		scrollTo(0,440);
		let result;
		onpopstate=()=>{
			history.replaceState(null, '', '#changed');
			history.scrollRestoration='manual';
		};
		onhashchange=()=>result=[location.hash,scrollY,history.scrollRestoration].join();
		history.back()`)
	waitEval(t, p, "result", "#changed,210,manual")
}

func TestFrameHistoryScrollAcrossDocuments(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/": "\n\n" + `<!doctype html><iframe id=f src="/frame#target" width=320 height=200></iframe>`,
		"a.test/frame": "\n\n" + `<!doctype html><body style="margin:0;height:1400px">
			<div id=target style="position:absolute;top:1000px">target</div>`,
		"a.test/away": "\n\n<!doctype html>away",
	}}
	for _, mode := range []string{"auto", "manual"} {
		t.Run(mode, func(t *testing.T) {
			p, _ := policyPage(t, site, Options{}, "https://a.test/")
			expect(t, p, "frames[0].scrollY", "1000")
			eval(t, p, `frames[0].history.scrollRestoration='`+mode+`'; frames[0].scrollTo(0,210); f.src="/away"`)
			waitEval(t, p, "frames[0].location.pathname", "/away")
			expect(t, p, "frames[0].history.scrollRestoration", "auto")
			eval(t, p, "history.back()")
			waitEval(t, p, `[frames[0].location.pathname,f.contentDocument?.readyState].join()`, "/frame,complete")
			expect(t, p, "frames[0].history.scrollRestoration", mode)
			if mode == "manual" {
				expect(t, p, "frames[0].scrollY", "0")
			} else {
				expect(t, p, "frames[0].scrollY", "210")
			}
		})
	}
}

func TestFrameReloadScroll(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/":      "\n\n" + `<!doctype html><iframe id=f src="/frame" width=320 height=200></iframe>`,
		"a.test/frame": "\n\n" + `<!doctype html><body style="margin:0;height:1400px">`,
	}}
	p, _ := policyPage(t, site, Options{}, "https://a.test/")
	eval(t, p, `let offsets=[]; f.onload=()=>offsets.push(frames[0].scrollY);
		frames[0].scrollTo(0,330); frames[0].location.reload()`)
	waitEval(t, p, "offsets.join()", "330")
	eval(t, p, `frames[0].history.scrollRestoration='manual';frames[0].location.reload()`)
	waitEval(t, p, "offsets.join()", "330,0")
}

func TestInterceptedHistoryScroll(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/": "\n\n" + `<!doctype html><body style="margin:0;height:4000px">`,
	}}
	for _, tc := range []struct{ name, mode, handler, want string }{
		{"automatic", "after-transition", "", "440,210"},
		{"manual", "manual", "", "440,440"},
		{"explicit", "manual", "e.scroll()", "440,210"},
		{"rejected", "after-transition", "throw Error()", "440,440"},
		{"handler scrolled", "after-transition", "scrollTo(0,330)", "440,330"},
		{"handler returned", "after-transition", "scrollTo(0,330);scrollTo(0,440)", "440,440"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _ := policyPage(t, site, Options{}, "https://a.test/")
			got := evalWait(t, p, `(async () => {
				scrollTo(0,210);
				history.pushState(null,'','#next');
				scrollTo(0,440);
				let before;
				navigation.onnavigate = e => e.intercept({scroll:'`+tc.mode+`', handler() {
					before=scrollY;
					`+tc.handler+`
				}});
				await navigation.back().finished.catch(()=>{});
				return [before,scrollY].join();
			})()`)
			if got != tc.want {
				t.Errorf("scroll before and after transition: got %s, want %s", got, tc.want)
			}
		})
	}
}
