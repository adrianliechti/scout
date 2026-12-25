package main

import (
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPageConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SCOUT_CACHE", dir)
	t.Setenv("SCOUT_PROFILE", dir)
	if err := os.Mkdir(filepath.Join(dir, "filters"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "settings.json")
	for path, data := range map[string]string{
		config: `{"privacy":{"cookie_banners":true}}`,
		filepath.Join(dir, "filters", "fanboy-cookiemonster.txt"): "[Adblock Plus 2.0]\n###notice\n",
	} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<!doctype html><p>News</p><div id="notice">Cookies</div>`)
	}))
	defer site.Close()
	for _, enabled := range []bool{false, true} {
		var o options
		args := []string{site.URL, "-no-js"}
		if enabled {
			args = append(args, "-config", config)
		}
		pos, err := parseInterleaved(newFlags("text", &o), args)
		if err != nil {
			t.Fatal(err)
		}
		out, err := run(t.Context(), "text", pos, o)
		if err != nil || !strings.Contains(out, "News") || strings.Contains(out, "Cookies") == enabled {
			t.Errorf("filtered=%t: text %q, %v", enabled, out, err)
		}
	}
}

// TestPageHelp: a command's help has the flags it uses, and no others.
func TestPageHelp(t *testing.T) {
	all := newFlags("text", &options{})
	for cmd, has := range map[string]string{
		"markdown":   "selector links images meta no-js",
		"text":       "selector no-js",
		"html":       "selector no-js",
		"state":      "max no-js",
		"eval":       "",
		"screenshot": "selector o full scale quality no-js",
	} {
		var out strings.Builder
		pageHelp(&out, cmd)
		if !strings.HasPrefix(out.String(), "usage: scout "+cmd+" ") {
			t.Errorf("%s: %.80q", cmd, out.String())
		}
		all.VisitAll(func(f *flag.Flag) {
			want := 1
			if strings.Contains(" selector links images meta max o full scale quality no-js ", " "+f.Name+" ") && !strings.Contains(" "+has+" ", " "+f.Name+" ") {
				want = 0
			}
			if got := strings.Count(out.String(), "\n  -"+f.Name+" ") + strings.Count(out.String(), "\n  -"+f.Name+"\n") + strings.Count(out.String(), "\n  -"+f.Name+"\t"); got != want {
				t.Errorf("%s: -%s is there %d times, want %d", cmd, f.Name, got, want)
			}
		})
		if load := strings.Contains(out.String(), `(default "load")`); load != (cmd == "screenshot") {
			t.Errorf("%s: until load %t", cmd, load)
		}
	}
	if len(pageCommands) != 6 {
		t.Error("a page command has no test")
	}
}

func TestPageURLFileAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "local page.html")
	if err := os.WriteFile(path, []byte("<p>local</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	local := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
	for _, tc := range []struct {
		arg, want  string
		allowFiles bool
	}{
		{path, local, true},
		{local, local, true},
		{"example.com", "https://example.com", false},
		{"https://example.com/", "https://example.com/", false},
		{"data:text/html,hello", "data:text/html,hello", false},
		{"-", "-", false},
	} {
		got, allowFiles, err := pageURL(tc.arg)
		if err != nil || got != tc.want || allowFiles != tc.allowFiles {
			t.Errorf("pageURL(%q) = %q, %t, %v, want %q, %t, nil", tc.arg, got, allowFiles, err, tc.want, tc.allowFiles)
		}
	}
}
