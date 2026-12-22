package consent

import (
	"os"
	"strings"
	"testing"
)

// The optional integration test uses the actual upstream release offline.
func TestRelease(t *testing.T) {
	path := os.Getenv("SCOUT_CONSENT_ZIP")
	if path == "" {
		t.Skip("set SCOUT_CONSENT_ZIP to the GitHub repository zip")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("sites %d, filters %d, remaining CSS %d bytes", len(r.sites), strings.Count(r.Filters, "\n"), len(r.CSS))
	if len(r.sites) < 15000 || !strings.Contains(r.Match("www.youtube.com"), "ytd-consent") || r.Match("consent.youtube.com") != "" || !strings.Contains(r.Filters, "###cookieBanner\n") {
		t.Fatal("incomplete published rules")
	}
}
