package adblock

import (
	"net/url"
	"slices"
	"strings"
	"testing"
)

func address(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		panic(err)
	}
	return u
}

func TestNetworkRules(t *testing.T) {
	const site = "https://www.news.co.uk/story"
	for _, tc := range []struct {
		rule, target string
		kind         Resource
		want         bool
	}{
		{"||ads.test^", "https://cdn.ADS.test:443/pic", Image, true},
		{"||ads.test^", "https://badads.test/pic", Image, false},
		{"||ads.test^", "https://ads.test.example/pic", Image, false},
		{"||ads.test/path", "https://cdn.ads.test/path?a=1", Script, true},
		{"||ads.test/path", "https://safe.test/.ads.test/path", Script, false},
		{"||ads.test/path", "https://safe.test?q=.ads.test/path", Script, false},
		{"||ads.test/path", "https://ads.test/Path", Script, true},
		{"||ads.test/path$match-case", "https://ads.test/Path", Script, false},
		{"||ads.test^$third-party,script,image", "https://ads.test/a", Image, true},
		{"||ads.test^$third-party,script,image", "https://ads.test/a", Font, false},
		{"||news.co.uk^$third-party", "https://img.news.co.uk/a", Script, false},
		{"||news.co.uk^$~third-party", "https://img.news.co.uk/a", Script, true},
		{"||ads.co.uk^$third-party", "https://img.ads.co.uk/a", Script, true},
		{"$third-party,xmlhttprequest,domain=news.*", "https://ads.test/", XHR, true},
		{"*$ping,third-party", "https://img.news.co.uk/", Ping, false},
		{"||ads.test^$~script", "https://ads.test/a", Script, false},
		{"||ads.test^$domain=example.org|news.co.uk", "https://ads.test/", Image, true},
		{"||ads.test^$domain=news.*|~www.news.co.uk", "https://ads.test/", Image, false},
		{"||ads.test^$domain=~news.co.uk", "https://ads.test/", Image, false},
		{"||ads.test^$websocket", "wss://ads.test/a", WebSocket, true},
		{"|https://site.co/ad*js|", "https://site.co/AdFile.js", Script, true},
		{"|https://site.co/ad*js|", "https://site.co/AdFile.js?x", Script, false},
		{"/pixel^", "https://site.co/pixel?x", Image, true},
		{"/pixel^", "https://site.co/pixel", Image, true},
		{"/pixel^", "https://site.co/pixel.png", Image, false},
		{`/tracker[0-9]+\.js$/$script`, "https://site.co/TRACKER11.js", Script, true},
		{`/(ads|sponsors)/$script`, "https://site.co/ads", Script, true},
		{"/ad-file.js", "https://site.co/" + strings.Repeat("image/", 400) + "ad-file.js", Script, true},
		{"||ads.test^$popup", "https://ads.test/x", Script, false},
		{"||ads.test^$popup", "https://ads.test/x", Popup, true},
		{"&popunder=$popup", "https://ads.test/x?a&popunder=1", Popup, true},
		{"||ads.test^", "https://ads.test/x", Popup, false},
		{"||ads.test^$popup\n@@||ads.test/x$popup", "https://ads.test/x", Popup, false},
		{"||ads.test^$script,redirect=noop.js", "https://ads.test/x", Script, false},
		{"||ads.test^$domain=", "https://ads.test/x", Script, false},
		{"||ads.test^$document", "https://ads.test/x", Subdocument, false},
		{"@@\n||^\n! foo\n[Adblock Plus 2.0]", "https://site.co/foo", Image, false},
	} {
		if got := Parse(tc.rule).Blocks(address(tc.target), address(site), tc.kind); got != tc.want {
			t.Errorf("%q for %s (kind %d) blocked = %v, want %v", tc.rule, tc.target, tc.kind, got, tc.want)
		}
	}
}

func TestExceptionsAcrossLists(t *testing.T) {
	allow := "\ufeff[Adblock Plus 2.0]\r\n@@||ads.test/allowed$script\r\n@@||safe.test^$document"
	deny := "||ads.test^\n||ads.test/allowed-but-important$important\n##.promo"
	for _, f := range []*Rules{Parse(allow, deny), Parse(deny, allow)} {
		target, source := address("https://ads.test/allowed"), address("https://other.test/")
		if f.Blocks(target, source, Script) || !f.Blocks(target, source, Image) {
			t.Error("script exception must apply only to scripts")
		}
		if !f.Blocks(address("https://ads.test/allowed-but-important"), source, Script) {
			t.Error("important blocking rule lost to an exception")
		}
		safe := address("https://www.safe.test/")
		if f.Blocks(target, safe, Image) || f.Elements(safe) != nil {
			t.Error("document exception did not turn off filtering")
		}
	}
}

func TestElementRules(t *testing.T) {
	f := Parse(`##.banner
###cookies
##div[data-offer]
##a[href^="https://ads.test/go/"]
news.*,~sports.news.co.uk##.sponsor
~news.co.uk##.nags
news.co.uk#@#.banner
news.co.uk#@#a[href^="https://ads.test/go/"]
news.co.uk##+js(noop)
news.co.uk##body{display:none}
news.co.uk#?#.anything
@@||reader.news.co.uk^$generichide
@@||no.test^$elemhide`)
	at := func(h string) *Elements { return f.Elements(address("https://" + h + "/")) }
	e := at("www.news.co.uk")
	link := "https://ads.test/go/offer"
	if e.Hides(".banner") || e.HidesLink("a", link) || !e.Hides("#cookies") ||
		!slices.Equal(e.Specific, []string{".sponsor"}) || !slices.Equal(e.Generic, []string{"div[data-offer]"}) {
		t.Fatalf("unexpected rules for news.co.uk: %v, %v", e.Generic, e.Specific)
	}
	if s := at("sports.news.co.uk"); len(s.Specific) != 0 {
		t.Errorf("failed to exclude sports subdomain: %v", s.Specific)
	}
	other := at("blog.test")
	if !other.Hides(".banner") || !other.HidesLink("a", link) || other.HidesLink("area", link) ||
		!slices.Equal(other.Specific, []string{".nags"}) {
		t.Error("site exception leaked to another site")
	}
	reader := at("reader.news.co.uk")
	if reader.Hides("#cookies") || len(reader.Generic) != 0 || !slices.Equal(reader.Specific, []string{".sponsor"}) {
		t.Error("generichide must preserve scoped rules only")
	}
	if at("no.test") != nil {
		t.Error("elemhide must turn off all element rules")
	}
}
