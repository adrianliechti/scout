package layout

import (
	"image/color"
	"math"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/hyphenate"
	"github.com/adrianliechti/scout/internal/uni"
	"github.com/adrianliechti/scout/layout/font"
)

// Styler supplies the computed style of elements. Style returns nil for an
// element that generates no box (display: none, or not rendered at all).
// Text nodes take the style of their parent.
//
// A Styler may also implement FlatTree, PseudoStyler and Scroller.
type Styler interface {
	Style(n *html.Node) *Style
}

// FlatTree lets a Styler supply the children to lay out (the flat tree, with
// shadow roots and slots resolved). Without it, layout uses n's DOM
// children.
type FlatTree interface {
	Children(n *html.Node, buf []*html.Node) []*html.Node
}

// PseudoStyler supplies the styles of generated content: ::before and
// ::after (with Style.Content or Style.ContentImage set) and ::marker.
// nil: no such box.
type PseudoStyler interface {
	PseudoStyle(n *html.Node, pseudo string) *Style
}

// TopLayer supplies the elements of the top layer that are rendered, the
// lowest first (toplayer.go).
type TopLayer interface {
	TopLayer() []*html.Node
}

// Scroller supplies the scroll offsets of scroll containers. Layout applies
// them to the positions of their contents.
type Scroller interface {
	ScrollOffset(n *html.Node) (x, y float64)
}

// Display is the display type of a box.
type Display uint8

const (
	DisplayNone Display = iota
	DisplayInline
	DisplayBlock
	DisplayInlineBlock
	DisplayListItem
	DisplayFlowRoot
	DisplayContents
	DisplayFlex
	DisplayInlineFlex
	DisplayGrid
	DisplayInlineGrid
	DisplayTable
	DisplayInlineTable
	DisplayTableRowGroup
	DisplayTableHeaderGroup
	DisplayTableFooterGroup
	DisplayTableRow
	DisplayTableCell
	DisplayTableColumnGroup
	DisplayTableColumn
	DisplayTableCaption
	// ruby (css-ruby-1, as Chrome 158 has it): a ruby container is an
	// inline box (block ruby: in a block box) whose bases pair with its
	// ruby-text annotations
	DisplayRuby
	DisplayBlockRuby
	DisplayRubyText
)

// IsInlineLevel reports whether the display's outer type is inline.
func (d Display) IsInlineLevel() bool {
	switch d {
	case DisplayInline, DisplayInlineBlock, DisplayInlineFlex, DisplayInlineGrid, DisplayInlineTable, DisplayRuby, DisplayRubyText:
		return true
	}
	return false
}

func (d Display) isTablePart() bool {
	return d >= DisplayTableRowGroup && d <= DisplayTableCaption
}

// LengthKind says how to read a Length.
type LengthKind uint8

const (
	LengthFixed      LengthKind = iota // Px + Pct% of the reference
	LengthAuto                         // auto (normal for gaps)
	LengthNone                         // none (max-width/height)
	LengthMinContent                   // min-content
	LengthMaxContent                   // max-content
	LengthFitContent                   // fit-content
	LengthContent                      // content (flex-basis)
	LengthStretch                      // stretch: the containing block's size less the margins; auto where that has none
)

// Length is a computed length: a px value plus a percentage (calc() of the
// two included), a calculation of a percentage (Calc), or a keyword.
type Length struct {
	Px, Pct float64
	Kind    LengthKind
	// ZeroPct is set when a percentage in it is 0: of an unknown reference
	// that is as unknown as any other (flex: 1 is a basis of 0%).
	ZeroPct bool
	// Calc, when set, is a math function Px + Pct can't express (min(),
	// max(), clamp() ... of a percentage): Resolve evaluates it, and Px and
	// Pct are 0.
	Calc *Calc
	// Anchor, when set, is a length with anchor() or anchor-size()
	// functions (css-anchor-position-1 §6, §7): they resolve only where
	// layout positions an absolutely positioned box against its anchors
	// (anchor.go). Elsewhere, and where an anchor is missing, a function
	// takes its fallback, or makes the length auto (invalid at computed-
	// value time).
	Anchor *AnchorExpr
}

// AnchorExpr is a length with anchor() or anchor-size() functions.
type AnchorExpr struct {
	// Eval evaluates it against a percentage basis; anchor answers each
	// function (ok false: no such anchor, or the function is not valid
	// where it is: its fallback counts then). anchor may be nil: every
	// function takes its fallback.
	Eval func(base float64, anchor func(AnchorFn) (float64, bool)) (float64, bool)
	// Text is the value it was computed from (styles compare by it).
	Text string
}

// AnchorFn is an anchor() or anchor-size() function of a length.
type AnchorFn struct {
	// Name is the anchor name (a dashed ident), "" for the box's default
	// anchor (position-anchor).
	Name string
	// Size: anchor-size(); Side is then one of the Size* dimensions.
	Size bool
	Side AnchorSide
	// Pct is the <percentage> of anchor(<percentage>) (Side AnchorPct).
	Pct float64
}

// AnchorSide is the side of anchor() or the dimension of anchor-size().
type AnchorSide uint8

const (
	AnchorTop AnchorSide = iota
	AnchorRight
	AnchorBottom
	AnchorLeft
	AnchorStart
	AnchorEnd
	AnchorSelfStart
	AnchorSelfEnd
	AnchorCenter
	AnchorInside
	AnchorOutside
	AnchorPct
	// anchor-size() dimensions; SizeAxis: none given, the axis of the
	// property
	SizeAxis
	SizeWidth
	SizeHeight
	SizeBlock
	SizeInline
	SizeSelfBlock
	SizeSelfInline
)

// Calc is a length calculated from its percentage basis.
type Calc struct {
	// Eval returns the length in px for a basis (>= 0).
	Eval func(base float64) float64
	// Text tells it apart from others: the computed value it was made from.
	Text string
}

// Px returns a length of v px.
func Px(v float64) Length { return Length{Px: v} }

// Pct returns a percentage length.
func Pct(v float64) Length { return Length{Pct: v, ZeroPct: v == 0} }

var (
	Auto       = Length{Kind: LengthAuto}
	None       = Length{Kind: LengthNone}
	MinContent = Length{Kind: LengthMinContent}
	MaxContent = Length{Kind: LengthMaxContent}
	FitContent = Length{Kind: LengthFitContent}
	Stretch    = Length{Kind: LengthStretch}
)

// IsAuto reports whether l is auto.
func (l Length) IsAuto() bool { return l.Kind == LengthAuto || l.Kind == LengthStretch }

// ofContainer reports whether l depends on the containing block's size.
func (l Length) ofContainer() bool { return l.Kind == LengthStretch || l.HasPct() }

// Fixed reports whether l is a length (not a keyword).
func (l Length) Fixed() bool { return l.Kind == LengthFixed }

// HasPct reports whether l depends on a percentage base.
func (l Length) HasPct() bool {
	return l.Kind == LengthFixed && (l.Pct != 0 || l.ZeroPct || l.Calc != nil || l.Anchor != nil)
}

// unit cuts a length to Chrome's layout units, 1/64 px.
func unit(v float64) float64 {
	if v == math.Trunc(v) {
		return v
	}
	if v < 0 {
		return math.Ceil(v*64-1e-6) / 64
	}
	return math.Floor(v*64+1e-6) / 64
}

// Resolve returns l against a percentage base; ok is false for keywords and
// for percentages of an unknown (negative) base.
func (l Length) Resolve(base float64) (float64, bool) {
	if l.Kind != LengthFixed {
		return 0, false
	}
	if l.Anchor != nil {
		if base < 0 {
			base = 0
		}
		return l.Anchor.Eval(base, nil)
	}
	if l.Calc != nil {
		if base < 0 {
			return 0, false
		}
		v := l.Calc.Eval(base)
		if math.IsNaN(v) {
			v = 0
		}
		return unit(v), true
	}
	if l.Pct == 0 && !l.ZeroPct {
		return unit(l.Px), true
	}
	if base < 0 {
		return 0, false
	}
	return unit(l.Px + l.Pct*base/100), true
}

// Or resolves l, or returns def.
func (l Length) Or(base, def float64) float64 {
	if v, ok := l.Resolve(base); ok {
		return v
	}
	return def
}

// Sides are the four sides of a box, in CSS order.
const (
	Top = iota
	Right
	Bottom
	Left
)

// Position is the position property.
type Position uint8

const (
	PositionStatic Position = iota
	PositionRelative
	PositionAbsolute
	PositionFixed
	PositionSticky
)

// Float is the float property.
type Float uint8

const (
	FloatNone Float = iota
	FloatLeft
	FloatRight
)

// Clear is the clear property.
type Clear uint8

const (
	ClearNone Clear = iota
	ClearLeft
	ClearRight
	ClearBoth
)

// Overflow is overflow-x or overflow-y.
type Overflow uint8

const (
	OverflowVisible Overflow = iota
	OverflowHidden
	OverflowClip
	OverflowScroll
	OverflowAuto
)

// IsScroll reports whether the box is a scroll container on this axis.
func (o Overflow) IsScroll() bool {
	return o == OverflowHidden || o == OverflowScroll || o == OverflowAuto
}

// Visibility is the visibility property.
type Visibility uint8

const (
	Visible Visibility = iota
	Hidden
	Collapse
)

// BorderStyle is a border-*-style.
type BorderStyle uint8

const (
	BorderNone BorderStyle = iota
	BorderHidden
	BorderSolid
	BorderDotted
	BorderDashed
	BorderDouble
	BorderGroove
	BorderRidge
	BorderInset
	BorderOutset
)

// WhiteSpace is the white-space property (collapse and wrap modes).
type WhiteSpace uint8

const (
	WhiteSpaceNormal WhiteSpace = iota
	WhiteSpaceNowrap
	WhiteSpacePre
	WhiteSpacePreWrap
	WhiteSpacePreLine
	WhiteSpaceBreakSpaces
)

func (w WhiteSpace) collapsesSpaces() bool {
	return w == WhiteSpaceNormal || w == WhiteSpaceNowrap || w == WhiteSpacePreLine
}

func (w WhiteSpace) preservesNewlines() bool {
	return !(w == WhiteSpaceNormal || w == WhiteSpaceNowrap)
}

func (w WhiteSpace) wraps() bool { return w != WhiteSpaceNowrap && w != WhiteSpacePre }

// text-box-trim sides
const (
	TrimStart uint8 = 1 << iota
	TrimEnd
)

// TextEdge is a metric of text-box-edge: the over or under edge of the
// text (ascent, descent), the cap height, the x-height or the alphabetic
// baseline.
type TextEdge uint8

const (
	EdgeText TextEdge = iota
	EdgeCap
	EdgeEx
	EdgeAlphabetic
)

// align returns how the style aligns a line: last is the last one of a
// block, or one a forced break ends (css-text-3 §7.2).
func (s *Style) align(last bool) TextAlign {
	switch {
	case !last:
	case s.TextAlignLast != 0:
		return s.TextAlignLast - 1
	case s.TextAlign == TextAlignJustify:
		return TextAlignStart
	}
	return s.TextAlign
}

// alignsEnds reports whether the place of lines depends on where they end:
// Chrome then measures the end of their text without the spaces after it.
func (s *Style) alignsEnds() bool {
	return s.TextAlign >= TextAlignRight || s.TextAlignLast > TextAlignRight
}

// TextAlign is the text-align property.
type TextAlign uint8

const (
	TextAlignStart TextAlign = iota
	TextAlignLeft
	TextAlignRight
	TextAlignCenter
	TextAlignJustify
	TextAlignEnd
)

// VerticalAlign kinds.
type VerticalAlign uint8

const (
	VABaseline VerticalAlign = iota
	VAMiddle
	VASub
	VASuper
	VATextTop
	VATextBottom
	VATop
	VABottom
	VALength // VerticalAlignLen raises the box
)

// WordBreak is word-break; OverflowWrap overflow-wrap.
type WordBreak uint8

const (
	WordBreakNormal WordBreak = iota
	WordBreakBreakAll
	WordBreakKeepAll
	WordBreakBreakWord
)

// LineBreak is line-break.
type LineBreak uint8

const (
	LineBreakAuto LineBreak = iota
	LineBreakLoose
	LineBreakNormal
	LineBreakStrict
	LineBreakAnywhere
)

type OverflowWrap uint8

const (
	OverflowWrapNormal OverflowWrap = iota
	OverflowWrapBreakWord
	OverflowWrapAnywhere
)

// BoxSizing is box-sizing.
type BoxSizing uint8

const (
	ContentBox BoxSizing = iota
	BorderBox
)

// FlexDirection is flex-direction.
type FlexDirection uint8

const (
	FlexRow FlexDirection = iota
	FlexRowReverse
	FlexColumn
	FlexColumnReverse
)

// FlexWrap is flex-wrap.
type FlexWrap uint8

const (
	FlexNoWrap FlexWrap = iota
	FlexWrapOn
	FlexWrapReverse
)

// Align is a value of justify-content, align-content, align-items,
// align-self, justify-items and justify-self.
type Align uint8

const (
	AlignNormal Align = iota // also auto for *-self
	AlignStretch
	AlignStart // start, flex-start
	AlignEnd   // end, flex-end
	AlignCenter
	AlignBaseline
	AlignLastBaseline
	AlignSpaceBetween
	AlignSpaceAround
	AlignSpaceEvenly
	AlignLeft
	AlignRight
	AlignAuto      // align-self/justify-self: auto
	AlignSelfStart // self-start: the item's own start edge
	AlignSelfEnd   // self-end
	// AlignAnchorCenter: anchor-center, an absolutely positioned box
	// centered on its default anchor (css-anchor-position-1 §4.2)
	AlignAnchorCenter
)

// TrackKind is a grid track sizing function.
type TrackKind uint8

const (
	TrackLength TrackKind = iota
	TrackFr
	TrackAuto
	TrackMinContent
	TrackMaxContent
	TrackFitContent // fit-content(Len)
)

// TrackBreadth is one side of a track size.
type TrackBreadth struct {
	Kind TrackKind
	Len  Length // TrackLength, TrackFitContent
	Fr   float64
}

// TrackSize is a grid track size: minmax(Min, Max), or a single breadth
// (Min == Max).
type TrackSize struct{ Min, Max TrackBreadth }

// Track makes a single-breadth track size.
func Track(b TrackBreadth) TrackSize {
	if b.Kind == TrackFr { // a flexible track: minmax(auto, <flex>)
		return TrackSize{Min: TrackBreadth{Kind: TrackAuto}, Max: b}
	}
	if b.Kind == TrackFitContent {
		return TrackSize{Min: TrackBreadth{Kind: TrackAuto}, Max: b}
	}
	return TrackSize{Min: b, Max: b}
}

// RepeatKind says how often a TrackEntry repeats.
type RepeatKind uint8

const (
	RepeatCount RepeatKind = iota
	RepeatAutoFill
	RepeatAutoFit
)

// TrackEntry is a part of grid-template-rows/columns: a track or a
// repeat() of tracks, with line names before each track and after the last
// (of each repetition). An entry without tracks names a line only.
type TrackEntry struct {
	Repeat RepeatKind
	Count  int // for RepeatCount (1 for a plain track)
	Sizes  []TrackSize
	Names  [][]string // len(Sizes)+1 name lists, may be nil
}

// GridLine is grid-row-start and the like.
type GridLine struct {
	Auto bool
	Line int    // non-zero: a line number (negative from the end)
	Span int    // non-zero: span N
	Name string // a named line or area
}

// GridAutoFlow is grid-auto-flow.
type GridAutoFlow uint8

const (
	FlowRow GridAutoFlow = iota
	FlowColumn
	FlowRowDense
	FlowColumnDense
)

// ListStylePosition is list-style-position.
type ListStylePosition uint8

const (
	ListOutside ListStylePosition = iota
	ListInside
)

// The lines of a TextDecoration.
const (
	DecoUnderline = 1 << iota
	DecoOverline
	DecoLineThrough
)

// DecoStyle is text-decoration-style.
type DecoStyle uint8

const (
	DecoSolid DecoStyle = iota
	DecoDouble
	DecoDotted
	DecoDashed
	DecoWavy
)

// Thicknesses of a TextDecoration that are not lengths.
const (
	DecoAuto     = -1
	DecoFromFont = -2
)

// TextDecoration are the lines an element draws along its text.
type TextDecoration struct {
	Lines     uint8 // DecoUnderline | ...
	Style     DecoStyle
	Color     color.NRGBA
	Thickness float64 // px, DecoAuto or DecoFromFont
	// Offset is text-underline-offset, which auto (OffsetAuto) leaves to
	// the font size.
	Offset     float64
	OffsetAuto bool
}

// UnderlinePosition is where text-underline-position puts underlines.
type UnderlinePosition uint8

const (
	UnderlineAuto UnderlinePosition = iota
	UnderlineFromFont
	UnderlineUnder
)

// BackgroundLayer is one background-image layer.
type BackgroundLayer struct {
	URL      string    // resolved url(), "" for a gradient
	Ref      string    // a mask's: the id of the SVG <mask> of the document it references
	Density  float64   // pixels of the image to a CSS px (image-set()); 0 is 1
	Gradient *Gradient // linear-gradient/radial-gradient approximation
	// Size: SizeAuto/SizeCover/SizeContain or explicit W/H (Auto allowed).
	SizeKind     uint8
	W, H         Length
	X, Y         Length // background-position
	RepeatX      Repeat
	RepeatY      Repeat
	Fixed        bool  // background-attachment: fixed
	Clip, Origin uint8 // 0 border-box, 1 padding-box, 2 content-box
	// Composite and Luminance are a mask layer's: how it combines with the
	// ones below it, and whether its luminance masks, not its alpha.
	Composite MaskComposite
	Luminance bool
	// Blend is the layer's background-blend-mode: how it blends with the
	// layers and the color below it.
	Blend BlendMode
}

// Repeat is how a background or mask image repeats in one direction (CSS
// Backgrounds 3 §3.4).
type Repeat uint8

const (
	RepeatNone Repeat = iota
	RepeatTile
	RepeatRound // resized to fit a whole number of times
	RepeatSpace // spaced out to fill the area
)

// MaskComposite is a mask-composite operator (CSS Masking 1 §7.8).
type MaskComposite uint8

const (
	MaskAdd MaskComposite = iota
	MaskSubtract
	MaskIntersect
	MaskExclude
)

// FilterOp is a filter function (Filter Effects 1 §13): Fn is its name, V
// its amount (1 is 100%), hue-rotate's angle in degrees or blur's standard
// deviation in CSS px; Shadow is a drop-shadow's offset, standard
// deviation (Blur) and color.
type FilterOp struct {
	Fn     string
	V      float64
	Shadow Shadow
	// Ref is the id of the SVG <filter> of the document that Fn "url"
	// references.
	Ref string
}

// BlendMode is a mix-blend-mode (Compositing and Blending 1 §10).
type BlendMode uint8

const (
	BlendNormal BlendMode = iota
	BlendMultiply
	BlendScreen
	BlendOverlay
	BlendDarken
	BlendLighten
	BlendColorDodge
	BlendColorBurn
	BlendHardLight
	BlendSoftLight
	BlendDifference
	BlendExclusion
	BlendHue
	BlendSaturation
	BlendColor
	BlendLuminosity
	BlendPlusLighter
)

// ParseBlendMode returns the blend mode of a mix-blend-mode keyword.
func ParseBlendMode(v string) BlendMode { return blendModes[v] }

var blendModes = map[string]BlendMode{
	"multiply": BlendMultiply, "screen": BlendScreen, "overlay": BlendOverlay, "darken": BlendDarken,
	"lighten": BlendLighten, "color-dodge": BlendColorDodge, "color-burn": BlendColorBurn, "hard-light": BlendHardLight,
	"soft-light": BlendSoftLight, "difference": BlendDifference, "exclusion": BlendExclusion, "hue": BlendHue,
	"saturation": BlendSaturation, "color": BlendColor, "luminosity": BlendLuminosity, "plus-lighter": BlendPlusLighter,
}

// ShapeKind is the kind of a clip-path basic shape.
type ShapeKind uint8

const (
	ShapeCircle ShapeKind = iota + 1
	ShapeEllipse
	ShapeInset
	ShapePolygon
	ShapePath
)

// ShapeOutline holds a CSS shape() whose lengths still depend on the
// reference box. Its commands map to SVG segments when painted.
type ShapeOutline struct {
	Start    [2]Length
	Commands []ShapeCommand
}

type ShapeAnchor uint8

const (
	ShapeOrigin ShapeAnchor = iota
	ShapeStart
	ShapeEnd
)

// ShapeCommand is a segment of a shape() outline. Verb uses the SVG
// command letters. H and V use only the matching coordinate of End.
type ShapeCommand struct {
	Verb                   byte
	Relative               bool
	End                    [2]Length
	Control                [2][2]Length // control points, or the two radii of an arc in Control[0]
	Anchor                 [2]ShapeAnchor
	Angle                  float64
	Circular, Large, Sweep bool
}

// ClipShape is a clip-path basic shape (CSS Shapes 1 §3, CSS Masking 1
// §6.1) in its reference box. Lengths resolve against the reference box
// (percentages of a circle's radius against its normalized diagonal).
type ClipShape struct {
	Kind ShapeKind
	// Box is the reference box: AreaBorder, AreaPadding, AreaContent,
	// AreaHalfBorder or AreaMargin.
	Box uint8
	// circle() and ellipse(): the radii, by a keyword (ClosestSide,
	// FarthestSide, ClosestCorner, FarthestCorner) or explicit
	// (ExplicitSize); a circle and rounded polygon use RX alone. Center is the position.
	RX, RY         Length
	RXKind, RYKind RadialSize
	Center         [2]Length
	// inset(): the insets (top, right, bottom, left) and corner radii.
	Inset  [4]Length
	Radius [4]Corner
	// polygon(): the vertices; path(): the SVG path data, in px from the
	// reference box's origin.
	Points  [][2]Length
	Path    string
	Outline *ShapeOutline
	EvenOdd bool
	// BoxCorners: a reference box alone, an inset(0) with the box's
	// border radii (Radius), shrunk or grown to the box.
	BoxCorners bool
}

// Background size kinds.
const (
	SizeAuto uint8 = iota
	SizeCover
	SizeContain
	SizeExplicit
)

// Box areas for background-clip/origin (and clip-path reference boxes).
const (
	AreaBorder uint8 = iota
	AreaPadding
	AreaContent
	AreaMargin
	AreaNone        // mask-clip: no-clip
	AreaText        // background-clip: text, the glyphs of the box's text
	AreaBorderLines // background-clip: border-area, where the borders paint
	AreaTextAndLines
	AreaHalfBorder // clip-path: midway between the border and padding edges
)

// TextStroke is a text's -webkit-text-stroke.
type TextStroke struct {
	Width float64
	Color color.NRGBA
	First bool // paint-order: below the fill
}

// GradientColors supplies colors interpolated outside the renderer's
// default premultiplied sRGB space. At interpolates from stop i to i+1
// at the given fraction, independent of the size of the box.
type GradientColors interface {
	At(i int, fraction float64) color.NRGBA
}

// Gradient is a linear (Angle in degrees, CSS convention: 180 = to
// bottom), radial or conic (Angle: the from angle) gradient.
type Gradient struct {
	Radial    bool
	Conic     bool
	Repeating bool
	Angle     float64
	// ToX, ToY: a linear gradient toward a corner (-1 or 1 each), whose
	// angle depends on the box's aspect ratio.
	ToX, ToY int8
	// Center is the radial or conic center (HasCenter false: the middle).
	Center    [2]Length
	HasCenter bool
	// Radial gradients: a circle or an ellipse, sized by a keyword or
	// by explicit radii.
	Circle bool
	Size   RadialSize
	RX, RY Length
	Stops  []GradientStop
	Colors GradientColors
}

// RadialSize is the size of a radial gradient's ending shape.
type RadialSize uint8

const (
	FarthestCorner RadialSize = iota
	ClosestSide
	ClosestCorner
	FarthestSide
	ExplicitSize
)

// GradientStop is a color stop at a position (0-1, of 360deg for conic
// gradients). With IsPx, add Px CSS px along the gradient line to Pos,
// or evaluate Calc against that line, at paint time. Without IsPx a
// negative Pos means the position was omitted.
type GradientStop struct {
	Color color.NRGBA
	Pos   float64
	Px    float64
	IsPx  bool
	Calc  *Calc
}

// Shadow is a box-shadow or text-shadow layer, in CSS px.
type Shadow struct {
	X, Y, Blur, Spread float64
	Color              color.NRGBA
	Inset              bool
}

// Break is whether a column may, may not or has to end at a place.
type Break uint8

const (
	BreakAuto Break = iota
	BreakAvoid
	BreakForce
)

func (s *Style) orphans() int {
	if s.Orphans == 0 {
		return 2
	}
	return s.Orphans
}

func (s *Style) widows() int {
	if s.Widows == 0 {
		return 2
	}
	return s.Widows
}

// Resize is the resize property.
type Resize uint8

const (
	ResizeNone Resize = iota
	ResizeBoth
	ResizeHorizontal
	ResizeVertical
	ResizeBlock
	ResizeInline
)

// Outline is the outline property: drawn outside the border box, grown
// by Offset, taking no space.
type Outline struct {
	Auto          bool // a focus ring (outline-style: auto)
	Dark          bool // one in the dark color scheme
	Width, Offset float64
	Style         BorderStyle
	Color         color.NRGBA
}

// Corner is a border radius (horizontal and vertical).
type Corner struct{ X, Y Length }

// Style is the computed style layout and painting need: lengths in px (or
// percentages), keywords as enums. The zero value is not the initial
// style: start from NewStyle.
type Style struct {
	// Display is the display type; for an absolutely positioned box, the
	// one before blockification (layout blockifies it), which decides its
	// static position.
	Display    Display
	Position   Position
	Float      Float
	Clear      Clear
	Inset      [4]Length // top, right, bottom, left
	ZIndex     int
	ZAuto      bool
	BoxSizing  BoxSizing
	Width      Length
	Height     Length
	MinWidth   Length
	MinHeight  Length
	MaxWidth   Length
	MaxHeight  Length
	Margin     [4]Length
	Padding    [4]Length
	Border     [4]float64 // used widths (0 when the style is none/hidden)
	BorderSt   [4]BorderStyle
	BorderCol  [4]color.NRGBA
	Radius     [4]Corner // top-left, top-right, bottom-right, bottom-left
	OverflowX  Overflow
	OverflowY  Overflow
	Gutter     float64 // stable scrollbar gutter along the inline edge, 0 for auto
	GutterBoth bool    // reserve the opposite edge too
	Visibility Visibility
	Opacity    float64
	// AspectRatio is width/height, 0 for auto. AspectRatioAuto: it is
	// "auto && <ratio>", so a replaced element's natural ratio wins.
	AspectRatio     float64
	AspectRatioAuto bool
	// Contain is the layout, paint and size containment of contain (and
	// content-visibility), and whether container-type makes the box a size
	// container.
	Contain Contain
	// ContentVisibility is content-visibility (css-contain-2 §4): auto or
	// hidden skip the box's contents (Box.Skipped), which are laid out
	// but not painted, the box sized as if it had none.
	ContentVisibility ContentVisibility
	// IntrinsicW and IntrinsicH are contain-intrinsic-width and -height:
	// the content size of a box with size containment.
	IntrinsicW, IntrinsicH IntrinsicSize
	// Isolated: a property layout doesn't otherwise model makes the box a
	// stacking context (filter, isolation: isolate, mix-blend-mode,
	// will-change and the like).
	Isolated bool
	// FixedCB: filter, backdrop-filter, perspective or will-change make
	// the box the containing block of its absolutely and fixed positioned
	// descendants, as a transform does (Filter Effects 1 §5, css-transforms-2
	// §6, css-will-change-1); not on the root element.
	FixedCB bool

	// Anchor positioning (css-anchor-position-1). AnchorNames are the
	// box's anchor-name; AnchorScope and AnchorScopeAll its anchor-scope,
	// which limits those names in its subtree to the boxes positioned in
	// it. PositionAnchor is position-anchor: "" (normal), "none", "auto"
	// or an anchor name. PositionArea is position-area (nil: none),
	// PositionTry the options of position-try-fallbacks in order,
	// TryOrder position-try-order, and Visibility position-visibility.
	AnchorNames        []string
	AnchorScope        []string
	AnchorScopeAll     bool
	PositionAnchor     string
	PositionArea       *PositionArea
	PositionTry        []TryOption
	TryOrder           TryOrder
	PositionVisibility PositionVisibility

	// Text
	FontFamily []string
	// Face is the font when FontFamily names web fonts: a composite of
	// their faces and an embedded fallback (font.NewComposite); nil for
	// the embedded font of FontFamily (font.Lookup).
	Face *font.Font
	// Zoom is the effective zoom, by which all lengths here are
	// multiplied; 0 is 1.
	Zoom          float64
	FontSize      float64
	FontWeight    int
	Italic        bool
	LineHeight    float64 // px; 0 for normal (LineHeightNum for numbers)
	LineHeightNum float64 // a <number> line-height, times FontSize
	// LineHeightZero is line-height: 0 (both fields above are 0 then,
	// which alone means normal).
	LineHeightZero bool
	// LineHeightMin applies the minimum line height of a text input.
	LineHeightMin bool
	LetterSpacing float64
	WordSpacing   float64
	TextTransform uni.Case // text-transform
	// Caps are the small capitals text is set in (font-variant-caps),
	// CapsScale is their size (font.SmallCapsScale).
	Caps         font.Caps
	CapsScale    float64
	TextSecurity rune // shown for every character (-webkit-text-security); 0: none
	WhiteSpace   WhiteSpace
	TextWrap     TextWrap
	WordBreak    WordBreak
	LineBreak    LineBreak
	OverflowWrap OverflowWrap
	TextAlign    TextAlign
	// TextAlignLast is text-align-last, plus one: 0 for auto.
	TextAlignLast TextAlign
	WebkitAlign   WebkitAlign // text-align: -webkit-left/center/right (aligns block children too)
	TextIndent    Length
	// text-indent's keywords: hanging indents the lines it would not
	// otherwise, each-line those after a forced break too
	IndentHanging, IndentEachLine bool
	// NoHyphens is hyphens: none: no line breaks at a soft hyphen.
	// Hyphenator is the hyphenate-character, auto unless HyphenatorSet.
	NoHyphens, HyphenatorSet bool
	Hyphenator               string
	// Hyphens is the dictionary lines may break words by (hyphens: auto),
	// nil: none. HyphenLimits is hyphenate-limit-chars.
	Hyphens      *hyphenate.Dict
	HyphenLimits hyphenate.Limits

	VerticalAlign VerticalAlign
	VerticalLen   Length // for VALength (percent of line-height)
	TextOverflow  uint8  // 0 clip, 1 ellipsis

	// WritingMode is writing-mode, TextOrientation text-orientation and
	// TextCombine text-combine-upright: all (writing.go); UnderlineRight
	// puts the underline of vertical text on its right (its
	// text-underline-position, or Japanese or Korean text)
	WritingMode     WritingMode
	TextOrientation TextOrientation
	TextCombine     bool
	UnderlineRight  bool

	// RubyUnder is ruby-position: under (annotations below their base);
	// RubyAlign is ruby-align; RubyNoOverhang is ruby-overhang: none
	RubyUnder      bool
	RubyAlign      RubyAlign
	RubyNoOverhang bool
	// Emphasis is the mark of text-emphasis-style, "" for none: the first
	// glyph of the string is set over each character of the text that
	// takes one (emphasis.go), at half its size, on the line's over side
	// or, EmphasisUnder, its under side (text-emphasis-position, by the
	// writing mode), in EmphasisColor.
	Emphasis      string
	EmphasisUnder bool
	EmphasisColor color.NRGBA
	// LigaturesOff are the ligature features font-variant-ligatures and
	// font-feature-settings turn off (and font.Kern without kerning),
	// LigaturesOn those
	// font-feature-settings turns on (which letter spacing then leaves
	// on): ParseLigatures.
	LigaturesOff, LigaturesOn font.Features
	// EmojiVariant is font-variant-emoji: which emoji characters and
	// sequences show as emoji, in the system's color emoji font.
	EmojiVariant font.EmojiVariant
	// Lang is the content language (the lang attribute), whose glyph
	// forms text of complex scripts takes (Run.Lang).
	Lang string
	// LineClamp is the -webkit-line-clamp of a legacy -webkit-box that
	// clamps (Chrome lays it out as a block container): its content ends
	// after that many lines (0: no clamp).
	LineClamp int
	// ColumnCount and ColumnWidth make a block container a multi-column
	// container (css-multicol-1): 0 and Auto are auto. ColumnGap is the
	// gap between its columns (normal: 1em).
	ColumnCount int
	ColumnWidth Length
	// ColumnHeight is the height of the columns, and ColumnWrap whether
	// those that don't fit side by side make another row (css-multicol-2).
	// They also break documents into pages (browser/office.go).
	ColumnHeight Length
	ColumnWrap   ColumnWrap
	// ColumnFillAuto fills the columns of a definite height one after the
	// other; ColumnSpanAll is a box across all columns; ColumnRule is the
	// line between columns
	ColumnFillAuto, ColumnSpanAll bool
	ColumnRule                    Outline
	// where columns may end: before, after and inside the box; Orphans and
	// Widows are the lines a paragraph keeps at least at the end of a
	// column and at the start of the next (0: 2)
	BreakBefore, BreakAfter, BreakInside Break
	Orphans, Widows                      int
	// NoScrollAnchor is overflow-anchor: none (scrollanchor.go)
	NoScrollAnchor      bool
	InitialScrollTarget bool // scroll-initial-target: nearest
	// LegacyBox marks a -webkit-box (or -webkit-inline-box) flex
	// container: its items take their flexibility and order from
	// BoxFlex and BoxOrdinal, and its alignment ignores their align-self.
	LegacyBox bool
	// TextBoxTrim trims a block container's first line above the over
	// edge (TrimStart) and its last line below the under edge (TrimEnd),
	// with the edges of text-box-edge.
	TextBoxTrim  uint8
	TextBoxOver  TextEdge
	TextBoxUnder TextEdge
	BoxFlex      float64 // -webkit-box-flex
	BoxOrdinal   int     // -webkit-box-ordinal-group - 1
	Color        color.NRGBA
	// Decorations are the lines drawn along the text, those of the
	// ancestors that pass theirs on before the element's own.
	Decorations   []TextDecoration
	UnderlinePos  UnderlinePosition
	InkOverlap    bool    // text-decoration-skip-ink: none
	TabSize       float64 // in spaces, or px (TabLen)
	TabLen        bool
	RTL           bool
	PointerEvents bool // false: pointer-events: none

	// TextFill is the color of the glyphs when it isn't Color
	// (-webkit-text-fill-color); TextStroke draws their outlines.
	TextFill   *color.NRGBA
	TextStroke *TextStroke
	// TextShadow are the text-shadow layers, the first on top.
	TextShadow []Shadow

	// Background
	BgColor  color.NRGBA
	BgClip   uint8 // the color's (an Area constant)
	BgLayers []BackgroundLayer
	// MaskLayers are the mask-image layers (the first on top), positioned
	// and sized like background layers.
	MaskLayers []BackgroundLayer
	// BorderImage is border-image, nil for none.
	BorderImage *BorderImage
	// Filter is the filter property's functions, in order (blur,
	// drop-shadow, invert, brightness, grayscale, sepia, saturate,
	// contrast, opacity, hue-rotate, url). BackdropFilter is
	// backdrop-filter's.
	Filter, BackdropFilter []FilterOp
	// Blend is mix-blend-mode.
	Blend BlendMode
	// ClipShape is a clip-path basic shape (nil: none; ClipKind and
	// ClipBox also clip to its bounding box).
	ClipShape *ClipShape
	// ClipRef is the id of the SVG <clipPath> of the document that
	// clip-path references ("": none).
	ClipRef string
	// DrawnClips clip a box shown in a drawing, in addition to its own clip-path.
	DrawnClips []DrawnClip
	// BoxShadow are the box-shadow layers, the first on top.
	BoxShadow []Shadow
	Outline   Outline
	Resize    Resize

	// Lists
	ListStyleType     string // disc, circle, square, decimal, none, ...
	ListStylePosition ListStylePosition
	ListStyleImage    string
	ListStyleSize     [2]float64 // of the image, once it is loaded

	// Flexbox
	FlexDirection  FlexDirection
	FlexWrap       FlexWrap
	FlexGrow       float64
	FlexShrink     float64
	FlexBasis      Length // Auto: use width/height; LengthContent
	Order          int
	JustifyContent Align
	AlignItems     Align
	AlignSelf      Align // AlignAuto by default
	AlignContent   Align
	JustifyItems   Align
	JustifySelf    Align // AlignAuto by default
	// Safe alignment ("safe end"): an item overflowing its area aligns to
	// its start instead; for justify-/align-self, then -items.
	JustifySelfSafe, AlignSelfSafe, JustifyItemsSafe, AlignItemsSafe bool
	RowGap                                                           Length // Auto: normal
	ColumnGap                                                        Length

	// Grid
	GridTemplateColumns []TrackEntry
	GridTemplateRows    []TrackEntry
	GridAutoColumns     []TrackSize
	GridAutoRows        []TrackSize
	GridAutoFlow        GridAutoFlow
	GridAreas           [][]string // grid-template-areas rows
	GridColumnStart     GridLine
	GridColumnEnd       GridLine
	GridRowStart        GridLine
	GridRowEnd          GridLine
	// grid-template-columns/rows: subgrid; GridTemplateColumns/Rows then
	// name its lines, an entry each
	SubgridColumns, SubgridRows bool

	// Tables
	BorderCollapse bool
	HideEmptyCells bool // empty-cells: hide
	BorderSpacingX float64
	BorderSpacingY float64
	TableFixed     bool // table-layout: fixed
	CaptionBottom  bool

	// Content is the text of a ::before/::after/::marker box.
	Content string

	// Replaced elements: the natural size of an image, video poster, canvas
	// or the like, when known (HasNatural). An SVG image can lack a
	// natural width or height (0) and have only a NaturalRatio (0: none).
	HasNatural         bool
	NaturalW, NaturalH float64
	NaturalRatio       float64
	// ContentImage is a content: url() image. It replaces an element's
	// content or supplies the image inside a ::before or ::after box.
	ContentImage       string
	ContentDensity     float64 // (as BackgroundLayer.Density)
	ObjectFit          ObjectFit
	ObjectPosition     [2]Length   // object-position x, y
	ControlText        string      // the text shown in a form control (its value or placeholder), an img's (AltImage)
	AltImage           AltImage    // an <img> without its image
	Date               *DateText   // of a date or time input
	FieldSizingContent bool        // size a control to its text (field-sizing)
	ControlPlaceholder bool        // ControlText is a placeholder
	PlaceholderColor   color.NRGBA // of ::placeholder, when ControlPlaceholder
	CaretColor         color.NRGBA
	Transform          *Transform
	// ClipKind and ClipBox are the clip property (rect(top, right,
	// bottom, left), on absolutely positioned boxes) or a clip-path
	// inset(top right bottom left).
	ClipKind ClipKind
	ClipBox  [4]Length
	// IconFont: the text is in an icon web font scout has not loaded or
	// cannot set (ligatures); each word (ligature name) takes 1em and
	// paints nothing.
	IconFont bool
	// NativeAppearance: a form control painted in the platform's look
	// (appearance: auto, and no author background, border or radius),
	// or an iframe with the UA's border.
	NativeAppearance bool
	// Control is what a form control's native look depends on besides.
	Control ControlLook
	// MenuList: a drop-down <select> with a (native or author-styled)
	// menu list appearance, not appearance: none
	MenuList bool
	// DarkScheme: the element's used color scheme is dark (set on the
	// root, whose scheme gives the canvas its color, on form controls,
	// painted in the platform's dark look, and on iframes)
	DarkScheme bool

	// twins: the style's twins in the writing modes it is laid out in, or
	// the physical style of a twin (writing.go)
	twins *styleTwins
}

// Contain flags (css-contain-2). Layout and paint containment make the box
// an independent formatting context, a stacking context and the
// containing block of its absolutely positioned descendants; paint
// containment also clips its content to the padding box. A size container
// (container-type: size or inline-size) establishes an independent
// formatting context and contains size on its query axes (css-conditional-5).
type Contain uint8

const (
	ContainLayout Contain = 1 << iota
	ContainPaint
	ContainSizeQuery
	// size containment (contain: size, inline-size): the box's size on
	// that axis is that of an empty box, its contain-intrinsic-size
	// (css-contain-2 §3.2)
	ContainSizeW
	ContainSizeH
)

// ContentVisibility is the content-visibility property.
type ContentVisibility uint8

const (
	CVVisible ContentVisibility = iota
	CVAuto
	CVHidden
)

// IntrinsicSize is a contain-intrinsic-width or -height: none, a length,
// or auto and either, which a last remembered size replaces.
type IntrinsicSize struct {
	Auto bool
	None bool
	Px   float64
}

// PositionArea is a position-area (css-anchor-position-1 §3): the area
// of the 3x3 grid the default anchor box makes of the containing block,
// as its first and last track on each axis: X (0 left, 1 center, 2
// right) and Y (0 top, 1 center, 2 bottom).
type PositionArea struct{ X, Y [2]int8 }

// TryOption is a position option of position-try-fallbacks (css-anchor-
// position-1 §5.1): the style of an @position-try rule (nil: the box's
// own) or a position-area, then try tactics applied in order.
type TryOption struct {
	Style   *Style
	Area    *PositionArea
	Tactics []TryTactic
}

// TryTactic is a <try-tactic>.
type TryTactic uint8

const (
	FlipBlock TryTactic = iota + 1
	FlipInline
	FlipStart
)

// TryOrder is position-try-order: the options sorted by the size of
// their inset-modified containing block.
type TryOrder uint8

const (
	TryNormal TryOrder = iota
	TryMostWidth
	TryMostHeight
)

// PositionVisibility is position-visibility: when an anchor-positioned
// box is hidden.
type PositionVisibility uint8

const (
	VisAnchorVisible PositionVisibility = 1 << iota // its default anchor is clipped away
	VisNoOverflow                                   // it overflows its inset-modified containing block
)

// RubyAlign is the ruby-align property: how a base or annotation narrower
// than its ruby column is placed in it.
type RubyAlign uint8

const (
	RubySpaceAround RubyAlign = iota
	RubyStart
	RubyCenter
	RubySpaceBetween
)

// WebkitAlign is a text-align of -webkit-left, -webkit-center or
// -webkit-right, which also aligns block-level children narrower than
// their container (as Chrome's <center> and align attributes do).
type WebkitAlign uint8

const (
	WebkitNone WebkitAlign = iota
	WebkitLeft
	WebkitCenter
	WebkitRight
)

// ClipKind says how a box clips itself and its descendants.
type ClipKind uint8

const (
	ClipNone      ClipKind = iota
	ClipRectKind           // the clip property's rect()
	ClipInset              // clip-path: inset() of the border box, without round (ClipBox)
	ClipShapeKind          // clip-path: another basic shape (Style.ClipShape)
)

// Transform is a 2D affine transform (CSS matrix(a, b, c, d, e, f)) applied
// around the transform origin.
type Transform struct {
	A, B, C, D, E, F float64
	// Translation percentages, of the border box size: PctX and PctXY
	// are the x and y translation per percent of the width, PctYX and
	// PctY per percent of the height (a rotation turns one into both).
	PctX, PctY, PctXY, PctYX float64
	// Origin is the transform origin (zero: the center).
	Origin [2]Length
}

// zoom is the style's effective zoom.
func (s *Style) zoom() float64 {
	if s == nil || s.Zoom == 0 {
		return 1
	}
	return s.Zoom
}

// TextColor is the color of the style's text: TextFill or Color.
func (s *Style) TextColor() color.NRGBA {
	if s.TextFill != nil {
		return *s.TextFill
	}
	return s.Color
}

// NewStyle returns the initial style (display inline, as for an unknown
// element).
func NewStyle() *Style {
	s := &Style{
		Display:         DisplayInline,
		ZAuto:           true,
		Width:           Auto,
		Height:          Auto,
		MinWidth:        Auto,
		MinHeight:       Auto,
		MaxWidth:        None,
		MaxHeight:       None,
		Inset:           [4]Length{Auto, Auto, Auto, Auto},
		Opacity:         1,
		FontFamily:      nil,
		FontSize:        16,
		FontWeight:      400,
		Color:           color.NRGBA{A: 255},
		TabSize:         8,
		PointerEvents:   true,
		ListStyleType:   "disc",
		FlexShrink:      1,
		FlexBasis:       Auto,
		AlignSelf:       AlignAuto,
		JustifySelf:     AlignAuto,
		RowGap:          Auto,
		ColumnGap:       Auto,
		ColumnWidth:     Auto,
		ColumnHeight:    Auto,
		GridColumnStart: GridLine{Auto: true}, GridColumnEnd: GridLine{Auto: true},
		GridRowStart: GridLine{Auto: true}, GridRowEnd: GridLine{Auto: true},
		BorderSpacingX: 0, BorderSpacingY: 0,
		PositionVisibility: VisAnchorVisible,
	}
	return s
}

// Inherit returns a new style with the inherited properties of parent and
// the others initial, as for an anonymous box or a text run.
func Inherit(parent *Style) *Style {
	s := NewStyle()
	if parent == nil {
		return s
	}
	s.Visibility = parent.Visibility
	s.FontFamily = parent.FontFamily
	s.Face = parent.Face
	s.LigaturesOff, s.LigaturesOn = parent.LigaturesOff, parent.LigaturesOn
	s.EmojiVariant = parent.EmojiVariant
	s.Lang = parent.Lang
	s.FontSize = parent.FontSize
	s.FontWeight = parent.FontWeight
	s.Italic = parent.Italic
	s.LineHeight = parent.LineHeight
	s.LineHeightNum = parent.LineHeightNum
	s.LineHeightZero = parent.LineHeightZero
	s.LetterSpacing = parent.LetterSpacing
	s.WordSpacing = parent.WordSpacing
	s.WritingMode, s.TextOrientation, s.TextCombine = parent.WritingMode, parent.TextOrientation, parent.TextCombine
	s.UnderlineRight = parent.UnderlineRight
	s.TextTransform = parent.TextTransform
	s.Caps, s.CapsScale = parent.Caps, parent.CapsScale
	s.TextSecurity = parent.TextSecurity
	s.WhiteSpace = parent.WhiteSpace
	s.TextWrap = parent.TextWrap
	s.WordBreak = parent.WordBreak
	s.LineBreak = parent.LineBreak
	s.OverflowWrap = parent.OverflowWrap
	s.TextAlign, s.TextAlignLast = parent.TextAlign, parent.TextAlignLast
	s.WebkitAlign = parent.WebkitAlign
	s.TextIndent = parent.TextIndent
	s.IndentHanging, s.IndentEachLine = parent.IndentHanging, parent.IndentEachLine
	s.NoHyphens, s.HyphenatorSet, s.Hyphenator = parent.NoHyphens, parent.HyphenatorSet, parent.Hyphenator
	s.Hyphens, s.HyphenLimits = parent.Hyphens, parent.HyphenLimits
	s.Color = parent.Color
	s.TabSize, s.TabLen = parent.TabSize, parent.TabLen
	s.RTL = parent.RTL
	s.PointerEvents = parent.PointerEvents
	s.ListStyleType = parent.ListStyleType
	s.ListStylePosition = parent.ListStylePosition
	s.BorderCollapse = parent.BorderCollapse
	s.HideEmptyCells = parent.HideEmptyCells
	s.Orphans, s.Widows = parent.Orphans, parent.Widows
	s.BorderSpacingX = parent.BorderSpacingX
	s.BorderSpacingY = parent.BorderSpacingY
	s.CaptionBottom = parent.CaptionBottom
	s.IconFont = parent.IconFont
	s.TextFill, s.TextStroke, s.TextShadow = parent.TextFill, parent.TextStroke, parent.TextShadow
	s.RubyUnder, s.RubyAlign, s.RubyNoOverhang = parent.RubyUnder, parent.RubyAlign, parent.RubyNoOverhang
	s.Emphasis, s.EmphasisUnder, s.EmphasisColor = parent.Emphasis, parent.EmphasisUnder, parent.EmphasisColor
	return s
}

func (s *Style) isPositioned() bool { return s.Position != PositionStatic }

// HasRadius reports whether a border radius is set.
func (s *Style) HasRadius() bool {
	for _, c := range s.Radius {
		if c.X.Px > 0 || c.X.Pct > 0 || c.Y.Px > 0 || c.Y.Pct > 0 {
			return true
		}
	}
	return false
}

func (s *Style) isOutOfFlow() bool {
	return s.Position == PositionAbsolute || s.Position == PositionFixed
}

func (s *Style) isScrollContainer() bool {
	return s.OverflowX.IsScroll() || s.OverflowY.IsScroll()
}

// ColumnWrap is a column-wrap: auto wraps when there is a column-height.
type ColumnWrap uint8

const (
	ColumnWrapAuto ColumnWrap = iota
	ColumnWrapOff
	ColumnWrapOn
)

// multicol reports whether column-count, column-width or column-height is
// set.
func (s *Style) multicol() bool {
	return s.ColumnCount > 0 || !s.ColumnWidth.IsAuto() || !s.ColumnHeight.IsAuto()
}

func (s *Style) clips() bool { return s.OverflowX != OverflowVisible || s.OverflowY != OverflowVisible }

// contained reports whether the box has layout or paint containment.
func (s *Style) contained() bool { return s.Contain&(ContainLayout|ContainPaint) != 0 }

// clipsAxes reports on which axes the box clips its content to its padding
// box: overflow other than visible, or paint containment (as overflow:
// clip).
func (s *Style) clipsAxes() (x, y bool) {
	p := s.Contain&ContainPaint != 0
	return p || s.OverflowX != OverflowVisible, p || s.OverflowY != OverflowVisible
}

// containsFixed reports whether the box is the containing block of its
// fixed positioned descendants (instead of the viewport), as in Chrome: a
// transform, filter, backdrop-filter, perspective, layout or paint
// containment, or will-change of those.
func (s *Style) containsFixed() bool { return s.Transform != nil || s.FixedCB || s.contained() }

// Font returns the font of a style and whether it is synthesized oblique
// (no italic face; a composite's faces say so per glyph).
func (s *Style) Font() (*font.Font, bool) {
	if s.Face != nil {
		return s.Face, false
	}
	// with the installed emoji fonts the list names and the faces of the
	// scripts it lacks (Arabic, CJK, ...), which say per glyph whether
	// they are synthesized oblique
	return font.LookupFamilies(s.FontFamily, s.FontWeight, s.Italic), false
}

// NewRun starts measuring text of the style in f at size px (CSS px for
// layout, device px for painting): with its letter and word spacing and
// the ligatures Chrome applies. Blink turns the optional ligatures and
// the contextual forms off under letter spacing unless font-feature-settings turns them on, and
// spaces a ligature once.
func (s *Style) NewRun(f *font.Font, size float64) font.Run {
	run := f.NewRun(size)
	run.LetterSpacing, run.WordSpacing = s.LetterSpacing, s.WordSpacing
	run.Emoji = s.EmojiVariant
	run.Lang = s.Lang
	run.Ligatures = font.DefaultFeatures &^ s.LigaturesOff
	run.NoKern = s.LigaturesOff&font.Kern != 0
	if !f.OwnCaps() {
		run.Caps, run.CapsScale = s.Caps, s.CapsScale
	}
	if s.LetterSpacing != 0 {
		run.Ligatures &^= (font.Liga | font.Clig | font.Calt) &^ s.LigaturesOn
	}
	return run
}

// ParseEmojiVariant returns the font-variant-emoji of a computed value.
func ParseEmojiVariant(v string) font.EmojiVariant {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "text":
		return font.EmojiText
	case "emoji":
		return font.EmojiEmoji
	case "unicode":
		return font.EmojiUnicode
	}
	return font.EmojiNormal
}

// ParseLigatures returns the ligature features, contextual forms and
// kerning that the computed values of font-variant-ligatures,
// font-kerning, text-rendering and font-feature-settings turn off and on.
// font-variant-ligatures: none and no-common-ligatures turn 'liga' and
// 'clig' off, none and no-contextual 'calt'; text-rendering:
// optimizeSpeed turns off those it doesn't turn on; font-feature-settings
// sets features by tag ("liga" 0 or off, "clig", "rlig" on), the last
// setting of a tag winning, over the others.
func ParseLigatures(variant, kerning, rendering, settings string) (off, on font.Features) {
	if kerning == "none" {
		off |= font.Kern
	}
	if strings.EqualFold(rendering, "optimizeSpeed") {
		off |= font.Liga | font.Clig | font.Calt
	}
	for _, v := range strings.Fields(strings.ToLower(variant)) {
		switch v {
		case "none":
			off |= font.Liga | font.Clig | font.Calt
		case "no-common-ligatures":
			off |= font.Liga | font.Clig
		case "common-ligatures":
			off &^= font.Liga | font.Clig
		case "no-contextual":
			off |= font.Calt
		case "contextual":
			off &^= font.Calt
		}
	}
	for _, f := range ParseFeatures(settings) {
		var ft font.Features
		switch f.Tag {
		case "liga":
			ft = font.Liga
		case "clig":
			ft = font.Clig
		case "rlig":
			ft = font.Rlig
		case "calt":
			ft = font.Calt
		case "kern":
			ft = font.Kern
		default:
			continue
		}
		if f.Value == 0 {
			off |= ft
			on &^= ft
		} else {
			off &^= ft
			on |= ft
		}
	}
	return off, on
}

// ParseFeatures returns the features of a font-feature-settings value.
func ParseFeatures(settings string) (fs []font.Feature) {
	for _, item := range strings.Split(settings, ",") {
		item = strings.TrimSpace(item)
		if len(item) < 6 || item[0] != '"' && item[0] != '\'' || item[5] != item[0] {
			continue
		}
		f := font.Feature{Tag: item[1:5], Value: 1}
		switch v := strings.ToLower(strings.TrimSpace(item[6:])); v {
		case "", "on":
		case "off":
			f.Value = 0
		default:
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				continue
			}
			f.Value = n
		}
		fs = append(fs, f)
	}
	return fs
}

// ObjectFit is the object-fit property of replaced elements (painting).
type ObjectFit uint8

const (
	ObjectFill ObjectFit = iota
	ObjectContain
	ObjectCover
	ObjectNone
	ObjectScaleDown
)
