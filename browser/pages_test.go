package browser

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPagesAsChrome runs the check of each page in testdata/pages and
// compares the result with Chrome's (chrome.mjs there records it).
func TestPagesAsChrome(t *testing.T) {
	files, err := filepath.Glob("testdata/pages/*.html")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".html")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			txt, err := os.ReadFile(strings.TrimSuffix(file, ".html") + ".txt")
			if err != nil {
				t.Fatal(err)
			}
			_, p := newTestPage(t)
			p.SetViewport(1000, 600)
			p.SetDeviceScaleFactor(1)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := p.SetContent(ctx, string(src)); err != nil {
				t.Fatal(err)
			}
			eval(t, p, `Promise.resolve(eval(document.getElementById('check').textContent)).then((v) => { res = v }, (e) => { res = 'error: ' + e })`)
			waitResult(t, p, string(txt))
		})
	}
}
