package main

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// scout runs a command line and returns what it prints.
func scout(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := run(t.Context(), args, &out)
	return out.String(), err
}

func TestPageCommands(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `<!doctype html><title>Home</title><meta name=author content=Ada>
<h1>Hello</h1><p id=p>by <a href="/about">Ada</a> <img src="/ada.png" alt=Portrait></p><button>Go</button>
<script>setTimeout(() => { document.body.append(Object.assign(document.createElement('i'), {id: 'late', textContent: 'later'})) }, 900)</script>`)
	}))
	defer site.Close()
	u := site.URL
	for _, tc := range []struct{ args, has, hasNot string }{
		{"markdown PAGE", "# Hello|(" + u + "/about)|author:", "![Portrait]|later"},
		{"md PAGE -no-links -no-meta -images", "# Hello|by Ada|![Portrait]", "/about)|author:"},
		{"md -selector #p PAGE", "by [Ada]", "Hello"},
		{"text PAGE", "Hello|by Ada", "later|#"},
		{"text -wait #late PAGE", "Hello|later", ""},
		{"text PAGE -wait load -wait 1200ms", "Hello|later", ""},
		{"text PAGE -wait 1200ms -no-js", "Hello", "later"},
		{"html PAGE -selector #p", `<a href="/about">Ada</a>`, "Hello"},
		{"state PAGE", `button "Go"|[1]`, ""},
		{"eval PAGE document.title", "Home", "Hello"},
		{"eval PAGE -- -1", "-1", ""},
		{"probes PAGE -wait #late", "createElement(\"i\")", "# Hello"},
		{"screenshot PAGE - -viewport 100x80", "PNG", "wrote"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			args := strings.Fields(tc.args)
			for i, a := range args {
				if a == "PAGE" {
					args[i] = u
				}
			}
			out, err := scout(t, args...)
			if err != nil {
				t.Fatal(err)
			}
			for s := range strings.SplitSeq(tc.has, "|") {
				if !strings.Contains(out, s) {
					t.Errorf("no %q in %.600q", s, out)
				}
			}
			for s := range strings.SplitSeq(tc.hasNot, "|") {
				if s != "" && strings.Contains(out, s) {
					t.Errorf("%q in %.600q", s, out)
				}
			}
		})
	}

	jpg := filepath.Join(t.TempDir(), "page.JPG")
	if out, err := scout(t, "screenshot", u, jpg, "-viewport", "100x80"); err != nil || !strings.HasPrefix(out, "wrote "+jpg) {
		t.Error(out, err)
	}
	if data, _ := os.ReadFile(jpg); !bytes.HasPrefix(data, []byte("\xff\xd8")) {
		t.Errorf("not a JPEG: %.10q", data)
	}
}

// TestUsage: a mistake says what to do instead, and nothing runs.
func TestUsage(t *testing.T) {
	for args, want := range map[string]string{
		"nosuch":                     "unknown command",
		"help nosuch":                "unknown command",
		"text":                       "usage: scout text PAGE",
		"text a.test b.test":         "usage: scout text PAGE",
		"eval a.test":                "usage: scout eval PAGE EXPRESSION",
		"eval a.test 1 -no-js":       "drop -no-js",
		"text a.test -full":          "not defined: -full (see scout help text)",
		"text a.test -wait 5":        "such as 2s",
		"text a.test -wait -1s":      "such as 2s",
		"text a.test -viewport 10":   "1280x800",
		"text a.test -timezone x/y":  "-timezone",
		"text a.test -log loud":      "-log",
		"text nofile":                "neither a URL nor a file",
		"screenshot a.test b.test":   "want a .png",
		"screenshot a.test -o x.png": "screenshot PAGE page.png",
		"text a.test -until load":    "use -wait",
		"text a.test -wait-for p":    "use -wait SELECTOR",
		"mcp -port 8931":             "scout mcp 8931",
		"cdp -addr=127.0.0.1:9222":   "scout cdp 127.0.0.1:9222",
		"cdp 127.0.0.1":              "want a port or HOST:PORT",
		"driver 1 2":                 "usage: scout driver [ADDRESS]",
	} {
		out, err := scout(t, strings.Fields(args)...)
		var usage usageError
		if !errors.As(err, &usage) || !strings.Contains(err.Error(), want) || out != "" {
			t.Errorf("scout %s: %v, want %q (printed %q)", args, err, want, out)
		}
	}
}

func TestHelp(t *testing.T) {
	all, err := scout(t)
	if again, err2 := scout(t, "--help"); err != nil || err2 != nil || again != all {
		t.Fatal("scout and scout --help differ:", err, err2)
	}
	for _, c := range commands {
		if !strings.Contains(all, "\n  "+c.name+" "+c.args+" ") {
			t.Errorf("scout help has no %s:\n%s", c.name, all)
		}
		help, err := scout(t, "help", c.name)
		if short, err2 := scout(t, c.name, "-h"); err != nil || err2 != nil || short != help {
			t.Error(c.name, "-h differs from its help:", err, err2)
		}
		_, groups, _ := c.flags()
		seen := map[string]bool{}
		for _, g := range groups {
			g.fs.VisitAll(func(f *flag.Flag) {
				if seen[f.Name] || renamed[f.Name] != "" {
					t.Errorf("%s: -%s twice, or gone", c.name, f.Name)
				}
				seen[f.Name] = true
				if strings.Count(help, "\n  -"+f.Name+" ") != 1 {
					t.Errorf("%s: no help on -%s", c.name, f.Name)
				}
			})
		}
		if c.serves == seen["wait"] {
			t.Errorf("%s: -wait %t", c.name, seen["wait"])
		}
	}
}

func TestListen(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	for _, args := range [][]string{nil, {"0"}, {"localhost:0"}, {"0.0.0.0:0"}} {
		logs.Reset()
		ln, err := listen(log, args, "127.0.0.1:0")
		if err != nil {
			t.Fatal(args, err)
		}
		public := len(args) > 0 && strings.HasPrefix(args[0], "0.")
		if local := strings.HasPrefix(ln.Addr().String(), "127.0.0.1:"); local == public || strings.Contains(logs.String(), "non-loopback") != public {
			t.Errorf("%v: at %s, logs %q", args, ln.Addr(), &logs)
		}
		ln.Close()
	}
}

func TestWaitFlag(t *testing.T) {
	w := waitFlag{until: "dcl"}
	for _, v := range []string{"idle", "1.5s", "main > .item, #x"} {
		if err := w.Set(v); err != nil {
			t.Error(v, err)
		}
	}
	if (w != waitFlag{until: "idle", time: 1500 * time.Millisecond, selector: "main > .item, #x"}) {
		t.Errorf("%+v", w)
	}
}
