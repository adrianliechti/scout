package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/scout"
)

func TestDeriveProfileBrands(t *testing.T) {
	// Chrome 131 on macOS really sends:
	// "Google Chrome";v="131", "Chromium";v="131", "Not_A Brand";v="24"
	p := DeriveProfile("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", nil, 1440, 900)
	if got, want := p.SecCHUA(), `"Google Chrome";v="131", "Chromium";v="131", "Not_A Brand";v="24"`; got != want {
		t.Errorf("Sec-CH-UA = %s, want %s", got, want)
	}
	if p.Platform != "MacIntel" || p.UAPlatform != "macOS" || p.FullVersion != "131.0.6778.85" {
		t.Errorf("profile = %+v", p)
	}
	if p.ScreenWidth < p.OuterWidth || p.ScreenHeight < p.OuterHeight+p.AvailTop || p.OuterHeight <= 900 {
		t.Errorf("inconsistent geometry: %+v", p)
	}

	// Chrome 120 on Windows: "Not_A Brand";v="8", "Chromium";v="120", "Google Chrome";v="120"
	w := DeriveProfile("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36", nil, 1920, 1080)
	if got, want := w.SecCHUA(), `"Not_A Brand";v="8", "Chromium";v="120", "Google Chrome";v="120"`; got != want {
		t.Errorf("Sec-CH-UA = %s, want %s", got, want)
	}
	if w.Platform != "Win32" || w.UAPlatform != "Windows" {
		t.Errorf("windows profile = %+v", w)
	}

	f := DeriveProfile("Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0", []string{"de-CH", "de", "en"}, 1280, 720)
	if f.Chromium || f.Vendor != "" || f.Platform != "Linux x86_64" {
		t.Errorf("firefox profile = %+v", f)
	}
	if got := f.AcceptLanguage(); got != "de-CH,de;q=0.9,en;q=0.8" {
		t.Errorf("Accept-Language = %s", got)
	}
}

func TestProfileInPage(t *testing.T) {
	var mu sync.Mutex
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = r.Header.Clone()
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!doctype html><title>p</title>`))
	}))
	defer srv.Close()
	b := New(Options{UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		ViewportWidth: 1280, ViewportHeight: 720, Languages: []string{"fr-FR", "fr"}})
	defer b.Close()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	h := got
	mu.Unlock()
	if h.Get("Sec-Ch-Ua-Platform") != `"Windows"` || !strings.Contains(h.Get("Sec-Ch-Ua"), `"Google Chrome";v="131"`) ||
		h.Get("Sec-Ch-Ua-Mobile") != "?0" || h.Get("Accept-Language") != "fr-FR,fr;q=0.9" {
		t.Errorf("request headers: %v", h)
	}
	checks := map[string]string{
		`navigator.webdriver`: "false",
		`Object.getOwnPropertyDescriptor(navigator, 'webdriver')`: "undefined",
		`navigator.platform`:                                         "Win32",
		`navigator.languages.join()`:                                 "fr-FR,fr",
		`navigator.userAgentData.platform`:                           "Windows",
		`navigator.userAgentData.brands.map(b => b.brand).join('|')`: "Google Chrome|Chromium|Not_A Brand",
		`JSON.stringify(navigator.userAgentData.toJSON().mobile)`:    "false",
		`screen.width >= outerWidth && screen.height > outerHeight`:  "true",
		`outerHeight > innerHeight && innerWidth === 1280`:           "true",
		`screen.availHeight < screen.height`:                         "true",
		`typeof navigator.userAgentData.getHighEntropyValues`:        "function",
		`Object.isFrozen(navigator.userAgentData.brands)`:            "true",
	}
	for expr, want := range checks {
		if g := eval(t, p, expr); g != want {
			t.Errorf("%s = %q, want %q", expr, g, want)
		}
	}
	eval(t, p, `navigator.userAgentData.getHighEntropyValues(['platformVersion', 'fullVersionList', 'architecture']).then(v => { window.hev = v.platformVersion + '|' + v.architecture + '|' + v.fullVersionList[0].version })`)
	if err := p.WaitIdle(ctx, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if g := eval(t, p, `window.hev`); g != "15.0.0|x86|131.0.6778.85" {
		t.Errorf("high entropy values = %q", g)
	}
}

// By default the browser is Scout: it has no client hints, and no members
// that tell Chrome.
func TestDefaultProfile(t *testing.T) {
	d := DeriveProfile(scout.UserAgent, nil, 1440, 900)
	if d.Chromium || d.Engine != "scout" || d.Vendor != "" || d.Platform != "MacIntel" || d.SecCHUA() != "" {
		t.Errorf("default profile: %+v", d)
	}
	p := fingerprintPage(t, Options{})
	expectEval(t, p, [][2]string{
		{`navigator.userAgent`, scout.UserAgent},
		{`typeof chrome + ' ' + typeof navigator.userAgentData + ' ' + navigator.vendor`, "undefined undefined "},
	})
}

// Pages learn at once whether a program drives the browser.
func TestAutomated(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA})
	eval(t, p, `document.body.append(document.createElement('iframe')); ''`)
	const flags = `[navigator, frames[0].navigator].map(n => n.webdriver).join()`
	expectEval(t, p, [][2]string{{flags, "false,false"}})
	p.b.SetAutomated(true)
	expectEval(t, p, [][2]string{{flags, "true,true"},
		{`typeof Object.getOwnPropertyDescriptor(Navigator.prototype, 'webdriver').get`, "function"}})
	p.b.SetAutomated(false)
	expectEval(t, p, [][2]string{{flags, "false,false"}})
}

func TestChromeAndSafariProfiles(t *testing.T) {
	c := DeriveProfile(scout.ChromeUserAgent, nil, 1440, 900)
	if !c.Chromium || c.FullVersion != "159.0.8154.59" ||
		c.SecCHUA() != `"Google Chrome";v="159", "Not/A)Brand";v="8", "Chromium";v="159"` {
		t.Errorf("chrome profile: %s %s", c.FullVersion, c.SecCHUA())
	}
	s := DeriveProfile(scout.SafariUserAgent, nil, 1440, 900)
	if s.Chromium || s.Engine != "webkit" || s.Vendor != "Apple Computer, Inc." || s.DeviceMemory != 0 || s.SecCHUA() != "" {
		t.Errorf("safari profile: %+v", s)
	}
}

func TestSafariInPage(t *testing.T) {
	var mu sync.Mutex
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = r.Header.Clone()
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!doctype html><title>s</title>`))
	}))
	defer srv.Close()
	b := New(Options{UserAgent: scout.SafariUserAgent})
	defer b.Close()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	h := got
	mu.Unlock()
	if h.Get("Sec-Ch-Ua") != "" || h.Get("User-Agent") != scout.SafariUserAgent {
		t.Errorf("request headers: %v", h)
	}
	for expr, want := range map[string]string{
		`navigator.vendor`:                "Apple Computer, Inc.",
		`navigator.platform`:              "MacIntel",
		`String(navigator.userAgentData)`: "undefined",
		`'deviceMemory' in navigator`:     "false",
		`navigator.webdriver`:             "false",
	} {
		if g := eval(t, p, expr); g != want {
			t.Errorf("%s = %q, want %q", expr, g, want)
		}
	}
}
