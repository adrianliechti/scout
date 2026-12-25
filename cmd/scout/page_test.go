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
	local := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(path), "/")}).String()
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

// The same document should be usable by the reading commands both as a
// local file and through a pipe, even with scripts disabled.
func TestPDFPageCommands(t *testing.T) {
	const src = `%PDF-1.4
1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj
2 0 obj << /Type /Pages /Kids [3 0 R] /Count 1 >> endobj
3 0 obj << /Type /Page /Parent 2 0 R /Contents 4 0 R /MediaBox [0 0 300 300]
 /Resources << /Font << /F << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> >> >>
 /Annots [<< /Subtype /Link /Rect [20 130 160 150] /A << /S /URI /URI (https://example.org/) >> >>] >> endobj
4 0 obj << >>
stream
BT /F 14 Tf 20 135 Td (Read the report) Tj 0 60 Td (Quarterly results) Tj ET
endstream
endobj
5 0 obj << /Title (Earnings) >> endobj
trailer << /Root 1 0 R /Info 5 0 R /Size 6 >>
%%EOF`
	file := filepath.Join(t.TempDir(), "quarter.pdf")
	if err := os.WriteFile(file, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	if u, local, err := pageURL(file + "#page=1"); err != nil || !local || !strings.HasSuffix(u, "/quarter.pdf#page=1") {
		t.Fatalf("PDF fragment: %q, local=%v, %v", u, local, err)
	}
	stdin, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	previous := os.Stdin
	defer func() { os.Stdin = previous }()
	os.Stdin = stdin
	for _, tc := range []struct{ cmd, arg, has string }{
		{"text", "-", "Quarterly results\nRead the report"},
		{"markdown", file, "[Read the report](https://example.org/)"},
		{"state", file, "Earnings"},
	} {
		var o options
		pos, err := parseInterleaved(newFlags(tc.cmd, &o), []string{tc.arg, "-no-js"})
		if err != nil {
			t.Fatal(err)
		}
		out, err := run(t.Context(), tc.cmd, pos, o)
		if err != nil || !strings.Contains(out, tc.has) || !strings.Contains(out, "Read the report") || strings.Contains(out, "endstream") {
			t.Errorf("%s: %q, %v", tc.cmd, out, err)
		}
	}
}
