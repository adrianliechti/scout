package main

import (
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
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
		args := []string{"text", site.URL, "--no-js"}
		if enabled {
			args = append(args, "--config", config)
		}
		out := scoutOutput(t, "", args...)
		if !strings.Contains(out, "News") || strings.Contains(out, "Cookies") == enabled {
			t.Errorf("filtered=%t: text %q", enabled, out)
		}
	}
}

// A command's help has the flags it uses, and no others.
func TestPageHelp(t *testing.T) {
	common := strings.Fields("config cpuprofile dark help log media system-fonts timeout timezone trace-probes until user-agent verbose viewport wait wait-for")
	for cmd, own := range map[string]string{
		"markdown":   "selector links images meta no-js",
		"text":       "selector no-js",
		"html":       "selector no-js",
		"state":      "max no-js",
		"eval":       "",
		"screenshot": "selector output full scale quality no-js",
	} {
		out := scoutOutput(t, "", "help", cmd)
		if !strings.Contains(out, "scout "+cmd+" [flags] PAGE") {
			t.Errorf("%s: %.100q", cmd, out)
		}
		var got []string
		for word := range strings.FieldsSeq(out) {
			if name, ok := strings.CutPrefix(word, "--"); ok {
				got = append(got, name)
			}
		}
		want := slices.Concat(common, strings.Fields(own))
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: flags %v, want %v", cmd, got, want)
		}
		until := "dcl"
		if cmd == "screenshot" {
			until = "load"
		}
		if !strings.Contains(out, `(default: "`+until+`")`) {
			t.Errorf("%s: missing --until default %q", cmd, until)
		}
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
	for _, tc := range []struct{ cmd, arg, has string }{
		{"text", "-", "Quarterly results\nRead the report"},
		{"markdown", file, "[Read the report](https://example.org/)"},
		{"state", file, "Earnings"},
	} {
		out := scoutOutput(t, src, tc.cmd, tc.arg, "--no-js")
		if !strings.Contains(out, tc.has) || !strings.Contains(out, "Read the report") || strings.Contains(out, "endstream") {
			t.Errorf("%s: %q", tc.cmd, out)
		}
	}
}

func TestPageActions(t *testing.T) {
	const page = `<title>Report</title><main><a href="https://example.com/">Read</a></main><aside>Skip</aside>`
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"md", "--links=false", "-", "--meta=false", "--selector", "main"}, "Read\n"},
		{[]string{"html", "--selector", "main", "-"}, "<main><a href=\"https://example.com/\">Read</a></main>\n"},
		{[]string{"--user-agent", "ScoutTest", "eval", "-", "--viewport", "50x40", "navigator.userAgent + innerWidth"}, "\"ScoutTest50\"\n"},
		{[]string{"eval", "-", "--", "-document.links.length"}, "-1\n"},
	} {
		if got := scoutOutput(t, page, tc.args...); got != tc.want {
			t.Errorf("scout %q: got %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestScreenshotStdout(t *testing.T) {
	out := scoutOutput(t, "<p>sample</p>", "screenshot", "-", "--viewport=50x40", "--scale", "1.5", "-o", "-")
	r := strings.NewReader(out)
	img, err := png.Decode(r)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 75 || img.Bounds().Dy() != 60 || r.Len() != 0 {
		t.Errorf("PNG bounds %v, trailing bytes %d", img.Bounds(), r.Len())
	}
}
