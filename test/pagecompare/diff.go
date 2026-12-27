package main

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"github.com/adrianliechti/scout/internal/wire"
)

// ---------------------------------------------------------------------------
// Pixels

// pixelDiff compares two screenshots. A pixel differs when a channel differs
// by more than tol (anti-aliasing and font hinting stay under it); pixels
// that only one image has differ too. It returns the share of differing
// pixels and a composite: scout | Chrome | differences (in red over a faded
// Chrome).
func pixelDiff(scoutPNG, chromePNG []byte, tol int) (float64, image.Image, error) {
	a, err := png.Decode(bytes.NewReader(scoutPNG))
	if err != nil {
		return 0, nil, fmt.Errorf("scout screenshot: %v", err)
	}
	b, err := png.Decode(bytes.NewReader(chromePNG))
	if err != nil {
		return 0, nil, fmt.Errorf("chrome screenshot: %v", err)
	}
	ab, bb := a.Bounds(), b.Bounds()
	w := max(ab.Dx(), bb.Dx())
	h := max(ab.Dy(), bb.Dy())
	const gap, header = 8, 20
	out := image.NewRGBA(image.Rect(0, 0, 3*w+2*gap, h+header))
	draw.Draw(out, out.Bounds(), image.NewUniform(color.RGBA{0x55, 0x55, 0x55, 0xff}), image.Point{}, draw.Src)
	panel := func(i int) image.Point { return image.Pt(i*(w+gap), header) }
	draw.Draw(out, ab.Sub(ab.Min).Add(panel(0)), a, ab.Min, draw.Src)
	draw.Draw(out, bb.Sub(bb.Min).Add(panel(1)), b, bb.Min, draw.Src)
	diffs := 0
	d := panel(2)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			inA := x < ab.Dx() && y < ab.Dy()
			inB := x < bb.Dx() && y < bb.Dy()
			var pa, pb color.RGBA
			if inA {
				pa = rgba(a.At(ab.Min.X+x, ab.Min.Y+y))
			}
			if inB {
				pb = rgba(b.At(bb.Min.X+x, bb.Min.Y+y))
			}
			same := inA && inB && near(pa, pb, tol)
			if !same {
				diffs++
				out.SetRGBA(d.X+x, d.Y+y, color.RGBA{0xe0, 0x10, 0x30, 0xff})
				continue
			}
			// faded Chrome
			g := uint8((int(pb.R)*3+int(pb.G)*6+int(pb.B))/10/4 + 0xbf)
			out.SetRGBA(d.X+x, d.Y+y, color.RGBA{g, g, g, 0xff})
		}
	}
	label(out, 4, 14, "scout")
	label(out, w+gap+4, 14, "Chrome")
	share := float64(diffs) / float64(w*h)
	label(out, 2*(w+gap)+4, 14, fmt.Sprintf("differences: %.1f%% of pixels", share*100))
	return share, out, nil
}

func rgba(c color.Color) color.RGBA {
	r, g, b, _ := c.RGBA()
	return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), 0xff}
}

func near(a, b color.RGBA, tol int) bool {
	abs := func(v int) int {
		if v < 0 {
			return -v
		}
		return v
	}
	return abs(int(a.R)-int(b.R)) <= tol && abs(int(a.G)-int(b.G)) <= tol && abs(int(a.B)-int(b.B)) <= tol
}

func label(img *image.RGBA, x, y int, s string) {
	dr := &font.Drawer{Dst: img, Src: image.White, Face: basicfont.Face7x13, Dot: fixed.P(x, y)}
	dr.DrawString(s)
}

// ---------------------------------------------------------------------------
// Element boxes

type elem struct {
	Lines  int               `json:"lines"`
	Hidden bool              `json:"hidden"`
	View   bool              `json:"view"`
	Path   string            `json:"p"`
	Tag    string            `json:"t"`
	Sel    string            `json:"s"`
	Rect   [4]float64        `json:"r"` // x, y, width, height in document coordinates
	Style  map[string]string `json:"st"`
}

func parseDump(s string) ([]elem, error) {
	var es []elem
	if err := json.Unmarshal([]byte(s), &es, wire.Decode); err != nil {
		return nil, err
	}
	return es, nil
}

// boxDiff is one element whose box differs from Chrome's in a way its
// parent does not explain: its size, or its offset within its parent.
type boxDiff struct {
	e, c   elem
	depth  int
	score  float64 // the largest of the four differences
	styles []string
}

// diffBoxes matches elements by their path from <body> and returns, in
// document order, those whose size or position relative to the parent
// differs by more than tol CSS px. Elements whose tag differs (the DOMs
// diverged) are skipped with their subtrees and counted in mismatched.
func diffBoxes(scout, chrome []elem, tol float64) (diffs []boxDiff, mismatched, missing int) {
	cm := make(map[string]elem, len(chrome))
	for _, e := range chrome {
		cm[e.Path] = e
	}
	pm := make(map[string]elem, len(scout))
	for _, e := range scout {
		pm[e.Path] = e
	}
	var skip []string
	for _, e := range scout {
		if len(skip) > 0 && strings.HasPrefix(e.Path, skip[len(skip)-1]+"/") {
			continue
		}
		c, ok := cm[e.Path]
		if !ok {
			missing++
			continue
		}
		if c.Tag != e.Tag {
			mismatched++
			skip = append(skip, e.Path)
			continue
		}
		// Both invisible: nothing to compare.
		if e.Rect[2] == 0 && e.Rect[3] == 0 && c.Rect[2] == 0 && c.Rect[3] == 0 {
			continue
		}
		dx, dy := e.Rect[0]-c.Rect[0], e.Rect[1]-c.Rect[1]
		if i := strings.LastIndexByte(e.Path, '/'); i > 0 {
			pe, ok1 := pm[e.Path[:i]]
			pc, ok2 := cm[e.Path[:i]]
			if ok1 && ok2 {
				dx -= pe.Rect[0] - pc.Rect[0]
				dy -= pe.Rect[1] - pc.Rect[1]
			}
		}
		dw, dh := e.Rect[2]-c.Rect[2], e.Rect[3]-c.Rect[3]
		score := max(math.Abs(dx), math.Abs(dy), math.Abs(dw), math.Abs(dh))
		if score <= tol {
			continue
		}
		var styles []string
		keys := make([]string, 0, len(e.Style))
		for k := range e.Style {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if v, cv := e.Style[k], c.Style[k]; v != cv && !ignoreStyleDiff(k, v, cv, tol) {
				styles = append(styles, fmt.Sprintf("%s: %s ≠ %s", k, v, cv))
			}
		}
		diffs = append(diffs, boxDiff{e: e, c: c, depth: strings.Count(e.Path, "/"), score: score, styles: styles})
	}
	return diffs, mismatched, missing
}

// ignoreStyleDiff drops differences that follow from the layout difference
// itself (used values such as width), from fonts scout does not load, and
// lengths within tol of each other (text metrics round differently).
func ignoreStyleDiff(k, a, b string, tol float64) bool {
	switch k {
	case "width", "height", "font-family":
		return true
	}
	fa, fb := strings.Fields(a), strings.Fields(b)
	if len(fa) != len(fb) {
		return false
	}
	for i := range fa {
		if fa[i] == fb[i] {
			continue
		}
		x, err1 := strconv.ParseFloat(strings.TrimSuffix(fa[i], "px"), 64)
		y, err2 := strconv.ParseFloat(strings.TrimSuffix(fb[i], "px"), 64)
		if err1 != nil || err2 != nil || !strings.HasSuffix(fa[i], "px") || !strings.HasSuffix(fb[i], "px") || math.Abs(x-y) > tol {
			return false
		}
	}
	return true
}

func (d boxDiff) String() string {
	r := func(v [4]float64) string { return fmt.Sprintf("%g,%g %gx%g", v[0], v[1], v[2], v[3]) }
	s := fmt.Sprintf("%-*s%s %s  scout %s  chrome %s", 2*min(d.depth, 20), "", d.e.Path, d.e.Sel, r(d.e.Rect), r(d.c.Rect))
	for _, st := range d.styles {
		s += "\n" + strings.Repeat(" ", 2*min(d.depth, 20)+4) + st
	}
	return s
}
