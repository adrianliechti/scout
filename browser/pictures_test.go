package browser

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

var pictureAttrs = regexp.MustCompile(`data-size=(\d+)x(\d+) data-differ=(\d+)`)

// TestPicturesAsChrome compares pictures of the pages in testdata/pictures
// with Chrome's (chrome.mjs there takes them).
func TestPicturesAsChrome(t *testing.T) {
	files, err := filepath.Glob("testdata/pictures/*.html")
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
			f, err := os.Open(strings.TrimSuffix(file, ".html") + ".png")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			want, err := png.Decode(f)
			if err != nil {
				t.Fatal(err)
			}
			m := pictureAttrs.FindStringSubmatch(string(src))
			if m == nil {
				t.Fatal("no data-size and data-differ")
			}
			w, _ := strconv.Atoi(m[1])
			h, _ := strconv.Atoi(m[2])
			most, _ := strconv.Atoi(m[3])
			_, p := newTestPage(t)
			p.SetViewport(w, h)
			p.SetDeviceScaleFactor(1)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := p.SetContent(ctx, string(src)); err != nil {
				t.Fatal(err)
			}
			got, err := p.ScreenshotImage(ctx, ScreenshotOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got.Bounds() != want.Bounds() {
				t.Fatalf("size %v, want %v", got.Bounds(), want.Bounds())
			}
			n, first := 0, ""
			for y := range h {
				for x := range w {
					r0, g0, b0, _ := got.At(x, y).RGBA()
					r1, g1, b1, _ := want.At(x, y).RGBA()
					d := max(r0, r1) - min(r0, r1) + max(g0, g1) - min(g0, g1) + max(b0, b1) - min(b0, b1)
					if d>>8 <= 48 {
						continue
					}
					if n++; first == "" {
						first = strconv.Itoa(x) + "," + strconv.Itoa(y)
					}
				}
			}
			t.Logf("%d pixels differ", n)
			if n > most {
				t.Errorf("%d pixels differ, the first at %s; at most %d may", n, first, most)
			}
		})
	}
}
