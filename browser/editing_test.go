package browser

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

var updateEditing = flag.Bool("update-editing", false, "rewrite the scout.txt of testdata/editing and focus")

// The keys of testdata/editing/cases.json do to text fields and editing
// hosts what they do in Chrome (chrome.txt, which chrome.mjs records),
// but for the cases in scout.txt, where scout leaves out an oddity of
// Chrome's (see each one's comment there) and must do what that says.
func TestEditingAsChrome(t *testing.T) { playAsChrome(t, "testdata/editing/") }

// TestFocusAsChrome does so for the focus: where Tab, clicks and scripts
// move it, whether it shows, and what it scrolls to.
func TestFocusAsChrome(t *testing.T) { playAsChrome(t, "testdata/focus/") }

// TestDatesAsChrome does so for typing in date and time fields.
func TestDatesAsChrome(t *testing.T) { playAsChrome(t, "testdata/dates/") }

// dateFields fills in the segments of date and time fields (§id) as
// chrome.mjs does: [the one with the focus], and * for the picker's button.
func dateFields(p *Page, s string, currentYear bool) string {
	_ = p.Do(func(c *Context) {
		for _, n := range findAll(c.doc, isDateInput) {
			var sb strings.Builder
			d := c.dateText(n)
			for i, part := range d.Parts {
				if i == d.At {
					sb.WriteString("[" + part.Text + "]")
				} else {
					sb.WriteString(part.Text)
				}
			}
			if d.At == len(d.Parts) {
				sb.WriteString("*")
			}
			s = strings.ReplaceAll(s, "§"+attr(n, "id")+" ", sb.String()+" ")
		}
	})
	// Only a year filled in by the clock is variable. A year reached
	// by stepping an existing value can happen to equal it too.
	if currentYear {
		return strings.ReplaceAll(s, strconv.Itoa(time.Now().Year()), "YYYY")
	}
	return s
}

func playAsChrome(t *testing.T, dir string) {
	read := func(name string) string {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var cases []struct {
		Kind, Name, HTML, Setup string
		Keys                    []string
		CurrentYear             bool
	}
	if err := json.Unmarshal([]byte(read(dir+"cases.json")), &cases); err != nil {
		t.Fatal(err)
	}
	page, script := read("testdata/editing/page.html"), read("testdata/editing/page.js")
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
	chrome, _ := parse(dir + "chrome.txt")
	own, why := parse(dir + "scout.txt")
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
					p.SetDeviceScaleFactor(1)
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
					setup, _ := json.Marshal(tc.Setup)
					eval(t, p, "window.R = ''; Promise.resolve("+string(setup)+").then(eval).then(() => R = 'set', (e) => R = String(e)); 0")
					waitEval(t, p, "R", "set")
					settle(p)
					if tc.Kind == "focus" || tc.Kind == "date" {
						drawn(t, p)
					}
					eval(t, p, "L.length = 0")
					var sb strings.Builder
					state := func() string {
						if s := eval(t, p, "S()"); tc.Kind == "date" {
							return dateFields(p, s, tc.CurrentYear)
						} else {
							return s
						}
					}
					if tc.Kind == "rich" || tc.Kind == "date" {
						sb.WriteString("· " + state() + "\n")
					}
					for _, k := range tc.Keys {
						switch k[0] {
						case '!':
							step, _ := json.Marshal(k[1:])
							eval(t, p, "R = ''; Promise.resolve((0, eval)("+string(step)+")).then(() => R = 'done', (e) => R = String(e)); 0")
							waitEval(t, p, "R", "done")
						case '@':
							var x, y float64
							_, _ = fmt.Sscanf(eval(t, p, "AT('"+k[1:]+"').join()"), "%g,%g", &x, &y)
							clickAt(t, p, x, y, 1, 0)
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
						if tc.Kind == "focus" || tc.Kind == "date" {
							drawn(t, p)
						}
						sb.WriteString(k + " → " + state() + "\n")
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

// drawn waits for the page's next frame.
func drawn(t *testing.T, p *Page) {
	t.Helper()
	eval(t, p, "R = ''; requestAnimationFrame(() => setTimeout(() => R = 'drawn')); 0")
	waitEval(t, p, "R", "drawn")
}

// settle waits for the events the page has queued.
func settle(p *Page) {
	for range 3 {
		_ = p.Do(func(c *Context) {})
	}
}
