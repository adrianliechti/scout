package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/browser"
)

func TestDesktopUserAgent(t *testing.T) {
	want := "Mozilla/5.0 (Macintosh) AppleWebKit/605.1.15 Scout/1.0.0 Safari/605.1.15 (like Chrome/159.0.0.0)"
	if runtime.GOOS == "windows" {
		want = "Mozilla/5.0 (Windows NT 10.0) AppleWebKit/605.1.15 Scout/1.0.0 Safari/605.1.15 (like Chrome/159.0.0.0)"
	}
	for _, value := range []string{"", "  ", "invalid\r\nInjected: header"} {
		t.Setenv("SCOUT_USER_AGENT", value)
		if got := userAgent(); got != want {
			t.Errorf("SCOUT_USER_AGENT=%q: got %q, want %q", value, got, want)
		}
	}
	const custom = "TestBrowser/2.0 (Desktop)"
	for _, tt := range []struct{ name, env, want string }{
		{"default", "", want},
		{"override", custom, custom},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SCOUT_PROFILE", t.TempDir())
			t.Setenv("SCOUT_USER_AGENT", tt.env)
			site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.UserAgent(); got != tt.want {
					t.Errorf("User-Agent = %q, want %q", got, tt.want)
				}
				if got := r.Header.Get("Sec-CH-UA"); got != "" {
					t.Errorf("unexpected Sec-CH-UA = %q", got)
				}
				if r.URL.Path == "/" {
					http.Redirect(w, r, "/signin", http.StatusFound)
					return
				}
				w.Header().Set("Content-Type", "text/html")
				io.WriteString(w, "<title></title><script>document.title = navigator.userAgent</script>")
			}))
			defer site.Close()
			a, shutdown := application("", nil)
			defer shutdown()
			private := a.newPrivate()
			defer private.Close()
			for _, b := range []*browser.Browser{a.browser, private} {
				p := b.NewPage()
				defer p.Close()
				if err := p.Navigate(t.Context(), site.URL); err != nil {
					t.Fatal(err)
				}
				if got := p.Title(); got != tt.want {
					t.Errorf("navigator.userAgent = %q, want %q", got, tt.want)
				}
				if err := p.Do(func(c *browser.Context) {
					if v, err := c.Evaluate("navigator.webdriver"); err != nil || v.String() != "false" {
						t.Errorf("navigator.webdriver = %v, %v: a person uses the app", v, err)
					}
				}); err != nil {
					t.Fatal(err)
				}
				if tt.env == "" {
					checkDesktopProfile(t, p)
				}
			}
		})
	}
}

// Check the desktop profile separately from headless Scout's default profile.
func checkDesktopProfile(t *testing.T, p *browser.Page) {
	t.Helper()
	if profile := p.Profile(); profile.Engine != "scout" || profile.Chromium {
		t.Fatalf("desktop engine = %q, want Scout", profile.Engine)
	}
	if err := p.Do(func(c *browser.Context) {
		v, err := c.Evaluate(`typeof navigator.userAgentData === "undefined" && typeof window.chrome === "undefined" &&
			/Chrome\/[0-9]+\./.test(navigator.userAgent) &&
			/WebKit\/[\d.]+/i.test(navigator.userAgent)`)
		if err != nil || !v.Truthy() {
			t.Errorf("desktop compatibility profile = %v, err = %v", v, err)
		}
		// Jitsi checks for the WebRTC APIs as well as the engine in the user agent.
		v, err = c.Evaluate(`typeof RTCPeerConnection === "function" &&
			typeof navigator.mediaDevices?.getUserMedia === "function" &&
			typeof navigator.mediaDevices?.enumerateDevices === "function"`)
		if err != nil || !v.Truthy() {
			t.Errorf("desktop WebRTC detection = %v, err = %v", v, err)
		}
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAcceptLanguages(t *testing.T) {
	for system, want := range map[string]string{
		"":                             "",
		"en-US":                        "en-US,en",
		"de-CH":                        "de-CH,de,en-US,en",
		"de-CH de-DE en-GB":            "de-CH,de-DE,de,en-GB,en",
		"en-CH fr-CH en-US":            "en-CH,en,fr-CH,fr,en-US",
		"zh-Hans-CN ja-JP":             "zh-CN,zh,ja-JP,ja,en-US,en",
		"zh-Hant":                      "zh-TW,zh,en-US,en",
		"pt_BR sr-Latn-RS":             "pt-BR,pt,sr-RS,sr,en-US,en",
		"es-419":                       "es-419,es,en-US,en",
		"C (none) en-US,en;q=0.9 it-I": "it,en-US,en",
	} {
		if got := strings.Join(acceptLanguages(strings.Fields(system)), ","); got != want {
			t.Errorf("%q: %q, want %q", system, got, want)
		}
	}
	if got := acceptLanguages(nil); got != nil {
		t.Errorf("none: %q", got)
	}
	if got := acceptLanguages([]string{"en-US", "en-US"}); !slices.Equal(got, []string{"en-US", "en"}) {
		t.Errorf("twice the same: %q", got)
	}
}
