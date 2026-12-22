package consent

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

const (
	testTables = `const commons = {0: ".banner{display:none!important}"};
const rules = {
  "example.org": {c: 0, s: "html{" + "overflow:auto!important}"},
  "special.example.org": {j: "5"}
};
throw Error("this module must never run");`
	testNetwork = `[{"id":1, "action":{"type":"block"}, "condition":{
 "urlFilter":"/consent.js/", "resourceTypes":["script","image"],
 "initiatorDomains":["news.test"], "excludedInitiatorDomains":["shop.news.test"]
}}]`
	testStyle = ".header {margin-top:0!important}\n#cookieBanner,\n.alert {display: none !important; height:0!important}"
)

func cookieArchive(t testing.TB, tables, network, css string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, contents := range map[string]string{
		"data/rules.js": tables, "rules.json": network, "data/css/common.css": css,
		"scripts/5.js": "throw Error('handler')",
	} {
		if contents == "" {
			continue
		}
		f, err := w.Create(prefix + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, contents); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestStaticData(t *testing.T) {
	r, err := Parse(cookieArchive(t, testTables, testNetwork, testStyle))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := r.Match("www.example.org"), ".banner{display:none!important}html{overflow:auto!important}"; got != want {
		t.Errorf("shared and literal styles: %q, want %q", got, want)
	}
	for _, name := range []string{"notexample.org", "special.example.org", "sub.special.example.org"} {
		if got := r.Match(name); got != "" {
			t.Errorf("%s: unexpected style %q", name, got)
		}
	}
	const want = "*/consent.js/$script,image,domain=news.test|~shop.news.test\n###cookieBanner\n##.alert\n"
	if r.Filters != want || r.CSS != ".header {margin-top:0!important}" {
		t.Fatalf("wrong translation: %q, %q", r.Filters, r.CSS)
	}
}

func TestInvalidData(t *testing.T) {
	for _, tc := range []struct{ name, tables, net, css string }{
		{"missing tables", "", testNetwork, testStyle},
		{"unknown shared rule", strings.Replace(testTables, "c: 0", "c: 99", 1), testNetwork, testStyle},
		{"computed rule", strings.Replace(testTables, "c: 0", "c: getValue()", 1), testNetwork, testStyle},
		{"empty rules", testTables, "[]", testStyle},
		{"unexpected action", testTables, strings.Replace(testNetwork, "block", "redirect", 1), testStyle},
		{"extra condition", testTables, strings.Replace(testNetwork, `"urlFilter"`, `"domainType":"firstParty","urlFilter"`, 1), testStyle},
		{"flipped scope", testTables, strings.Replace(testNetwork, "news.test", "~news.test", 1), testStyle},
		{"invalid style", testTables, testNetwork, "<html>not found</html>"},
		{"too large", testTables, testNetwork, strings.Repeat("a", 2<<20+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(cookieArchive(t, tc.tables, tc.net, tc.css)); err == nil {
				t.Fatal("accepted invalid archive")
			}
		})
	}
}

func BenchmarkParse(b *testing.B) {
	path := os.Getenv("SCOUT_CONSENT_ZIP")
	if path == "" {
		b.Skip("set SCOUT_CONSENT_ZIP to the GitHub repository zip")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		if _, err := Parse(data); err != nil {
			b.Fatal(err)
		}
	}
}
