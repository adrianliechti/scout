// Package pdf reads the static contents of PDF documents. A page has a
// list of drawing operations, text for selection and links. Coordinates
// are in points, from the top left of the cropped, rotated page.
//
// No part of a PDF is treated as markup or executed. In particular this
// package never opens another file or follows an action.
package pdf

import (
	"bytes"
	"context"
	"errors"
	"image/color"
	"math"
	"strings"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

type Document struct {
	Title, Author, Subject string
	Pages                  []Page
}

type Page struct {
	Width, Height float64
	Items         []Item
	Text          []Line
	Links         []Link
	Unreadable    bool
}

// An Item paints one of Path, Glyphs or Image, in stream order. The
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
	Glyphs    []Glyph
	Image     *Image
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
	Face *font.Font
	ID   uint16
	X, Y float64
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
	fonts    map[ref]*typeface
	programs map[*stream]*font.Font
	images   map[*stream]*Image
	cache    *imageCache
	active   map[*stream]bool
	targets  map[ref]targetPage
	named    dict

	items, glyphs, segments, lines, text, ops    int
	mappings, fontCount, annotationCount, parsed int
}

// Open reads a PDF and constructs its pages. The document can retain
// slices of data for image decoding. Callers must not modify it.
func Open(ctx context.Context, data []byte) (*Document, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(data) > 64<<20 {
		return nil, ErrLimit
	}
	if !bytes.Contains(data[:min(len(data), 1024)], []byte("%PDF-")) {
		return nil, errors.New("pdf: missing header")
	}
	f, err := readFile(ctx, data)
	if err != nil {
		return nil, err
	}
	if len(f.pages) == 0 {
		return nil, errors.New("pdf: empty page tree")
	}
	d := &decoder{
		file: f, fonts: make(map[ref]*typeface), programs: make(map[*stream]*font.Font),
		images: make(map[*stream]*Image), cache: new(imageCache),
		active: make(map[*stream]bool), targets: make(map[ref]targetPage),
	}
	doc := &Document{
		Title:   f.textString(f.info["Title"]),
		Author:  f.textString(f.info["Author"]),
		Subject: f.textString(f.info["Subject"]),
		Pages:   make([]Page, len(f.pages)),
	}
	// Link destinations may point forwards to pages with different
	// crop boxes, rotations or user units.
	matrices := make([]layout.Xform, len(f.pages))
	for i, p := range f.pages {
		page := &doc.Pages[i]
		m, err := page.geometry(f, p)
		if err != nil {
			return nil, err
		}
		matrices[i] = m
		if p.ref.id > 0 {
			d.targets[p.ref] = targetPage{i + 1, m, page.Height}
		}
	}
	for i, p := range f.pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page := &doc.Pages[i]
		in := interpreter{decoder: d, page: page, res: p.resources, state: initialState(matrices[i])}
		in.annotations(p.dict["Annots"])
		data, err := f.pageContent(p)
		if err != nil {
			page.Unreadable = true
		}
		if len(data) > 0 {
			if err := d.walk(data, in.execute); err != nil {
				return nil, err
			}
		}
		in.finishLine()
		page.readingOrder()
		if f.err != nil {
			return nil, f.err
		}
	}
	return doc, ctx.Err()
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
