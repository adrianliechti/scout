package main

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/engine"
)

func testCapture() *engine.Capture {
	img := image.NewRGBA(image.Rect(0, 0, 200, 300))
	for y := range 300 {
		for x := range 200 {
			img.SetRGBA(x, y, color.RGBA{uint8(x), uint8(y), uint8(x ^ y), 255})
		}
	}
	img.SetRGBA(0, 0, color.RGBA{}) // (transparent: white in the PDF)
	return &engine.Capture{Image: img, Scale: 2, Title: "Tést (1)", URL: "https://example.com/a",
		Links: []engine.Link{
			{X: 10, Y: 20, W: 30, H: 10, URL: "https://example.com/é?q=(x)", Target: -1},
			{X: 0, Y: 100, W: 50, H: 10, Target: 140},
			{X: 0, Y: 200, W: 50, H: 10, URL: "https://example.com/off", Target: -1}, // (below the page)
		}}
}

// TestPDF writes the PDF of a page and reads it back: its cross-reference
// table, its page, its picture (every pixel) and its links.
func TestPDF(t *testing.T) {
	c := testCapture()
	var buf bytes.Buffer
	if err := writePDF(&buf, c, time.Date(2026, 12, 20, 10, 30, 0, 0, time.FixedZone("", 3600))); err != nil {
		t.Fatal(err)
	}
	pdf := buf.String()
	if !strings.HasPrefix(pdf, "%PDF-1.4\n") || !strings.HasSuffix(pdf, "%%EOF\n") {
		t.Fatal("not a PDF")
	}
	// every object is where the table says
	start, _ := strconv.Atoi(regexp.MustCompile(`startxref\n(\d+)`).FindStringSubmatch(pdf)[1])
	if !strings.HasPrefix(pdf[start:], "xref\n0 9\n") {
		t.Fatalf("xref at %d: %q", start, pdf[start:start+20])
	}
	for i, m := range regexp.MustCompile(`(\d{10}) 00000 n `).FindAllStringSubmatch(pdf[start:], -1) {
		off, _ := strconv.Atoi(m[1])
		if want := strconv.Itoa(i+1) + " 0 obj"; !strings.HasPrefix(pdf[off:], want) {
			t.Errorf("object %d at %d: %q", i+1, off, pdf[off:off+10])
		}
	}
	// 100 x 150 CSS px: 75 x 112.5 pt
	for _, want := range []string{
		"/MediaBox [0 0 75 112.5]",
		"/Annots [ 7 0 R 8 0 R ]",
		"/Title <FEFF005400E9007300740020002800310029>",
		"/CreationDate (D:20261220103000+01'00')",
		"/Rect [7.5 90 30 97.5]",
		"/URI (https://example.com/%C3%A9?q=\\(x\\))",
		"/Dest [3 0 R /XYZ 0 7.5 null]",
	} {
		if !strings.Contains(pdf, want) {
			t.Errorf("no %s", want)
		}
	}
	if strings.Contains(pdf, "/off") {
		t.Error("a link below the page")
	}
	// the picture: its rows are a PNG's
	m := regexp.MustCompile(`/Length (\d+) >>\nstream\n`).FindStringSubmatchIndex(pdf)
	n, _ := strconv.Atoi(pdf[m[2]:m[3]])
	got, err := png.Decode(bytes.NewReader(pngFile(200, 300, []byte(pdf[m[1]:m[1]+n]))))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []image.Point{{0, 0}, {1, 0}, {199, 299}, {57, 133}} {
		r, g, b, _ := got.At(p.X, p.Y).RGBA()
		want := c.Image.RGBAAt(p.X, p.Y)
		if uint8(r>>8) != want.R || uint8(g>>8) != want.G || uint8(b>>8) != want.B {
			t.Errorf("pixel %v: %d,%d,%d, want %v", p, r>>8, g>>8, b>>8, want)
		}
	}
	if c.Image.RGBAAt(0, 0) != (color.RGBA{255, 255, 255, 255}) {
		t.Error("a transparent pixel is not white")
	}
}

// pngFile makes a PNG file of 8-bit RGB rows as PNG compresses them.
func pngFile(w, h int, idat []byte) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(typ string, data []byte) {
		binary.Write(&b, binary.BigEndian, uint32(len(data)))
		b.WriteString(typ)
		b.Write(data)
		binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr, uint32(w))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(h))
	ihdr[8], ihdr[9] = 8, 2
	chunk("IHDR", ihdr)
	chunk("IDAT", idat)
	chunk("IEND", nil)
	return b.Bytes()
}

// A page longer than readers take scales the PDF's units (UserUnit).
func TestPDFLongPage(t *testing.T) {
	c := &engine.Capture{Image: image.NewRGBA(image.Rect(0, 0, 100, 40000)), Scale: 1}
	var buf bytes.Buffer
	if err := writePDF(&buf, c, time.Now()); err != nil {
		t.Fatal(err)
	}
	pdf := buf.String()
	// 40000 px: 30000 pt, past 14400 pt
	if !strings.HasPrefix(pdf, "%PDF-1.6") || !strings.Contains(pdf, "/MediaBox [0 0 36 14400]") || !strings.Contains(pdf, "/UserUnit 2.083") {
		t.Errorf("long page: %s", pdf[:300])
	}
}

// Reopen a Scout export through the browser at the original scale. This
// exercises the image predictor, the point-to-pixel conversion and links
// that target a position within the same sheet.
func TestViewPDFExport(t *testing.T) {
	capture := testCapture()
	filename := filepath.Join(t.TempDir(), "capture #1.PDF")
	if err := writeExport(filename, capture, time.Now()); err != nil {
		t.Fatal(err)
	}
	a, shutdown := application("", nil)
	defer shutdown()
	a.pickDocument(t.Context(), "", func(opts shell.FilePickerOptions) ([]string, error) {
		if opts.Multiple || !slices.Contains(opts.Extensions, "pdf") || !slices.Contains(opts.Extensions, "docx") {
			t.Fatalf("unexpected picker options %+v", opts)
		}
		return []string{filename}, nil
	})
	raw := a.firstURL("")
	if !strings.HasSuffix(raw, "/capture%20%231.PDF") || !a.documents.allowed(raw) {
		t.Fatalf("selected document = %q", raw)
	}
	p := a.browser.NewPage()
	if err := p.Navigate(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
	img, err := p.ScreenshotImage(t.Context(), browser.ScreenshotOptions{Selector: "section", Scale: capture.Scale})
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != capture.Image.Bounds() || !bytes.Equal(img.Pix, capture.Image.Pix) {
		t.Fatalf("rendered sheet %v differs from exported picture %v", img.Bounds(), capture.Image.Bounds())
	}
	if err := p.Do(func(c *browser.Context) {
		v, err := c.Evaluate(`document.title + " " + document.querySelector('a[href^="#"]').hash`)
		if err != nil || v.String() != capture.Title+" #page=1&top=105.00" {
			t.Errorf("title and destination = %v, %v", v, err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	// Reloading or opening a page link in a fresh tab uses the same file.
	if err := a.browser.NewPage().Navigate(t.Context(), raw+"#page=1&top=105.00"); err != nil {
		t.Fatalf("opening a location within the selected file: %v", err)
	}
}

// An export takes the format of its file name's extension, and replaces
// the file only once it is written.
func TestWriteExport(t *testing.T) {
	dir := t.TempDir()
	for name, magic := range map[string]string{"a.pdf": "%PDF-", "a.PNG": "\x89PNG", "a.jpg": "\xff\xd8\xff", "a.jpeg": "\xff\xd8\xff", "a.other": "\x89PNG"} {
		path := filepath.Join(dir, name)
		if err := writeExport(path, testCapture(), time.Now()); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(path)
		if !bytes.HasPrefix(data, []byte(magic)) {
			t.Errorf("%s: %q", name, data[:min(8, len(data))])
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 5 {
		t.Errorf("left %d files", len(entries))
	}
	if err := writeExport(filepath.Join(dir, "missing", "a.pdf"), testCapture(), time.Now()); err == nil {
		t.Error("wrote into a missing folder")
	}
}

func TestExportName(t *testing.T) {
	for _, c := range [][3]string{
		{"Go: the language / docs", "https://go.dev/", "Go- the language - docs"},
		{"  ", "https://www.example.com/x", "www.example.com"},
		{"", "", "Page"},
		{"...", "", "Page"},
		{"a\tb\nc", "", "a b c"},
		{strings.Repeat("é", 120), "", strings.Repeat("é", 100)},
	} {
		if got := exportName(c[0], c[1]); got != c[2] {
			t.Errorf("exportName(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}
