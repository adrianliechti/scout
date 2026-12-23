package browser

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Exercise real page event dispatch without sending a consent choice to
// a real website. A site's own listener records what Scout clicked.
func TestCookiePrompts(t *testing.T) {
	for _, tc := range []struct {
		name, markup, script, want string
		off                        bool
	}{
		{"disabled", `<div id=cookie-banner><button>Accept all</button></div>`, "", "", true},
		{"reject", `<div id=onetrust-banner-sdk><button>Accept all</button><button>Reject all</button></div>`, "", "Reject all", false},
		{"necessary", `<div class=cookie-notice><button>Alle akzeptieren</button><button>Nur notwendige Cookies</button></div>`, "", "Nur notwendige Cookies", false},
		{"accept-only", `<div role=dialog>Would you like cookies?<button>Accept all cookies</button></div>`, "", "Accept all cookies", false},
		{"unrelated", `<section role=dialog>Incoming changes<button>Accept all</button></section><button>Reject all</button>`, "", "", false},
		{"hidden", `<div class=cookie-banner hidden><button>Accept all</button></div><div class=cookie-notice><button disabled>Reject all</button><button style="visibility:hidden">Accept all</button></div>`, "", "", false},
		{"form", `<form id=cookie-consent><button>Accept all</button></form>`, "", "", false},
		{"ambiguous", `<div id=cookie-banner><button>OK</button><button>Save</button><button>Accept all changes</button></div>`, "", "", false},
		{"known accept", `<div id=onetrust-banner-sdk><button id=onetrust-pc-btn-handler>Einstellungen</button><button id=onetrust-accept-btn-handler>Akzeptieren</button></div>`, "", "Akzeptieren", false},
		{"known reject", `<div id=onetrust-banner-sdk><button id=onetrust-accept-btn-handler>OK</button><button id=onetrust-reject-all-handler>Nein danke</button></div>`, "", "Nein danke", false},
		{"known id elsewhere", `<div class=login><button id=onetrust-accept-btn-handler>Weiter</button></div>`, "", "", false},
		{"late", "", `let d=document.body.appendChild(document.createElement("div"));d.className="cookie-banner"; d.innerHTML="<button>Tout accepter</button>"; setTimeout(()=>d.appendChild(document.createElement("button")).textContent="Tout refuser", 30)`, "Tout refuser", false},
		{"changed mind", `<div class=cookie-notice><button>Accept all</button></div>`, `document.querySelector('button').textContent = 'Place order'`, "", false},
		{"shadow", "", `let host=document.body.appendChild(document.createElement("div"));host.id="usercentrics-root";host.attachShadow({mode:"open"}).innerHTML="<button>Reject all</button>"`, "Reject all", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var blocker ContentBlocker
			blocker.SetCookieConsent(!tc.off)
			html := `<!doctype html><body><script>window.actions=[]; document.addEventListener("click",e=>{ e.preventDefault();actions.push(e.composedPath()[0].textContent); });</script>` + tc.markup
			site := siteFunc(func(r *http.Request) *http.Response { return siteResponse(r, 200, "text/html", []byte(html)) })
			b := New(Options{Transport: site, ContentBlocker: &blocker})
			defer b.Close()
			p := b.NewPage()
			if err := p.Navigate(t.Context(), "https://local.test/"); err != nil {
				t.Fatal(err)
			}
			if got := eval(t, p, "actions.join()"); got != "" {
				t.Errorf("synchronous click: %q", got)
			}
			if tc.script != "" {
				if result := eval(t, p, tc.script); strings.HasPrefix(result, "ERR:") {
					t.Fatal(result)
				}
			}
			got := await(t, p, `new Promise(resolve=>setTimeout(()=>resolve(actions.join()),350))`)
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDisablePendingCookiePrompt(t *testing.T) {
	var blocker ContentBlocker
	blocker.SetCookieConsent(true)
	site := siteFunc(func(r *http.Request) *http.Response {
		return siteResponse(r, 200, "text/html", []byte(`<!doctype html><div class=cookie-banner><button onclick="window.clicked=true">Accept all cookies</button></div>`))
	})
	b := New(Options{Transport: site, ContentBlocker: &blocker})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://local.test/"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	blocker.SetCookieConsent(false)
	if got := await(t, p, `new Promise(resolve=>setTimeout(()=>resolve(!!window.clicked),300))`); got != "false" {
		t.Fatalf("late click after disabling: %s", got)
	}
}
