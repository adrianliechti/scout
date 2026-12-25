package browser

// CSS properties: the names Chrome knows, inheritance, initial (computed)
// values, value validation and shorthands.

import (
	"sort"
	"strings"
)

// cssPropKind says how a property's value is validated and computed.
type cssPropKind uint8

const (
	pkAny         cssPropKind = iota // validated loosely, computed as specified
	pkKeyword                        // one of a keyword set
	pkLength                         // <length-percentage> (+ keywords)
	pkColor                          // <color>
	pkNumber                         // <number>
	pkInteger                        // <integer>
	pkLengths                        // several lengths (border-spacing, radii...)
	pkImage                          // background-image like lists of <image>
	pkFontSize                       // font-size
	pkLineHeight                     // line-height
	pkFontWeight                     // font-weight
	pkFontFamily                     // font-family
	pkDisplay                        // display
	pkBorderWidth                    // border/outline/column-rule widths
	pkTime                           // <time> lists
)

type cssPropInfo struct {
	name      string
	inherited bool
	initial   string
	kind      cssPropKind
	keywords  map[string]bool // allowed keywords (pkKeyword, and extra keywords for others)
	nonNeg    bool
	noPercent bool
	unitless  bool // quirky unitless lengths allowed
	listed    bool // enumerated by getComputedStyle
	slot      int  // index in cssVals.props, for listed properties
	// hasColors: not a color, but colors in its value follow the color
	// scheme (cssSchemeColorProps)
	hasColors       bool
	hasTwin, isTwin bool // logical properties and legacy surrogates
	directInitial   bool // the unset property's value needs no computation
}

// A non-inherited property's initial value can still depend on the
// element (position in the top layer), on another axis (overflow), or
// on layout. Only use the table directly for plain computed defaults.
func (p *cssPropInfo) simpleInitial() bool {
	if p.inherited {
		return false
	}
	switch p.name {
	case "position", "float", "overflow-x", "overflow-y", "width", "height",
		"align-content", "align-items", "align-self", "justify-content", "justify-items", "justify-self":
		return false
	}
	switch p.kind {
	case pkKeyword, pkInteger, pkNumber, pkLength, pkLengths, pkImage:
		return true
	case pkAny:
		return p.initial == "none" || p.initial == "auto"
	}
	return false
}

var cssProps = map[string]*cssPropInfo{}
var cssComputedList []string

// property table: name, inherited (i/-), kind, initial, keywords
// kinds: k=keyword a=any l=length L=non-negative length c=color n=number
// N=non-negative number I=integer P=positive integer i=image f=font-size
// h=line-height w=font-weight F=font-family d=display b=border-width
// s=lengths t=time
var cssPropTable = `
accent-color i c auto auto
align-content - k normal normal,start,end,center,flex-start,flex-end,flow-start,flow-end,space-between,space-around,space-evenly,stretch,baseline,first,last,safe,unsafe
align-items - k normal normal,stretch,start,end,center,flex-start,flex-end,flow-start,flow-end,self-start,self-end,baseline,first,last,safe,unsafe,anchor-center
align-self - k auto auto,normal,stretch,start,end,center,flex-start,flex-end,flow-start,flow-end,self-start,self-end,baseline,first,last,safe,unsafe,anchor-center
alignment-baseline - k auto auto,baseline,alphabetic,ideographic,middle,central,mathematical,text-before-edge,text-after-edge,before-edge,after-edge,hanging
anchor-name - a none
anchor-scope - a none
animation-composition - a replace
animation-delay - t 0s
animation-direction - a normal
animation-duration - t auto
animation-fill-mode - a none
animation-iteration-count - a 1
animation-name - a none
animation-play-state - a running
animation-range-end - a normal
animation-range-start - a normal
animation-timeline - a auto
animation-timing-function - a ease
app-region - k none none,drag,no-drag
appearance - k none none,auto,menulist-button,textfield,button,checkbox,radio,listbox,menulist,meter,progress-bar,push-button,searchfield,slider-horizontal,square-button,textarea,base-select
aspect-ratio - a auto
backdrop-filter - a none
backface-visibility - k visible visible,hidden
background-attachment - a scroll
background-blend-mode - a normal
background-clip - a border-box
background-color - c rgba(0,_0,_0,_0)
background-image - i none
background-origin - a padding-box
background-position-x - a 0%
background-position-y - a 0%
background-repeat - a repeat
background-size - a auto
baseline-shift - a 0px
baseline-source - k auto auto,first,last
block-size - l auto auto,min-content,max-content,fit-content,stretch,-webkit-fill-available,-webkit-min-content,-webkit-max-content,-webkit-fit-content
border-block-end-color - c currentcolor currentcolor
border-block-end-style - k none none,hidden,dotted,dashed,solid,double,groove,ridge,inset,outset
border-block-end-width - b 3px
border-block-start-color - c currentcolor currentcolor
border-block-start-style - k none none,hidden,dotted,dashed,solid,double,groove,ridge,inset,outset
border-block-start-width - b 3px
border-bottom-color - c currentcolor currentcolor
border-bottom-left-radius - s 0px
border-bottom-right-radius - s 0px
border-bottom-style - k none none,hidden,dotted,dashed,solid,double,groove,ridge,inset,outset
border-bottom-width - b 3px
border-collapse i k separate separate,collapse
border-end-end-radius - s 0px
border-end-start-radius - s 0px
border-image-outset - a 0
border-image-repeat - a stretch
border-image-slice - a 100%
border-image-source - i none
border-image-width - a 1
border-inline-end-color - c currentcolor currentcolor
border-inline-end-style - k none none,hidden,dotted,dashed,solid,double,groove,ridge,inset,outset
border-inline-end-width - b 3px
border-inline-start-color - c currentcolor currentcolor
border-inline-start-style - k none none,hidden,dotted,dashed,solid,double,groove,ridge,inset,outset
border-inline-start-width - b 3px
border-left-color - c currentcolor currentcolor
border-left-style - k none none,hidden,dotted,dashed,solid,double,groove,ridge,inset,outset
border-left-width - b 3px
border-right-color - c currentcolor currentcolor
border-right-style - k none none,hidden,dotted,dashed,solid,double,groove,ridge,inset,outset
border-right-width - b 3px
border-spacing i s 0px
border-start-end-radius - s 0px
border-start-start-radius - s 0px
border-top-color - c currentcolor currentcolor
border-top-left-radius - s 0px
border-top-right-radius - s 0px
border-top-style - k none none,hidden,dotted,dashed,solid,double,groove,ridge,inset,outset
border-top-width - b 3px
bottom - l auto auto
box-decoration-break - k slice slice,clone
box-shadow - a none
box-sizing - k content-box content-box,border-box
break-after - k auto auto,avoid,always,all,avoid-page,page,left,right,recto,verso,avoid-column,column,region,avoid-region
break-before - k auto auto,avoid,always,all,avoid-page,page,left,right,recto,verso,avoid-column,column,region,avoid-region
break-inside - k auto auto,avoid,avoid-page,avoid-column,avoid-region
buffered-rendering - k auto auto,dynamic,static
caption-side i k top top,bottom
caret-color i c auto auto
clear - k none none,left,right,both,inline-start,inline-end
clip - a auto
clip-path - a none
clip-rule i k nonzero nonzero,evenodd
color i c canvastext
color-interpolation i k srgb auto,srgb,linearrgb
color-interpolation-filters i k linearrgb auto,srgb,linearrgb
color-rendering i k auto auto,optimizespeed,optimizequality
color-scheme i a normal
column-count - a auto
column-fill - k balance balance,auto
column-gap - L normal normal
column-rule-color - c currentcolor currentcolor
column-rule-style - k none none,hidden,dotted,dashed,solid,double,groove,ridge,inset,outset
column-rule-width - b 3px
column-span - k none none,all
column-width - L auto auto
contain - a none
contain-intrinsic-block-size - a none
contain-intrinsic-height - a none
contain-intrinsic-inline-size - a none
contain-intrinsic-width - a none
container-name - a none
container-type - k normal normal,size,inline-size,scroll-state,anchored
content - a normal
content-visibility - k visible visible,auto,hidden
counter-increment - a none
counter-reset - a none
counter-set - a none
cursor i a auto
cx - l 0px
cy - l 0px
d - a none
direction i k ltr ltr,rtl
display - d inline
dominant-baseline i k auto auto,alphabetic,ideographic,middle,central,mathematical,hanging,text-before-edge,text-after-edge,use-script,no-change,reset-size,text-top,text-bottom
dynamic-range-limit i a no-limit
empty-cells i k show show,hide
field-sizing - k fixed fixed,content
fill i a rgb(0,_0,_0)
fill-opacity i n 1
fill-rule i k nonzero nonzero,evenodd
filter - a none
flex-basis - L auto auto,content,min-content,max-content,fit-content
flex-direction - k row row,row-reverse,column,column-reverse
flex-grow - N 0
flex-shrink - N 1
flex-wrap - k nowrap nowrap,wrap,wrap-reverse
float - k none none,left,right,inline-start,inline-end
flood-color - c rgb(0,_0,_0)
flood-opacity - n 1
font-family i F "Times_New_Roman"
font-feature-settings i a normal
font-kerning i k auto auto,normal,none
font-language-override i a normal
font-optical-sizing i k auto auto,none
font-palette i a normal
font-size i f 16px
font-size-adjust i a none
font-stretch i a 100%
font-style i a normal
font-synthesis-small-caps i k auto auto,none
font-synthesis-style i k auto auto,none,oblique-only
font-synthesis-weight i k auto auto,none
font-variant-alternates i a normal
font-variant-caps i k normal normal,small-caps,all-small-caps,petite-caps,all-petite-caps,unicase,titling-caps
font-variant-east-asian i a normal
font-variant-emoji i k normal normal,text,emoji,unicode
font-variant-ligatures i a normal
font-variant-numeric i a normal
font-variant-position i k normal normal,sub,super
font-variation-settings i a normal
font-weight i w 400
forced-color-adjust i k auto auto,none,preserve-parent-color
grid-auto-columns - a auto
grid-auto-flow - a row
grid-auto-rows - a auto
grid-column-end - a auto
grid-column-start - a auto
grid-row-end - a auto
grid-row-start - a auto
grid-template-areas - a none
grid-template-columns - a none
grid-template-rows - a none
height - L auto auto,min-content,max-content,fit-content,stretch,-webkit-fill-available,-webkit-min-content,-webkit-max-content,-webkit-fit-content
hyphenate-character i a auto
hyphenate-limit-chars i a auto
hyphens i k manual none,manual,auto
image-orientation i a from-image
image-rendering i k auto auto,smooth,high-quality,crisp-edges,pixelated,-webkit-optimize-contrast,optimizespeed,optimizequality
initial-letter - a normal
inline-size - L auto auto,min-content,max-content,fit-content,stretch,-webkit-fill-available,-webkit-min-content,-webkit-max-content,-webkit-fit-content
inset-block-end - l auto auto
inset-block-start - l auto auto
inset-inline-end - l auto auto
inset-inline-start - l auto auto
interactivity i k auto auto,inert
interpolate-size i k numeric-only numeric-only,allow-keywords
isolation - k auto auto,isolate
justify-content - k normal normal,start,end,center,flex-start,flex-end,flow-start,flow-end,left,right,space-between,space-around,space-evenly,stretch,safe,unsafe
justify-items - k normal normal,stretch,start,end,center,flex-start,flex-end,flow-start,flow-end,self-start,self-end,left,right,baseline,first,last,legacy,safe,unsafe,anchor-center
justify-self - k auto auto,normal,stretch,start,end,center,flex-start,flex-end,flow-start,flow-end,self-start,self-end,left,right,baseline,first,last,safe,unsafe,anchor-center
left - l auto auto
letter-spacing i l normal normal
lighting-color - c rgb(255,_255,_255)
line-break i k auto auto,loose,normal,strict,after-white-space,anywhere
line-height i h normal normal
list-style-image i a none
list-style-position i k outside inside,outside
list-style-type i a disc
margin-block-end - l 0px auto
margin-block-start - l 0px auto
margin-bottom - l 0px auto
margin-inline-end - l 0px auto
margin-inline-start - l 0px auto
margin-left - l 0px auto
margin-right - l 0px auto
margin-top - l 0px auto
marker-end i a none
marker-mid i a none
marker-start i a none
mask-clip - a border-box
mask-composite - a add
mask-image - i none
mask-mode - a match-source
mask-origin - a border-box
mask-position - a 0%_0%
mask-repeat - a repeat
mask-size - a auto
mask-type - k luminance luminance,alpha
math-depth i a 0
math-shift i k normal normal,compact
math-style i k normal normal,compact
max-block-size - L none none,min-content,max-content,fit-content,stretch,-webkit-fill-available,-webkit-min-content,-webkit-max-content,-webkit-fit-content
max-height - L none none,min-content,max-content,fit-content,stretch,-webkit-fill-available,-webkit-min-content,-webkit-max-content,-webkit-fit-content
max-inline-size - L none none,min-content,max-content,fit-content,stretch,-webkit-fill-available,-webkit-min-content,-webkit-max-content,-webkit-fit-content
max-width - L none none,min-content,max-content,fit-content,stretch,-webkit-fill-available,-webkit-min-content,-webkit-max-content,-webkit-fit-content
min-block-size - L auto auto,min-content,max-content,fit-content,stretch,-webkit-fill-available,-webkit-min-content,-webkit-max-content,-webkit-fit-content
min-height - L auto auto,min-content,max-content,fit-content,stretch,-webkit-fill-available,-webkit-min-content,-webkit-max-content,-webkit-fit-content
min-inline-size - L auto auto,min-content,max-content,fit-content,stretch,-webkit-fill-available,-webkit-min-content,-webkit-max-content,-webkit-fit-content
min-width - L auto auto,min-content,max-content,fit-content,stretch,-webkit-fill-available,-webkit-min-content,-webkit-max-content,-webkit-fit-content
mix-blend-mode - k normal normal,multiply,screen,overlay,darken,lighten,color-dodge,color-burn,hard-light,soft-light,difference,exclusion,hue,saturation,color,luminosity,plus-lighter
object-fit - k fill fill,contain,cover,none,scale-down
object-position - a 50%_50%
object-view-box - a none
offset-anchor - a auto
offset-distance - l 0px
offset-path - a none
offset-position - a normal
offset-rotate - a auto_0deg
opacity - n 1
order - I 0
orphans i P 2
outline-color - c currentcolor currentcolor
outline-offset - l 0px
outline-style - k none none,auto,dotted,dashed,solid,double,groove,ridge,inset,outset
outline-width - b 3px
overflow-anchor - k auto auto,none
overflow-block - k visible visible,hidden,clip,scroll,auto,overlay
overflow-clip-margin - a 0px
overflow-inline - k visible visible,hidden,clip,scroll,auto,overlay
overflow-wrap i k normal normal,break-word,anywhere
overflow-x - k visible visible,hidden,clip,scroll,auto,overlay
overflow-y - k visible visible,hidden,clip,scroll,auto,overlay
overlay - k none none,auto
overscroll-behavior-block - k auto auto,contain,none
overscroll-behavior-inline - k auto auto,contain,none
overscroll-behavior-x - k auto auto,contain,none
overscroll-behavior-y - k auto auto,contain,none
padding-block-end - L 0px
padding-block-start - L 0px
padding-bottom - L 0px
padding-inline-end - L 0px
padding-inline-start - L 0px
padding-left - L 0px
padding-right - L 0px
padding-top - L 0px
paint-order i a normal
perspective - L none none
perspective-origin - a 50%_50%
pointer-events i k auto auto,none,visiblepainted,visiblefill,visiblestroke,visible,painted,fill,stroke,all,bounding-box
position - k static static,relative,absolute,fixed,sticky
position-anchor - a normal
position-area - a none
position-try-fallbacks - a none
position-try-order - k normal normal,most-width,most-height,most-block-size,most-inline-size
position-visibility - a anchor-visible
print-color-adjust i k economy economy,exact
quotes i a auto
r - L 0px
reading-flow - a normal
reading-order - I 0
resize - k none none,both,horizontal,vertical,block,inline
right - l auto auto
rotate - a none
row-gap - L normal normal
ruby-align i k space-around space-around,start,center,space-between
ruby-overhang i k auto auto,none
ruby-position i k over over,under
rx - L auto auto
ry - L auto auto
scale - a none
scroll-behavior - k auto auto,smooth
scroll-initial-target - k none none,nearest
scroll-margin-block-end - l 0px
scroll-margin-block-start - l 0px
scroll-margin-bottom - l 0px
scroll-margin-inline-end - l 0px
scroll-margin-inline-start - l 0px
scroll-margin-left - l 0px
scroll-margin-right - l 0px
scroll-margin-top - l 0px
scroll-marker-group - k none none,after,before
scroll-padding-block-end - L auto auto
scroll-padding-block-start - L auto auto
scroll-padding-bottom - L auto auto
scroll-padding-inline-end - L auto auto
scroll-padding-inline-start - L auto auto
scroll-padding-left - L auto auto
scroll-padding-right - L auto auto
scroll-padding-top - L auto auto
scroll-snap-align - a none
scroll-snap-stop - k normal normal,always
scroll-snap-type - a none
scroll-target-group - k none none,auto
scroll-timeline-axis - a block
scroll-timeline-name - a none
scrollbar-color i a auto
scrollbar-gutter - a auto
scrollbar-width - k auto auto,thin,none
shape-image-threshold - n 0
shape-margin - L 0px
shape-outside - a none
shape-rendering i k auto auto,optimizespeed,crispedges,geometricprecision
speak i k normal none,normal,spell-out,digits,literal-punctuation,no-punctuation
stop-color - c rgb(0,_0,_0)
stop-opacity - n 1
stroke i a none
stroke-dasharray i a none
stroke-dashoffset i l 0px
stroke-linecap i k butt butt,round,square
stroke-linejoin i k miter miter,round,bevel
stroke-miterlimit i N 4
stroke-opacity i n 1
stroke-width i L 1px
tab-size i a 8
table-layout - k auto auto,fixed
text-align i k start start,end,left,right,center,justify,match-parent,-webkit-left,-webkit-right,-webkit-center,-webkit-match-parent,-internal-center
text-align-last i k auto auto,start,end,left,right,center,justify,match-parent
text-anchor i k start start,middle,end
text-autospace i a normal
text-box-edge i a auto
text-box-trim - k none none,trim-start,trim-end,trim-both
text-combine-upright i k none none,all
text-decoration-color - c currentcolor currentcolor
text-decoration-line - a none
text-decoration-skip-ink i k auto auto,none,all
text-decoration-style - k solid solid,double,dotted,dashed,wavy
text-decoration-thickness - l auto auto,from-font
text-emphasis-color i c currentcolor currentcolor
text-emphasis-position i a over
text-emphasis-style i a none
text-indent i a 0px
text-orientation i k mixed mixed,upright,sideways,sideways-right
text-overflow - a clip
text-rendering i k auto auto,optimizespeed,optimizelegibility,geometricprecision
text-shadow i a none
text-size-adjust i a auto
text-spacing-trim i a normal
text-transform i a none
text-underline-offset i l auto auto
text-underline-position i a auto
text-wrap-mode i k wrap wrap,nowrap
text-wrap-style i k auto auto,balance,pretty,stable
timeline-scope - a none
top - l auto auto
touch-action - a auto
transform - a none
transform-box - k view-box content-box,border-box,fill-box,stroke-box,view-box
transform-origin - a 50%_50%_0px
transform-style - k flat flat,preserve-3d
transition-behavior - a normal
transition-delay - t 0s
transition-duration - t 0s
transition-property - a all
transition-timing-function - a ease
translate - a none
unicode-bidi - k normal normal,embed,isolate,bidi-override,isolate-override,plaintext
user-select i k auto auto,none,text,all,contain
vector-effect - k none none,non-scaling-stroke
vertical-align - l baseline baseline,sub,super,text-top,text-bottom,middle,top,bottom
view-timeline-axis - a block
view-timeline-inset - a auto
view-timeline-name - a none
view-transition-class - a none
view-transition-group - a normal
view-transition-name - a none
visibility i k visible visible,hidden,collapse
white-space-collapse i k collapse collapse,preserve,preserve-breaks,break-spaces,preserve-spaces
widows i P 2
width - L auto auto,min-content,max-content,fit-content,stretch,-webkit-fill-available,-webkit-min-content,-webkit-max-content,-webkit-fit-content
will-change - a auto
word-break i k normal normal,break-all,keep-all,break-word,auto-phrase
word-spacing i l 0px normal
writing-mode i k horizontal-tb horizontal-tb,vertical-rl,vertical-lr,sideways-rl,sideways-lr,lr,lr-tb,rl,rl-tb,tb,tb-rl
x - l 0px
y - l 0px
z-index - I auto auto
zoom - a 1
-webkit-border-horizontal-spacing i l 0px
-webkit-border-vertical-spacing i l 0px
-webkit-box-align - k stretch stretch,start,end,center,baseline
-webkit-box-decoration-break - k slice slice,clone
-webkit-box-direction i k normal normal,reverse
-webkit-box-flex - n 0
-webkit-box-ordinal-group - P 1
-webkit-box-orient - k horizontal horizontal,vertical,inline-axis,block-axis
-webkit-box-pack - k start start,end,center,justify
-webkit-box-reflect - a none
-webkit-font-smoothing i k auto auto,none,antialiased,subpixel-antialiased
-webkit-line-break i k auto auto,loose,normal,strict,after-white-space,anywhere
-webkit-line-clamp - a none
-webkit-locale i a auto
-webkit-mask-box-image - a none
-webkit-mask-box-image-outset - a 0
-webkit-mask-box-image-repeat - a stretch
-webkit-mask-box-image-slice - a 0_fill
-webkit-mask-box-image-source - a none
-webkit-mask-box-image-width - a auto
-webkit-print-color-adjust i k economy economy,exact
-webkit-rtl-ordering i k logical logical,visual
-webkit-tap-highlight-color i c rgba(0,_0,_0,_0.18)
-webkit-text-combine i k none none,horizontal
-webkit-text-decorations-in-effect i a none
-webkit-text-fill-color i c currentcolor currentcolor
-webkit-text-orientation i k vertical-right vertical-right,upright,sideways,sideways-right,mixed
-webkit-text-security i k none none,disc,circle,square
-webkit-text-stroke-color i c currentcolor currentcolor
-webkit-text-stroke-width i l 0px
-webkit-user-drag - k auto auto,none,element
-webkit-user-modify i k read-only read-only,read-write,read-write-plaintext-only
-webkit-writing-mode i k horizontal-tb horizontal-tb,vertical-rl,vertical-lr
`

// properties that aren't enumerated by getComputedStyle (shorthands and
// rarely listed ones), kept whole in declaration blocks: name kind keywords.
var cssShorthandTable = `
all
animation
animation-range
background
background-position
border
border-block
border-block-color
border-block-end
border-block-start
border-block-style
border-block-width
border-bottom
border-color
border-image
border-inline
border-inline-color
border-inline-end
border-inline-start
border-inline-style
border-inline-width
border-left
border-radius
border-right
border-style
border-top
border-width
column-rule
columns
contain-intrinsic-size
container
flex
flex-flow
font
font-synthesis
font-variant
gap
grid
grid-area
grid-column
grid-row
grid-template
inset
inset-block
inset-inline
list-style
margin
margin-block
margin-inline
marker
mask
offset
outline
overflow
overscroll-behavior
padding
padding-block
padding-inline
page-break-after
page-break-before
page-break-inside
place-content
place-items
place-self
position-try
scroll-margin
scroll-margin-block
scroll-margin-inline
scroll-padding
scroll-padding-block
scroll-padding-inline
scroll-timeline
text-box
text-decoration
text-emphasis
text-wrap
transition
view-timeline
white-space
-webkit-column-break-after
-webkit-column-break-before
-webkit-column-break-inside
-webkit-text-stroke
-webkit-border-image
-webkit-border-before
-webkit-border-after
-webkit-border-start
-webkit-border-end
`

// legacy and vendor aliases
var cssAliases = map[string]string{
	"word-wrap": "overflow-wrap", "grid-gap": "gap", "grid-row-gap": "row-gap", "grid-column-gap": "column-gap",
	"-webkit-align-content": "align-content", "-webkit-align-items": "align-items", "-webkit-align-self": "align-self",
	"-webkit-animation": "animation", "-webkit-animation-delay": "animation-delay", "-webkit-animation-direction": "animation-direction",
	"-webkit-animation-duration": "animation-duration", "-webkit-animation-fill-mode": "animation-fill-mode",
	"-webkit-animation-iteration-count": "animation-iteration-count", "-webkit-animation-name": "animation-name",
	"-webkit-animation-play-state": "animation-play-state", "-webkit-animation-timing-function": "animation-timing-function",
	"-webkit-appearance": "appearance", "-webkit-backface-visibility": "backface-visibility",
	"-webkit-background-clip": "background-clip", "-webkit-background-origin": "background-origin",
	"-webkit-background-size": "background-size", "-webkit-border-bottom-left-radius": "border-bottom-left-radius",
	"-webkit-border-bottom-right-radius": "border-bottom-right-radius", "-webkit-border-radius": "border-radius",
	"-webkit-border-top-left-radius": "border-top-left-radius", "-webkit-border-top-right-radius": "border-top-right-radius",
	"-webkit-box-shadow": "box-shadow", "-webkit-box-sizing": "box-sizing", "-webkit-clip-path": "clip-path",
	"-webkit-column-count": "column-count", "-webkit-column-gap": "column-gap", "-webkit-column-rule": "column-rule",
	"-webkit-column-rule-color": "column-rule-color", "-webkit-column-rule-style": "column-rule-style",
	"-webkit-column-rule-width": "column-rule-width", "-webkit-column-span": "column-span", "-webkit-column-width": "column-width",
	"-webkit-columns": "columns", "-webkit-filter": "filter", "-webkit-flex": "flex", "-webkit-flex-basis": "flex-basis",
	"-webkit-flex-direction": "flex-direction", "-webkit-flex-flow": "flex-flow", "-webkit-flex-grow": "flex-grow",
	"-webkit-flex-shrink": "flex-shrink", "-webkit-flex-wrap": "flex-wrap", "-webkit-font-feature-settings": "font-feature-settings",
	"-webkit-hyphenate-character": "hyphenate-character", "-webkit-justify-content": "justify-content",
	"-webkit-mask": "mask", "-webkit-mask-clip": "mask-clip", "-webkit-mask-composite": "mask-composite",
	"-webkit-mask-image": "mask-image", "-webkit-mask-origin": "mask-origin", "-webkit-mask-position": "mask-position",
	"-webkit-mask-repeat": "mask-repeat", "-webkit-mask-size": "mask-size", "-webkit-opacity": "opacity",
	"-webkit-order": "order", "-webkit-perspective": "perspective", "-webkit-perspective-origin": "perspective-origin",
	"-webkit-shape-image-threshold": "shape-image-threshold", "-webkit-shape-margin": "shape-margin",
	"-webkit-shape-outside": "shape-outside", "-webkit-text-emphasis": "text-emphasis",
	"-webkit-text-emphasis-color": "text-emphasis-color", "-webkit-text-emphasis-position": "text-emphasis-position",
	"-webkit-text-emphasis-style": "text-emphasis-style", "-webkit-text-size-adjust": "text-size-adjust",
	"-webkit-transform": "transform", "-webkit-transform-origin": "transform-origin", "-webkit-transform-style": "transform-style",
	"-webkit-transition": "transition", "-webkit-transition-delay": "transition-delay", "-webkit-transition-duration": "transition-duration",
	"-webkit-transition-property": "transition-property", "-webkit-transition-timing-function": "transition-timing-function",
	"-webkit-user-select": "user-select", "-webkit-margin-before": "margin-block-start",
	"-webkit-margin-after": "margin-block-end", "-webkit-margin-start": "margin-inline-start", "-webkit-margin-end": "margin-inline-end",
	"-webkit-padding-before": "padding-block-start", "-webkit-padding-after": "padding-block-end",
	"-webkit-padding-start": "padding-inline-start", "-webkit-padding-end": "padding-inline-end",
	"-webkit-logical-width": "inline-size", "-webkit-logical-height": "block-size", "-webkit-min-logical-width": "min-inline-size",
	"-webkit-min-logical-height": "min-block-size", "-webkit-max-logical-width": "max-inline-size", "-webkit-max-logical-height": "max-block-size",
	"-webkit-box-decoration-break": "box-decoration-break", "-webkit-writing-mode": "writing-mode",
	"-webkit-text-orientation": "text-orientation", "-webkit-print-color-adjust": "print-color-adjust",
	"-webkit-line-break": "line-break",
	// (Chrome 158 has no -webkit-hyphens, -webkit-font-kerning,
	// -webkit-text-decoration-skip-ink, -webkit-initial-letter or
	// -webkit-font-variant-ligatures: Tailwind tests @supports
	// (-webkit-hyphens: none) to tell Safari)
	"-epub-word-break": "word-break", "-epub-text-transform": "text-transform",
	"-webkit-border-before-color": "border-block-start-color", "-webkit-border-before-style": "border-block-start-style",
	"-webkit-border-before-width": "border-block-start-width", "-webkit-border-after-color": "border-block-end-color",
	"-webkit-border-after-style": "border-block-end-style", "-webkit-border-after-width": "border-block-end-width",
	"-webkit-border-start-color": "border-inline-start-color", "-webkit-border-start-style": "border-inline-start-style",
	"-webkit-border-start-width": "border-inline-start-width", "-webkit-border-end-color": "border-inline-end-color",
	"-webkit-border-end-style": "border-inline-end-style", "-webkit-border-end-width": "border-inline-end-width",
}

// properties kept under their alias name (Chrome keeps these distinct)
var cssKeptAliases = map[string]bool{
	"-webkit-border-horizontal-spacing": true, "-webkit-border-vertical-spacing": true,
}

func init() {
	for _, line := range strings.Split(cssPropTable, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		p := &cssPropInfo{name: f[0], inherited: f[1] == "i", initial: strings.ReplaceAll(f[3], "_", " "), listed: true}
		switch f[2] {
		case "k":
			p.kind = pkKeyword
		case "l":
			p.kind = pkLength
		case "L":
			p.kind = pkLength
			p.nonNeg = true
		case "c":
			p.kind = pkColor
		case "n":
			p.kind = pkNumber
		case "N":
			p.kind = pkNumber
			p.nonNeg = true
		case "I":
			p.kind = pkInteger
		case "P":
			p.kind = pkInteger
			p.nonNeg = true
		case "i":
			p.kind = pkImage
		case "f":
			p.kind = pkFontSize
		case "h":
			p.kind = pkLineHeight
		case "w":
			p.kind = pkFontWeight
		case "F":
			p.kind = pkFontFamily
		case "d":
			p.kind = pkDisplay
		case "b":
			p.kind = pkBorderWidth
		case "s":
			p.kind = pkLengths
			p.nonNeg = true
		case "t":
			p.kind = pkTime
		}
		if len(f) > 4 {
			p.keywords = map[string]bool{}
			for _, k := range strings.Split(f[4], ",") {
				p.keywords[k] = true
			}
		}
		p.slot = len(cssComputedList)
		p.directInitial = p.simpleInitial()
		cssProps[p.name] = p
		cssComputedList = append(cssComputedList, p.name)
	}
	for _, n := range cssSchemeColorProps {
		cssProps[n].hasColors = true
	}
	for _, line := range strings.Split(cssShorthandTable, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if cssProps[f[0]] == nil {
			cssProps[f[0]] = &cssPropInfo{name: f[0], kind: pkAny}
		}
	}
	sort.Strings(cssComputedList)
	// Chrome lists the -webkit- ones after the standard ones
	var std, webkit []string
	for _, n := range cssComputedList {
		if strings.HasPrefix(n, "-") {
			webkit = append(webkit, n)
		} else {
			std = append(std, n)
		}
	}
	cssComputedList = append(std, webkit...)
	// all sets every longhand but direction and unicode-bidi (css-cascade
	// §3.2); the logical ones resolve through their physical twins
	var all []string
	for _, n := range cssComputedList {
		if n != "direction" && n != "unicode-bidi" && cssLogicalToPhysical[n] == "" {
			all = append(all, n)
		}
	}
	cssWholeShorthands["all"] = all
	for logical, physical := range cssLogicalToPhysical {
		if physical != "" {
			cssProps[physical].hasTwin = true
			cssProps[logical].isTwin = true
		}
	}
	for prop, surrogate := range cssSurrogates {
		cssProps[prop].hasTwin = true
		cssProps[surrogate].isTwin = true
	}
}

// cssCanonicalProperty maps a property name (lowercase) to the property it
// sets; "" for unknown properties.
func cssCanonicalProperty(name string) string {
	if strings.HasPrefix(name, "--") {
		return name
	}
	if cssProps[name] != nil {
		return name
	}
	if a, ok := cssAliases[name]; ok {
		return a
	}
	return ""
}

// cssKnownProperty reports whether a (lowercase) name is a CSS property.
func cssKnownProperty(name string) bool { return cssCanonicalProperty(name) != "" }

// ---------------------------------------------------------------------------
// Shorthands

// shorthands expanded into longhands in declaration blocks
var cssBlockShorthands = map[string][]string{
	"transition": {"transition-behavior", "transition-duration", "transition-timing-function", "transition-delay", "transition-property"},
	"animation": {"animation-duration", "animation-timing-function", "animation-delay", "animation-iteration-count",
		"animation-direction", "animation-fill-mode", "animation-play-state", "animation-name",
		"animation-timeline", "animation-range-start", "animation-range-end"},
	"animation-range":     {"animation-range-start", "animation-range-end"},
	"margin":              {"margin-top", "margin-right", "margin-bottom", "margin-left"},
	"padding":             {"padding-top", "padding-right", "padding-bottom", "padding-left"},
	"inset":               {"top", "right", "bottom", "left"},
	"border-width":        {"border-top-width", "border-right-width", "border-bottom-width", "border-left-width"},
	"border-style":        {"border-top-style", "border-right-style", "border-bottom-style", "border-left-style"},
	"border-color":        {"border-top-color", "border-right-color", "border-bottom-color", "border-left-color"},
	"scroll-margin":       {"scroll-margin-top", "scroll-margin-right", "scroll-margin-bottom", "scroll-margin-left"},
	"scroll-padding":      {"scroll-padding-top", "scroll-padding-right", "scroll-padding-bottom", "scroll-padding-left"},
	"overflow":            {"overflow-x", "overflow-y"},
	"overscroll-behavior": {"overscroll-behavior-x", "overscroll-behavior-y"},
	"margin-block":        {"margin-block-start", "margin-block-end"},
	"margin-inline":       {"margin-inline-start", "margin-inline-end"},
	"padding-block":       {"padding-block-start", "padding-block-end"},
	"padding-inline":      {"padding-inline-start", "padding-inline-end"},
	"inset-block":         {"inset-block-start", "inset-block-end"},
	"inset-inline":        {"inset-inline-start", "inset-inline-end"},
	// [auto]? [none | <length>], once or for each axis
	"contain-intrinsic-size": {"contain-intrinsic-width", "contain-intrinsic-height"},
	// Tailwind's border-x and border-y utilities set these
	"border-block-width":  {"border-block-start-width", "border-block-end-width"},
	"border-inline-width": {"border-inline-start-width", "border-inline-end-width"},
	"border-block-style":  {"border-block-start-style", "border-block-end-style"},
	"border-inline-style": {"border-inline-start-style", "border-inline-end-style"},
	"border-block-color":  {"border-block-start-color", "border-block-end-color"},
	"border-inline-color": {"border-inline-start-color", "border-inline-end-color"},
}

var cssBlockShorthandOf = map[string]string{}

func init() {
	for sh, longs := range cssBlockShorthands {
		for _, l := range longs {
			// animation resets these but cannot express them.
			if sh != "animation" || !strings.HasPrefix(l, "animation-range-") {
				cssBlockShorthandOf[l] = sh
			}
		}
	}
}

func cssBlockExpansion(name string) []string { return cssBlockShorthands[name] }

func cssExpandedShorthandOf(longhand string) string { return cssBlockShorthandOf[longhand] }

// longhands overridden by a shorthand kept whole in a block
var cssWholeShorthands = map[string][]string{
	"background": {"background-color", "background-image", "background-position", "background-position-x", "background-position-y",
		"background-size", "background-repeat", "background-attachment", "background-origin", "background-clip"},
	"font": {"font-style", "font-variant", "font-variant-caps", "font-variant-ligatures", "font-variant-numeric", "font-variant-east-asian",
		"font-variant-alternates", "font-variant-position", "font-variant-emoji", "font-weight", "font-stretch", "font-size",
		"line-height", "font-family", "font-kerning", "font-optical-sizing", "font-feature-settings", "font-variation-settings",
		"font-size-adjust", "font-language-override"},
	"border": {"border-width", "border-style", "border-color", "border-top", "border-right", "border-bottom", "border-left",
		"border-top-width", "border-right-width", "border-bottom-width", "border-left-width", "border-top-style", "border-right-style",
		"border-bottom-style", "border-left-style", "border-top-color", "border-right-color", "border-bottom-color", "border-left-color",
		"border-image", "border-image-source", "border-image-slice", "border-image-width", "border-image-outset", "border-image-repeat"},
	"border-image":         {"border-image-source", "border-image-slice", "border-image-width", "border-image-outset", "border-image-repeat"},
	"-webkit-border-image": {"border-image", "border-image-source", "border-image-slice", "border-image-width", "border-image-outset", "border-image-repeat"},
	"border-top":           {"border-top-width", "border-top-style", "border-top-color"},
	"border-right":         {"border-right-width", "border-right-style", "border-right-color"},
	"border-bottom":        {"border-bottom-width", "border-bottom-style", "border-bottom-color"},
	"border-left":          {"border-left-width", "border-left-style", "border-left-color"},
	"outline":              {"outline-width", "outline-style", "outline-color"},
	"flex":                 {"flex-grow", "flex-shrink", "flex-basis"},
	"flex-flow":            {"flex-direction", "flex-wrap"},
	"gap":                  {"row-gap", "column-gap"},
	"list-style":           {"list-style-type", "list-style-position", "list-style-image"},
	"column-rule":          {"column-rule-width", "column-rule-style", "column-rule-color"},

	"-webkit-text-stroke": {"-webkit-text-stroke-width", "-webkit-text-stroke-color"},
	"columns":             {"column-width", "column-count"},
	"text-decoration":     {"text-decoration-line", "text-decoration-style", "text-decoration-color", "text-decoration-thickness"},
	"border-radius":       {"border-top-left-radius", "border-top-right-radius", "border-bottom-right-radius", "border-bottom-left-radius"},
	"place-content":       {"align-content", "justify-content"},
	"place-items":         {"align-items", "justify-items"},
	"place-self":          {"align-self", "justify-self"},
	"background-position": {"background-position-x", "background-position-y"},
	"white-space":         {"white-space-collapse", "text-wrap-mode"},
	"text-emphasis":       {"text-emphasis-style", "text-emphasis-color"},
	"grid-area":           {"grid-row-start", "grid-column-start", "grid-row-end", "grid-column-end"},
	"grid-row":            {"grid-row-start", "grid-row-end"},
	"grid-column":         {"grid-column-start", "grid-column-end"},
	"grid-template":       {"grid-template-rows", "grid-template-columns", "grid-template-areas"},
	"mask": {"mask-image", "mask-position", "mask-size", "mask-repeat", "mask-origin", "mask-clip",
		"mask-composite", "mask-mode"},
	// legacy column breaks: shorthands of break-* in Chrome
	"-webkit-column-break-before": {"break-before"},
	"page-break-before":           {"break-before"},
	"page-break-after":            {"break-after"},
	"page-break-inside":           {"break-inside"},
	"font-synthesis":              {"font-synthesis-weight", "font-synthesis-style", "font-synthesis-small-caps"},
	"-webkit-column-break-after":  {"break-after"},
	"-webkit-column-break-inside": {"break-inside"},
	"grid": {"grid-template-rows", "grid-template-columns", "grid-template-areas",
		"grid-auto-rows", "grid-auto-columns", "grid-auto-flow"},
	"container": {"container-name", "container-type"},
	"font-variant": {"font-variant-caps", "font-variant-ligatures", "font-variant-numeric", "font-variant-east-asian",
		"font-variant-alternates", "font-variant-position", "font-variant-emoji"},
	"text-wrap":    {"text-wrap-mode", "text-wrap-style"},
	"text-box":     {"text-box-trim", "text-box-edge"},
	"position-try": {"position-try-order", "position-try-fallbacks"},
}

func cssShorthandLonghands(name string) []string { return cssWholeShorthands[name] }

// cssExpandShorthand splits a block-expanded shorthand's value into its
// longhands' values.
func cssExpandShorthand(name string, vals []cssValue) ([]string, bool) {
	longs := cssBlockShorthands[name]
	switch name {
	case "contain-intrinsic-size":
		return cssExpandIntrinsicSize(vals)
	case "animation", "transition":
		return cssExpandAnimation(name, vals)
	case "animation-range":
		return cssExpandAnimationRange(vals)
	}
	parts := cssSplitSpaces(cssTrimWS(vals))
	if len(parts) == 0 {
		return nil, false
	}
	norm := make([]string, len(parts))
	for i, p := range parts {
		v, ok := cssNormalizeValue(longs[0], p)
		if !ok {
			return nil, false
		}
		norm[i] = v
	}
	if len(longs) == 4 {
		var t, r, b, l string
		switch len(norm) {
		case 1:
			t, r, b, l = norm[0], norm[0], norm[0], norm[0]
		case 2:
			t, r, b, l = norm[0], norm[1], norm[0], norm[1]
		case 3:
			t, r, b, l = norm[0], norm[1], norm[2], norm[1]
		case 4:
			t, r, b, l = norm[0], norm[1], norm[2], norm[3]
		default:
			return nil, false
		}
		return []string{t, r, b, l}, true
	}
	switch len(norm) {
	case 1:
		return []string{norm[0], norm[0]}, true
	case 2:
		return []string{norm[0], norm[1]}, true
	}
	return nil, false
}

// cssCombineShorthand serializes a block-expanded shorthand from longhands.
func cssCombineShorthand(name string, vals []string) (string, bool) {
	for _, v := range vals {
		if cssIsWideKeyword(v) {
			for _, w := range vals {
				if w != v {
					return "", false
				}
			}
			return v, true
		}
	}
	switch name {
	case "animation", "transition":
		return cssAnimationText(name, vals)
	case "animation-range":
		v := cssAnimationRangeText(vals[0], vals[1])
		return v, v != ""
	}
	if len(vals) == 4 {
		t, r, b, l := vals[0], vals[1], vals[2], vals[3]
		switch {
		case t == r && r == b && b == l:
			return t, true
		case t == b && r == l:
			return t + " " + r, true
		case r == l:
			return t + " " + r + " " + b, true
		}
		return t + " " + r + " " + b + " " + l, true
	}
	if vals[0] == vals[1] {
		return vals[0], true
	}
	return vals[0] + " " + vals[1], true
}
