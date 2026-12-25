// Package pdf reads the static contents of PDF documents. A page has a
// list of drawing operations, text for selection and links. Coordinates
// are in points, from the top left of the cropped, rotated page.
//
// No part of a PDF is treated as markup or executed. In particular this
// package never opens another file or follows an action.
package pdf

import (
	"context"
	"errors"
	"image/color"
	"io"
	"math"
	"strings"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

type Document struct {
	Title, Author, Subject string
	Pages                  []Page
	pending                *decoder
}

type Page struct {
	Width, Height float64
	Items         []Item
	Text          []Line
	Links         []Link
	Unreadable    bool
}

// An Item paints a path, glyphs, image or transparency group. The
// transform takes path coordinates, ems (y down), or the unit image
// square (y down), respectively, to the page. Bounds includes the stroke.
type Item struct {
	Bounds    layout.Rect
	Transform layout.Xform
	Clip      *Clip
	Fill      color.NRGBA
	Stroke    *Stroke
	Path      []Segment
	EvenOdd   bool
	Rectangle bool // axis-aligned, unstroked fill
	Glyphs    []Glyph
	Image     *Image
	Group     []Item // painted as one object with opacity Fill.A
	Mask      *SoftMask
	Shading   *Shading
}

// A soft mask paints into a separate transparent surface. The result's
// alpha or luminosity, optionally remapped by Transfer, scales the ink.
type SoftMask struct {
	Items      []Item
	Luminosity bool
	Transfer   *[256]uint8
}

type Stroke struct {
	Color                color.NRGBA
	Width, Miter, Offset float64
	Join, Cap            uint8
	Dash                 []float64
}

// A Segment is a move ('m'), line ('l'), cubic curve ('c') or close ('h').
type Segment struct {
	Op byte
	P  [6]float64
}

// Clips share their parents across saved graphics states. A rectangular
// clip has no Path and is folded into the bounds of the next clip.
type Clip struct {
	Bounds    layout.Rect
	Parent    *Clip
	Path      []Segment
	Transform layout.Xform
	EvenOdd   bool
}

type Glyph struct {
	Face    *font.Font
	ID      uint16
	X, Y    float64
	Outline *Outline // a Type 3 glyph instead of a font program
}

// Outline is shared by occurrences of a glyph. Its path and bounds
// are in ems, with y increasing downwards like other font outlines.
type Outline struct {
	Path    []Segment
	Bounds  layout.Rect
	EvenOdd bool
}

// Line starts at (X,Y) on the baseline. Angle is clockwise in radians.
type Line struct {
	Text                     string
	X, Y, Width, Size, Angle float64
}

type Link struct {
	Rect layout.Rect
	URI  string
	Page int     // 1-based destination in this document, 0 for a URI
	Top  float64 // offset down the destination page in points
}

// Account for the work of repeated forms and strings separately from
// limits on the size of any one stream or on all the streams of a file.
const (
	maxItems    = 250_000
	maxGlyphs   = 2_000_000
	maxLines    = 80_000
	maxSegments = 1_000_000
	maxText     = 8 << 20
	maxSide     = 1 << 18
)

type decoder struct {
	*file
	matrices []layout.Xform
	loaded   []bool
	left     int
	fonts    map[ref]*typeface
	programs map[*stream]*font.Font
	images   map[*stream]*Image
	cache    *imageCache
	active   map[*stream]bool
	targets  map[ref]targetPage
	named    dict

	items, glyphs, segments, lines, text, ops    int
	mappings, fontCount, annotationCount, parsed int
	outlineSegments                              int
}

// Open reads a PDF and constructs its pages. The document can retain
// slices of data for image decoding. Callers must not modify it.
func Open(ctx context.Context, data []byte) (*Document, error) {
	doc, err := Index(ctx, data)
	if err != nil {
		return nil, err
	}
	for i := range doc.Pages {
		if err := doc.LoadPage(ctx, i); err != nil {
			return nil, err
		}
	}
	return doc, nil
}

// Index reads the page tree, dimensions and links, without interpreting
// any page contents. As with Open, data must remain unchanged. LoadPage
// fills in each page's drawing and text when the viewer needs them.
func Index(ctx context.Context, data []byte) (*Document, error) {
	return index(ctx, source{data: data, size: int64(len(data))})
}

// IndexReader is Index for a seekable document. Only the index and the
// objects needed by requested pages are read. The caller must keep r
// available and unchanged through the last paint, including lazy images.
func IndexReader(ctx context.Context, r io.ReaderAt, size int64) (*Document, error) {
	if r == nil || size <= 0 {
		return nil, errors.New("pdf: empty document")
	}
	return index(ctx, source{reader: r, size: size})
}

func index(ctx context.Context, src source) (*Document, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := readSource(ctx, src)
	if err != nil {
		return nil, err
	}
	if len(f.pages) == 0 {
		return nil, errors.New("pdf: empty page tree")
	}
	d := &decoder{
		file: f, fonts: make(map[ref]*typeface), programs: make(map[*stream]*font.Font),
		matrices: make([]layout.Xform, len(f.pages)), loaded: make([]bool, len(f.pages)), left: len(f.pages),
		images: make(map[*stream]*Image), cache: new(imageCache),
		active: make(map[*stream]bool), targets: make(map[ref]targetPage),
	}
	doc := &Document{
		pending: d,
		Title:   f.textString(f.info["Title"]),
		Author:  f.textString(f.info["Author"]),
		Subject: f.textString(f.info["Subject"]),
		Pages:   make([]Page, len(f.pages)),
	}
	// Link destinations may point forwards to pages with different
	// crop boxes, rotations or user units.
	for i, p := range f.pages {
		page := &doc.Pages[i]
		m, err := page.geometry(f, p)
		if err != nil {
			return nil, err
		}
		d.matrices[i] = m
		if p.ref.id > 0 {
			d.targets[p.ref] = targetPage{i + 1, m, page.Height}
		}
	}
	for i, p := range f.pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		in := interpreter{decoder: d, page: &doc.Pages[i], state: initialState(d.matrices[i])}
		in.annotations(p.dict["Annots"])
		if f.err != nil {
			return nil, f.err
		}
	}
	f.ctx = nil // a network fetch ends before scrolling begins
	return doc, ctx.Err()
}

// LoadPage reads a zero-based page once. The caller serializes loads.
// Fonts, images and the work limits belong to the whole document, in
// whatever order the pages are visited. Completed pages can be painted
// concurrently with subsequent loads.
func (doc *Document) LoadPage(ctx context.Context, i int) error {
	if i < 0 || i >= len(doc.Pages) {
		return errors.New("pdf: page index out of range")
	}
	page := &doc.Pages[i]
	d := doc.pending
	if d == nil || d.loaded[i] {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if d.err != nil {
		return d.err
	}
	d.ctx = ctx
	defer func() { d.ctx = nil }()
	p := d.pages[i]
	in := interpreter{decoder: d, page: page, res: p.resources, state: initialState(d.matrices[i]), base: d.matrices[i]}
	data, err := d.pageContent(p)
	page.Unreadable = err != nil
	if len(data) > 0 {
		if err := d.walk(data, in.execute); err != nil {
			d.err = err
		}
	}
	in.finishLine()
	if d.err == nil {
		d.err = ctx.Err()
	}
	if d.err != nil {
		page.Items, page.Text, page.Unreadable = nil, nil, true
		return d.err
	}
	page.readingOrder()
	d.loaded[i] = true
	d.left--
	if d.left == 0 {
		doc.pending = nil
	}
	return nil
}

// Decoding is cached, but a page, form or font may refer to the same
// stream many times. Charge each visit, including whitespace and comments.
func (d *decoder) walk(data []byte, visit func(operation) error) error {
	if d.err != nil {
		return d.err
	}
	if len(data) > maxDecoded-d.parsed {
		return ErrLimit
	}
	d.parsed += len(data)
	return walk(data, visit)
}

func (p *Page) bounds() layout.Rect { return layout.Rect{W: p.Width, H: p.Height} }

func (p *Page) geometry(f *file, attrs pageDict) (layout.Xform, error) {
	r := layout.Rect{W: 612, H: 792}
	if b := attrs.mediaBox; b != nil {
		r = box(*b)
	}
	if b := attrs.cropBox; b != nil {
		if c := r.Intersect(box(*b)); !c.Empty() {
			r = c
		}
	}
	unit, ok := numeric(f.resolve(attrs.dict["UserUnit"]))
	if !ok || unit <= 0 {
		unit = 1
	}
	w, h := r.W*unit, r.H*unit
	if !(w > 0 && h > 0 && w <= maxSide && h <= maxSide) {
		return layout.Xform{}, ErrLimit
	}
	p.Width, p.Height = w, h
	// Move the visible page to the origin, flip the PDF y-axis and
	// rotate clockwise. The same matrix positions ink, text and links.
	m := layout.Xform{A: unit, D: -unit, E: -r.X * unit, F: r.Bottom() * unit}
	switch (attrs.rotate + 360) % 360 {
	case 90:
		p.Width, p.Height = h, w
		m = m.Then(layout.Xform{B: 1, C: -1, E: h})
	case 180:
		m = m.Then(layout.Xform{A: -1, D: -1, E: w, F: h})
	case 270:
		p.Width, p.Height = h, w
		m = m.Then(layout.Xform{B: -1, C: 1, F: w})
	}
	return m, nil
}

func box(b [4]float64) layout.Rect {
	return layout.Rect{X: min(b[0], b[2]), Y: min(b[1], b[3]), W: math.Abs(b[2] - b[0]), H: math.Abs(b[3] - b[1])}
}

func (f *file) name(o object) name {
	n, _ := f.resolve(o).(name)
	return n
}

func (f *file) textString(o object) string {
	s, _ := f.resolve(o).(pdfString)
	if len(s) > 64<<10 {
		return ""
	}
	return strings.TrimSpace(documentString(s))
}
