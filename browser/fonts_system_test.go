package browser

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/layout/font"
	"github.com/adrianliechti/scout/layout/layouttest"
)

func init() { layouttest.UseReferenceFonts() }

// TestSystemFonts sets text in fonts that are installed, with
// Options.SystemFonts, in a process of its own: scout looks for them once.
func TestSystemFonts(t *testing.T) {
	const env = "SCOUT_TEST_FONTS"
	dir := os.Getenv(env)
	if dir == "" {
		dir = t.TempDir()
		b := testFont(t, "LiberationMono-Regular")
		wide := func(s string) string { return "\x00" + strings.Join(strings.Split(s, ""), "\x00") }
		for _, enc := range []func(string) string{func(s string) string { return s }, wide} {
			b = bytes.ReplaceAll(b, []byte(enc("Liberation")), []byte(enc("Avenir Nxt")))
			b = bytes.ReplaceAll(b, []byte(enc("Mono")), []byte(enc("Wide"))) // (a name that tells nothing)
		}
		if err := os.WriteFile(filepath.Join(dir, "a.ttf"), b, 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestSystemFonts$", "-test.v")
		cmd.Env = append(os.Environ(), env+"="+dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	font.SystemFontDirs = []string{dir}
	for _, system := range []bool{false, true} {
		b := New(Options{SystemFonts: system})
		defer b.Close()
		p := b.NewPage()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := p.SetContent(ctx, `<!DOCTYPE html><style>
			@font-face { font-family: Local; src: local("Avenir Nxt Wide") }
			span { font-size: 20px }</style>
			<span style="font-family: 'avenir nxt wide'">iiii</span>
			<span style="font-family: 'No Such', 'Avenir Nxt Wide', serif">iiii</span>
			<span style="font-family: Arial, 'Avenir Nxt Wide'">iiii</span>
			<span style="font-family: Roboto">iiii</span>
			<span style="font-family: sans-serif">iiii</span>
			<span style="font-family: serif">iiii</span>
			<span>iiii</span>
			<span style="font-family: 'Liberation Sans', 'Avenir Nxt Wide', serif">iiii</span><canvas></canvas>`); err != nil {
			t.Fatal(err)
		}
		got := eval(t, p, `(() => {
			const x = document.querySelector('canvas').getContext('2d');
			return [...document.querySelectorAll('span')].map(e => {
				x.font = '20px ' + getComputedStyle(e).fontFamily;
				return e.getBoundingClientRect().width.toFixed(1) + '/' + x.measureText('iiii').width.toFixed(1);
			}).join(' ');
		})()`)
		// Wide's i is 0.6 em, Arial's 0.222, Times' 0.278
		want := "22.2/22.2 22.2/22.2 17.8/17.8 17.8/17.8 17.8/17.8 22.2/22.2 22.2/22.2 17.8/17.8"
		if system {
			want = "48.0/48.0 48.0/48.0 17.8/17.8 22.2/22.2 17.8/17.8 22.2/22.2 22.2/22.2 48.0/48.0"
		}
		if got != want {
			t.Errorf("SystemFonts %v: %s, want %s", system, got, want)
		}
		if system {
			eval(t, p, `document.fonts.load('20px Local').then(f => { res = String(f.map(f => f.status)) })`)
			waitResult(t, p, "loaded\n")
		}
	}
}
