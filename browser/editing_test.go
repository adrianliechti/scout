package browser

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

var updateEditing = flag.Bool("update-editing", false, "rewrite testdata/editing/scout.txt")

// The keys of testdata/editing/cases.json do to text fields and editing
// hosts what they do in Chrome (chrome.txt, which chrome.mjs records),
// but for the cases in scout.txt, where scout leaves out an oddity of
// Chrome's (see each one's comment there) and must do what that says.
func TestEditingAsChrome(t *testing.T) {
	const dir = "testdata/editing/"
	read := func(name string) string {
		b, err := os.ReadFile(dir + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var cases []struct {
		Kind, Name, HTML, Setup string
		Keys                    []string
	}
	if err := json.Unmarshal([]byte(read("cases.json")), &cases); err != nil {
		t.Fatal(err)
	}
	page, script := read("page.html"), read("page.js")
	parse := func(name string) (map[string]string, map[string]string) {
		out, why := map[string]string{}, map[string]string{}
		for _, s := range strings.Split("\n"+read(name), "\n## ")[1:] {
			head, body, _ := strings.Cut(s, "\n")
			for strings.HasPrefix(body, "# ") {
				var line string
				line, body, _ = strings.Cut(body, "\n")
				why[head] += line + "\n"
			}
			out[head] = strings.TrimSpace(body)
		}
		return out, why
	}
	chrome, _ := parse("chrome.txt")
	own, why := parse("scout.txt")
	got := make([]string, len(cases))
	t.Run("cases", func(t *testing.T) {
		const parts = 8
		for part := range parts {
			t.Run(fmt.Sprint(part), func(t *testing.T) {
				t.Parallel()
				for i := part; i < len(cases); i += parts {
					tc := cases[i]
					_, p := newTestPage(t)
					p.SetUserAgent("Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/150.0.0.0 Safari/537.36")
					p.SetViewport(1280, 720)
					body := tc.HTML
					if tc.Kind == "field" {
						body = `<input id=i size=40><input id=j size=40><input id=pw type=password><textarea id=t rows=4 cols=20></textarea>`
					}
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					err := p.SetContent(ctx, strings.Replace(page, "KIND", tc.Kind, 1)+body)
					cancel()
					if err != nil {
						t.Fatal(err)
					}
					eval(t, p, script+";0")
					if s := eval(t, p, tc.Setup+";0"); s != "0" {
						t.Fatalf("%s: %s", tc.Name, s)
					}
					settle(p)
					eval(t, p, "L.length = 0")
					var sb strings.Builder
					if tc.Kind == "rich" {
						sb.WriteString("· " + eval(t, p, "S()") + "\n")
					}
					for _, k := range tc.Keys {
						switch k[0] {
						case '!':
							eval(t, p, k[1:]+";0")
						case '"':
							for _, r := range k[1:] {
								press(t, p, string(r))
							}
						default:
							init := testKey(k)
							_ = p.Do(func(c *Context) {
								if c.KeyDown(init) {
									c.ClipboardKey(init)
								}
							})
							_ = p.Do(func(c *Context) { c.KeyUp(init) })
						}
						settle(p)
						sb.WriteString(k + " → " + eval(t, p, "S()") + "\n")
					}
					got[i] = strings.TrimSpace(sb.String())
				}
			})
		}
	})
	var update strings.Builder
	for i, tc := range cases {
		if got[i] != chrome[tc.Name] {
			reason := why[tc.Name]
			if reason == "" {
				reason = "# (why?)\n"
			}
			fmt.Fprintf(&update, "## %s\n%s%s\n", tc.Name, reason, got[i])
		}
		if *updateEditing {
			continue
		}
		want, from := chrome[tc.Name], "Chrome"
		if s, ok := own[tc.Name]; ok {
			if want, from = s, "scout.txt"; got[i] == chrome[tc.Name] {
				t.Errorf("%s: does what Chrome does now: take it out of scout.txt", tc.Name)
				continue
			}
		}
		if got[i] == want {
			continue
		}
		g, w := strings.Split(got[i], "\n"), strings.Split(want, "\n")
		for k := range w {
			if k >= len(g) || g[k] != w[k] {
				line := ""
				if k < len(g) {
					line = g[k]
				}
				t.Errorf("%s:\n got %s\nwant %s (%s)", tc.Name, line, w[k], from)
				break
			}
		}
	}
	if *updateEditing {
		if err := os.WriteFile(dir+"scout.txt", []byte(update.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// settle waits for the events the page has queued.
func settle(p *Page) {
	for range 3 {
		_ = p.Do(func(c *Context) {})
	}
}
