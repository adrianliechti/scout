package settings

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

func TestSubscriptions(t *testing.T) {
	for _, c := range []struct {
		privacy Privacy
		want    []string
	}{
		{Privacy{}, nil},
		{Privacy{CookieConsent: true}, nil},
		{Privacy{CookieBanners: true}, []string{"fanboy-cookiemonster.txt"}},
		{Privacy{CookieBanners: true, CookieConsent: true}, []string{"fanboy-cookiemonster.txt"}},
		{Privacy{Social: true, Ads: true, Trackers: true}, []string{"easylist.txt", "easyprivacy.txt", "fanboy-social.txt"}},
		{Privacy{Annoyances: true}, []string{"easylist.txt", "fanboy-annoyance.txt"}},
		{Privacy{Annoyances: true, Social: true, CookieBanners: true, Ads: true, Trackers: true}, []string{"easylist.txt", "easyprivacy.txt", "fanboy-annoyance.txt"}},
	} {
		var names []string
		for _, u := range c.privacy.subscriptions() {
			if !strings.HasPrefix(u, "https://") {
				t.Errorf("insecure list URL: %s", u)
			}
			names = append(names, path.Base(u))
		}
		if !slices.Equal(names, c.want) {
			t.Errorf("%+v: got %v, want %v", c.privacy, names, c.want)
		}
	}
	t.Setenv("SCOUT_CACHE", t.TempDir())
	lists, err := (Privacy{}).Lists(t.Context(), Force)
	if err != nil || len(lists.Text) != 0 || !lists.NextUpdate.IsZero() {
		t.Errorf("disabled: %+v, %v", lists, err)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("SCOUT_CACHE"), "filters")); !os.IsNotExist(err) {
		t.Error("disabled filters created a cache")
	}
}

const testList = "[Adblock Plus 2.0]\n! Expires: 2 hours\n##.banner\n"

func TestListCache(t *testing.T) {
	dir := t.TempDir()
	cache, err := browser.DirCache(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.(io.Closer).Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Error("sent cookies with list download")
		}
		io.WriteString(w, testList)
	}))
	defer server.Close()
	u := server.URL + "/filters.txt"
	check := func(mode UpdateMode, want time.Duration) {
		t.Helper()
		src, err := loadList(t.Context(), server.Client(), cache, u, mode)
		if d := time.Until(src.next); err != nil || src.text != testList || d < want-time.Minute || d > want+time.Minute {
			t.Fatalf("mode %d: got %q, next in %s, %v", mode, src.text, d, err)
		}
	}
	check(IfExpired, 2*time.Hour)
	server.Close() // offline for the rest of the test
	check(IfExpired, 2*time.Hour)
	if _, err := loadList(t.Context(), server.Client(), cache, u, Force); err == nil {
		t.Error("manual refresh silently used the cache")
	}
	past := time.Now().Add(-5 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "filters.txt"), past, past); err != nil {
		t.Fatal(err)
	}
	check(PreferCache, -3*time.Hour) // startup can use it while the update is pending
	check(IfExpired, time.Hour)      // retry later
	if _, err := loadList(t.Context(), server.Client(), nil, u, IfExpired); err == nil {
		t.Error("missing list while offline must fail")
	}
}

func TestListResponse(t *testing.T) {
	for header, want := range map[string]time.Duration{
		"4 days (update frequency)": 4 * 24 * time.Hour,
		"9 days":                    9 * 24 * time.Hour,
		"1 hour":                    time.Hour,
		"200 days":                  30 * 24 * time.Hour,
		"-1 hours":                  4 * 24 * time.Hour,
		"invalid":                   4 * 24 * time.Hour,
	} {
		if got := lifetime([]byte("! Expires: " + header + "\n")); got != want {
			t.Errorf("%s: got %s, want %s", header, got, want)
		}
	}
	for _, bad := range []string{"", "<html>404</html>", "[Adblock Plus 2.0]\n! header only\n", testList + "\x00", testList + strings.Repeat("x", maxListBytes)} {
		if validList([]byte(bad)) {
			t.Errorf("accepted invalid list of %d bytes", len(bad))
		}
	}
	if !validList([]byte("\ufeff" + strings.ReplaceAll(testList, "\n", "\r\n"))) {
		t.Error("rejected a list with BOM and CRLF")
	}
}
