package engine

import (
	"encoding/json"
	"image"
	"image/color"
	"math"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/layout"
)

// FrameHeader is the JSON line that starts each packet EncodeFrame writes,
// in the format app/desktop/web/page.js reads: page metrics, and in canvas
// mode the layer geometry, followed by the pixels of each patch.
type FrameHeader struct {
	ScrollState
	Native, Fullscreen                     bool
	Reset, LayersChanged, ScrollersChanged bool
	UserScrollX, UserScrollY               bool
	Width, Height, Scale                   float64
	Background                             color.NRGBA
	Layers                                 []layer
	Drops                                  []browser.TileRef
	Updates                                []update
	Scrollers                              []browser.Scroller
}

type layer struct {
	ID     int
	Kind   browser.LayerKind
	TileY  int     `json:",omitempty"` // offset of the document grid in device pixels
	Sticky *sticky `json:",omitempty"`
}

type sticky struct {
	Rect, Container layout.Rect
	Width, Height   float64
	Inset           [4]*float64 // auto is NaN in layout, null in JSON
}

type update struct {
	browser.TileRef
	Left, Top float64         // CSS px within the layer
	W, H      float64         `json:",omitzero"` // CSS px the canvas is scaled to, unless its pixels are device px
	Size      image.Point     // canvas dimensions, device px
	Area      image.Rectangle // patch within the canvas, device px
}

// EncodeFrame encodes a compositor frame for the window as one binary
// message. Native leaves the pixels and layers out: the window presents
// them itself and needs the document and scroll metrics only.
func EncodeFrame(f browser.CompositorFrame, s ScrollState, native bool) ([]byte, error) {
	header := FrameHeader{
		ScrollState: s, Reset: f.Reset, LayersChanged: f.LayersChanged, ScrollersChanged: f.ScrollersChanged,
		UserScrollX: f.UserScrollX, UserScrollY: f.UserScrollY,
		Width: f.Width, Height: f.Height, Scale: f.Scale, Background: f.Background,
		Native: native, Fullscreen: f.Fullscreen, Scrollers: f.Scrollers,
	}
	if native {
		// The web view needs document and scroll metrics only.
		header.LayersChanged = false
		line, err := json.Marshal(header)
		return append(line, '\n'), err
	}
	header.Drops = f.Drops
	for _, l := range f.Layers {
		node := layer{ID: l.ID, Kind: l.Kind, TileY: l.TileY}
		if l.Kind == browser.CanvasLayer { // (it moves like one of these)
			node.Kind = browser.DocumentLayer
			if l.Fixed {
				node.Kind = browser.FixedLayer
			}
		}
		if l.Kind == browser.StickyLayer {
			c := l.Sticky
			node.Sticky = &sticky{Rect: c.Rect, Container: c.Container, Width: c.Width, Height: c.Height}
			for i, inset := range c.Inset {
				if !math.IsNaN(inset) {
					node.Sticky.Inset[i] = &inset
				}
			}
		}
		header.Layers = append(header.Layers, node)
	}
	var size int
	add := func(u update, img *image.RGBA) {
		if img != nil {
			u.Area = img.Bounds()
			size += 4 * u.Area.Dx() * u.Area.Dy()
		}
		header.Updates = append(header.Updates, u)
	}
	for _, t := range f.Tiles {
		left, top := float64(t.X*f.TileSize)/f.Scale, float64(t.Y*f.TileSize)/f.Scale
		add(update{TileRef: t.TileRef, Left: left, Top: top, Size: t.Size}, t.Image)
	}
	for _, c := range f.Contents {
		u := update{TileRef: browser.TileRef{Layer: c.Layer}, Left: c.X, Top: c.Y, W: c.W, H: c.H}
		if c.Image != nil {
			u.Size = c.Image.Bounds().Size()
		}
		add(u, c.Patch())
	}

	line, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	packet := make([]byte, 0, len(line)+1+size)
	packet = append(append(packet, line...), '\n')
	for _, t := range f.Tiles {
		packet = appendPixels(packet, t.Image)
	}
	for _, c := range f.Contents {
		if patch := c.Patch(); patch != nil {
			packet = appendPixels(packet, patch)
		}
	}
	return packet, nil
}

// ImageData expects tightly packed, unpremultiplied RGBA. Most pixels
// are opaque and can be copied as they are.
func appendPixels(dst []byte, src *image.RGBA) []byte {
	for y := range src.Rect.Dy() {
		start := len(dst)
		i := y * src.Stride
		dst = append(dst, src.Pix[i:i+4*src.Rect.Dx()]...)
		for j := start; j < len(dst); j += 4 {
			a := int(dst[j+3])
			if a != 255 && a != 0 {
				for k := range 3 {
					dst[j+k] = byte(min(255, (255*int(dst[j+k])+a/2)/a)) // (a WebGL canvas may have more color than alpha)
				}
			}
		}
	}
	return dst
}
