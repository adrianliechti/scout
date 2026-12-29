package office

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	_ "image/gif"  // sizes of pictures
	_ "image/jpeg" // sizes of pictures
	_ "image/png"  // sizes of pictures
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// Document is an open document. Its pages are made one at a time, with
// Load, so that a long presentation shows its first slide right away.
type Document struct {
	Kind                   Kind
	Title, Author, Subject string
	// Pages are the slides of a presentation or the sheets of a workbook.
	// A text document has none: layout makes them, from Runs.
	Pages []Page
	Runs  []*Run

	pack   *pack
	theme  *theme
	ids    int
	images []string // parts
	imageN map[string]int
	jump   func(part string) string // the fragment of a slide or a sheet
	load   func(i int) []*html.Node
}

// Page is a slide or a sheet: its size at 100% in CSS pixels, 0 for what
// its contents need.
type Page struct {
	Name          string
	Width, Height float64
}

// Open reads the main parts of a document. The reader is to stay open as
// long as the document is used.
func Open(ctx context.Context, r io.ReaderAt, size int64) (*Document, error) {
	p, err := openPack(ctx, r, size)
	if err != nil {
		return nil, err
	}
	main := p.related("", "officeDocument")
	if main == "" {
		return nil, p.fail()
	}
	d := &Document{pack: p, imageN: map[string]int{}}
	if core := p.xml(p.related("", "core-properties")); core != nil {
		d.Title = strings.TrimSpace(clean(core.child("title").textOr("")))
		d.Author = strings.TrimSpace(clean(core.child("creator").textOr("")))
		d.Subject = strings.TrimSpace(clean(core.child("subject").textOr("")))
	}
	switch t := p.contentType(main); {
	case strings.Contains(t, "wordprocessingml") || strings.Contains(t, "ms-word"):
		d.Kind, err = Word, d.openWord(main)
	case strings.Contains(t, "presentationml") || strings.Contains(t, "ms-powerpoint"):
		d.Kind, err = PowerPoint, d.openSlides(main)
	case strings.Contains(t, "spreadsheetml") || strings.Contains(t, "ms-excel") && !strings.Contains(t, "binary"):
		d.Kind, err = Excel, d.openSheets(main)
	default:
		return nil, ErrFormat
	}
	if err == nil {
		err = p.err
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	return d, nil
}

// Load returns the contents of a page.
func (d *Document) Load(ctx context.Context, i int) ([]*html.Node, error) {
	if d.load == nil || i < 0 || i >= len(d.Pages) {
		return nil, ErrFormat
	}
	d.pack.ctx = ctx
	n := d.load(i)
	if d.pack.err != nil {
		return nil, d.pack.err
	}
	return n, ctx.Err()
}

// ImageScheme is that of the URLs pictures have in the elements: they name
// a picture of the document and are never fetched.
const ImageScheme = "office-image:"

var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".jpe": "image/jpeg", ".gif": "image/gif", ".bmp": "image/bmp", ".webp": "image/webp", ".svg": "image/svg+xml", ".avif": "image/avif"}

// image returns the URL of a picture a part refers to, "" when there is
// none that Scout can show.
func (d *Document) image(part, id string) string {
	r, ok := d.pack.relations(part)[id]
	if !ok || r.external || !d.pack.has(r.target) || imageTypes[strings.ToLower(path.Ext(r.target))] == "" {
		return ""
	}
	n, ok := d.imageN[r.target]
	if !ok {
		n = len(d.images)
		d.images = append(d.images, r.target)
		d.imageN[r.target] = n
	}
	return ImageScheme + strconv.Itoa(n)
}

// Image returns a picture by its URL.
func (d *Document) Image(ctx context.Context, src string) (data []byte, contentType string) {
	n, err := strconv.Atoi(strings.TrimPrefix(src, ImageScheme))
	if err != nil || n < 0 || n >= len(d.images) {
		return nil, ""
	}
	d.pack.ctx = ctx
	return d.pack.bytes(d.images[n]), imageTypes[strings.ToLower(path.Ext(d.images[n]))]
}

// imageSize returns how large a picture is by its pixels and resolution, in
// CSS pixels.
func (d *Document) imageSize(src string) (w, h float64) {
	n, _ := strconv.Atoi(strings.TrimPrefix(src, ImageScheme))
	if n >= len(d.images) {
		return 0, 0
	}
	r := d.pack.open(d.images[n])
	if r == nil {
		return 0, 0
	}
	defer r.Close()
	head := make([]byte, 4096)
	k, _ := io.ReadFull(r, head)
	head = head[:k]
	c, _, err := image.DecodeConfig(io.MultiReader(bytes.NewReader(head), r))
	if err != nil {
		return 0, 0
	}
	x, y := resolution(head)
	return float64(c.Width) * 96 / x, float64(c.Height) * 96 / y
}

// resolution returns the dots per inch a PNG or JPEG states, or 96.
func resolution(b []byte) (x, y float64) {
	if i := bytes.Index(b, []byte("pHYs")); i > 0 && len(b) >= i+13 && bytes.HasPrefix(b, []byte("\x89PNG")) && b[i+12] == 1 {
		x = float64(binary.BigEndian.Uint32(b[i+4:])) * 0.0254
		y = float64(binary.BigEndian.Uint32(b[i+8:])) * 0.0254
	} else if len(b) >= 18 && b[0] == 0xff && b[1] == 0xd8 && string(b[6:10]) == "JFIF" {
		x, y = float64(binary.BigEndian.Uint16(b[14:])), float64(binary.BigEndian.Uint16(b[16:]))
		switch b[13] {
		case 1:
		case 2:
			x, y = x*2.54, y*2.54
		default:
			x = 0
		}
	}
	if !(x >= 10 && y >= 10 && x <= 10000 && y <= 10000) {
		return 96, 96
	}
	return x, y
}
