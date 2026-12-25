package browser

// CSS Color 4 and 5: the color functions that keep a color space (lab(),
// lch(), oklab(), oklch(), color()), color-mix(), contrast-color() and the
// relative color syntax ("oklch(from X l c h / 50%)").
//
// Colors are converted to sRGB for painting and clipped per channel. The
// conversions follow the sample code of CSS Color 4 (§18): the RGB spaces
// go through linear light to CIE XYZ; Lab and LCH are relative to D50,
// OKLab and the RGB spaces other than ProPhoto to D65, with the Bradford
// chromatic adaptation between the two white points.

import (
	"image/color"
	"math"
	"strconv"
	"strings"
)

type cssColorSpace uint8

const (
	csSRGB cssColorSpace = iota
	csSRGBLinear
	csDisplayP3
	csA98
	csProPhoto
	csRec2020
	csXYZD50
	csXYZD65
	csLab
	csLCH
	csOklab
	csOklch
	csHSL
	csHWB
)

var cssColorSpaceNames = [...]string{"srgb", "srgb-linear", "display-p3", "a98-rgb", "prophoto-rgb", "rec2020",
	"xyz-d50", "xyz-d65", "lab", "lch", "oklab", "oklch", "hsl", "hwb"}

// cssColorSpaceByName maps the names color() and color-mix() accept; xyz is
// xyz-d65.
func cssColorSpaceByName(name string, predefinedOnly bool) (cssColorSpace, bool) {
	name = strings.ToLower(name)
	if name == "xyz" {
		return csXYZD65, true
	}
	for i, n := range cssColorSpaceNames {
		if n == name {
			s := cssColorSpace(i)
			if predefinedOnly && s > csXYZD65 {
				return 0, false
			}
			return s, true
		}
	}
	return 0, false
}

func (s cssColorSpace) polar() bool { return s == csLCH || s == csOklch || s == csHSL || s == csHWB }

// hueIndex is the index of the hue component in a polar space.
func (s cssColorSpace) hueIndex() int {
	if s == csHSL || s == csHWB {
		return 0
	}
	return 2
}

// cssColor is a color in a color space, with its components in the
// space's own ranges: 0-1 for the RGB and XYZ spaces, Lab L 0-100, OKLab
// L 0-1, hue in degrees, HSL and HWB percentages 0-100. A missing (none)
// component is NaN. legacy marks a color written in the legacy sRGB
// syntaxes (names, hex, rgb(), hsl(), hwb()), which serialize as rgb().
type cssColor struct {
	space  cssColorSpace
	c      [3]float64
	alpha  float64
	legacy bool
}

func cssColorFromRGBA(c cssRGBA) cssColor {
	return cssColor{space: csSRGB, c: [3]float64{c.r / 255, c.g / 255, c.b / 255}, alpha: c.a, legacy: true}
}

// rgba converts a color to sRGB for painting, clipping each channel.
func (c cssColor) rgba() cssRGBA {
	s := c.to(csSRGB)
	ch := func(v float64) float64 {
		if math.IsNaN(v) {
			return 0
		}
		return math.Max(0, math.Min(1, v)) * 255
	}
	a := c.alpha
	if math.IsNaN(a) {
		a = 0
	}
	return cssRGBA{r: ch(s.c[0]), g: ch(s.c[1]), b: ch(s.c[2]), a: math.Max(0, math.Min(1, a))}
}

// ---------------------------------------------------------------------------
// Conversions (CSS Color 4 §18, sample code)

type cssMat3 [3][3]float64

func (m *cssMat3) mul(v [3]float64) [3]float64 {
	return [3]float64{
		m[0][0]*v[0] + m[0][1]*v[1] + m[0][2]*v[2],
		m[1][0]*v[0] + m[1][1]*v[1] + m[1][2]*v[2],
		m[2][0]*v[0] + m[2][1]*v[1] + m[2][2]*v[2],
	}
}

var (
	cssSRGBToXYZ = cssMat3{
		{506752.0 / 1228815, 87881.0 / 245763, 12673.0 / 70218},
		{87098.0 / 409605, 175762.0 / 245763, 12673.0 / 175545},
		{7918.0 / 409605, 87881.0 / 737289, 1001167.0 / 1053270},
	}
	cssXYZToSRGB = cssMat3{
		{12831.0 / 3959, -329.0 / 214, -1974.0 / 3959},
		{-851781.0 / 878810, 1648619.0 / 878810, 36519.0 / 878810},
		{705.0 / 12673, -2585.0 / 12673, 705.0 / 667},
	}
	cssP3ToXYZ = cssMat3{
		{608311.0 / 1250200, 189793.0 / 714400, 198249.0 / 1000160},
		{35783.0 / 156275, 247089.0 / 357200, 198249.0 / 2500400},
		{0, 32229.0 / 714400, 5220557.0 / 5000800},
	}
	cssXYZToP3 = cssMat3{
		{446124.0 / 178915, -333277.0 / 357830, -72051.0 / 178915},
		{-14852.0 / 17905, 63121.0 / 35810, 423.0 / 17905},
		{11844.0 / 330415, -50337.0 / 660830, 316169.0 / 330415},
	}
	cssA98ToXYZ = cssMat3{
		{573536.0 / 994567, 263643.0 / 1420810, 187206.0 / 994567},
		{591459.0 / 1989134, 6239551.0 / 9945670, 374412.0 / 4972835},
		{53769.0 / 1989134, 351524.0 / 4972835, 4929758.0 / 4972835},
	}
	cssXYZToA98 = cssMat3{
		{1829569.0 / 896150, -506331.0 / 896150, -308931.0 / 896150},
		{-851781.0 / 878810, 1648619.0 / 878810, 36519.0 / 878810},
		{16779.0 / 1248040, -147721.0 / 1248040, 1266979.0 / 1248040},
	}
	// ProPhoto RGB is relative to D50.
	cssProPhotoToXYZ = cssMat3{
		{0.79776664490064230, 0.13518129740053308, 0.03134773412839220},
		{0.28807482881940130, 0.71183523424187300, 0.00008993693872564},
		{0, 0, 0.82510460251046020},
	}
	cssXYZToProPhoto = cssMat3{
		{1.34578688164715830, -0.25557208737979464, -0.05110186497554526},
		{-0.54463070512490190, 1.50824774284514680, 0.02052744743642139},
		{0, 0, 1.21196754563894520},
	}
	cssRec2020ToXYZ = cssMat3{
		{63426534.0 / 99577255, 20160776.0 / 139408157, 47086771.0 / 278816314},
		{26158966.0 / 99577255, 472592308.0 / 697040785, 8267143.0 / 139408157},
		{0, 19567812.0 / 697040785, 295819943.0 / 278816314},
	}
	cssXYZToRec2020 = cssMat3{
		{30757411.0 / 17917100, -6372589.0 / 17917100, -4539589.0 / 17917100},
		{-19765991.0 / 29648200, 47925759.0 / 29648200, 467509.0 / 29648200},
		{792561.0 / 44930125, -1921689.0 / 44930125, 42328811.0 / 44930125},
	}
	// Bradford chromatic adaptation.
	cssD65ToD50 = cssMat3{
		{1.0479297925449969, 0.022946870601609652, -0.05019226628920524},
		{0.02962780877005599, 0.9904344267538799, -0.017073799063418826},
		{-0.009243040646204504, 0.015055191490298152, 0.7518742814281371},
	}
	cssD50ToD65 = cssMat3{
		{0.955473421488075, -0.02309845494876471, 0.06325924320057072},
		{-0.0283697093338637, 1.0099953980813041, 0.021041441191917323},
		{0.012314014864481998, -0.020507649298898964, 1.330365926242124},
	}
	cssXYZToLMS = cssMat3{
		{0.8190224379967030, 0.3619062600528904, -0.1288737815209879},
		{0.0329836539323885, 0.9292868615863434, 0.0361446663506424},
		{0.0481771893596242, 0.2642395317527308, 0.6335478284694309},
	}
	cssLMSToOklab = cssMat3{
		{0.2104542683093140, 0.7936177747023054, -0.0040720430116193},
		{1.9779985324311684, -2.4285922420485799, 0.4505937096174110},
		{0.0259040424655478, 0.7827717124575296, -0.8086757549230774},
	}
	cssOklabToLMS = cssMat3{
		{1, 0.3963377773761749, 0.2158037573099136},
		{1, -0.1055613458156586, -0.0638541728258133},
		{1, -0.0894841775298119, -1.2914855480194092},
	}
	cssLMSToXYZ = cssMat3{
		{1.2268798758459243, -0.5578149944602171, 0.2813910456659647},
		{-0.0405757452148008, 1.1122868032803170, -0.0717110580655164},
		{-0.0763729366746601, -0.4214933324022432, 1.5869240198367816},
	}
	cssD50White = [3]float64{0.3457 / 0.3585, 1, (1 - 0.3457 - 0.3585) / 0.3585}
)

// cssTransfer applies a transfer function to each channel, odd-extended
// to negative values.
func cssTransfer(v [3]float64, f func(float64) float64) [3]float64 {
	for i, x := range v {
		if x < 0 {
			v[i] = -f(-x)
		} else {
			v[i] = f(x)
		}
	}
	return v
}

func cssLinSRGB(x float64) float64 {
	if x <= 0.04045 {
		return x / 12.92
	}
	return math.Pow((x+0.055)/1.055, 2.4)
}

func cssGamSRGB(x float64) float64 {
	if x > 0.0031308 {
		return 1.055*math.Pow(x, 1/2.4) - 0.055
	}
	return 12.92 * x
}

func cssLinProPhoto(x float64) float64 {
	if x <= 16.0/512 {
		return x / 16
	}
	return math.Pow(x, 1.8)
}

func cssGamProPhoto(x float64) float64 {
	if x >= 1.0/512 {
		return math.Pow(x, 1/1.8)
	}
	return 16 * x
}

func cssLinA98(x float64) float64 { return math.Pow(x, 563.0/256) }
func cssGamA98(x float64) float64 { return math.Pow(x, 256.0/563) }

const (
	cssRec2020Alpha = 1.09929682680944
	cssRec2020Beta  = 0.018053968510807
)

func cssLin2020(x float64) float64 {
	if x < cssRec2020Beta*4.5 {
		return x / 4.5
	}
	return math.Pow((x+cssRec2020Alpha-1)/cssRec2020Alpha, 1/0.45)
}

func cssGam2020(x float64) float64 {
	if x > cssRec2020Beta {
		return cssRec2020Alpha*math.Pow(x, 0.45) - (cssRec2020Alpha - 1)
	}
	return 4.5 * x
}

const (
	cssLabEpsilon = 216.0 / 24389
	cssLabKappa   = 24389.0 / 27
)

func cssXYZToLab(xyz [3]float64) [3]float64 {
	var f [3]float64
	for i := range xyz {
		v := xyz[i] / cssD50White[i]
		if v > cssLabEpsilon {
			f[i] = math.Cbrt(v)
		} else {
			f[i] = (cssLabKappa*v + 16) / 116
		}
	}
	return [3]float64{116*f[1] - 16, 500 * (f[0] - f[1]), 200 * (f[1] - f[2])}
}

func cssLabToXYZ(lab [3]float64) [3]float64 {
	f1 := (lab[0] + 16) / 116
	f0 := lab[1]/500 + f1
	f2 := f1 - lab[2]/200
	var xyz [3]float64
	if f0*f0*f0 > cssLabEpsilon {
		xyz[0] = f0 * f0 * f0
	} else {
		xyz[0] = (116*f0 - 16) / cssLabKappa
	}
	if lab[0] > cssLabKappa*cssLabEpsilon {
		xyz[1] = math.Pow((lab[0]+16)/116, 3)
	} else {
		xyz[1] = lab[0] / cssLabKappa
	}
	if f2*f2*f2 > cssLabEpsilon {
		xyz[2] = f2 * f2 * f2
	} else {
		xyz[2] = (116*f2 - 16) / cssLabKappa
	}
	for i := range xyz {
		xyz[i] *= cssD50White[i]
	}
	return xyz
}

func cssXYZToOklab(xyz [3]float64) [3]float64 {
	lms := cssXYZToLMS.mul(xyz)
	for i := range lms {
		lms[i] = math.Cbrt(lms[i])
	}
	return cssLMSToOklab.mul(lms)
}

func cssOklabToXYZ(lab [3]float64) [3]float64 {
	lms := cssOklabToLMS.mul(lab)
	for i := range lms {
		lms[i] = lms[i] * lms[i] * lms[i]
	}
	return cssLMSToXYZ.mul(lms)
}

// cssToPolar converts a rectangular a/b pair to chroma and hue; the hue is
// missing (powerless) when the chroma is at most epsilon.
func cssToPolar(lab [3]float64, epsilon float64) [3]float64 {
	c := math.Hypot(lab[1], lab[2])
	h := math.Atan2(lab[2], lab[1]) * 180 / math.Pi
	if h < 0 {
		h += 360
	}
	if c <= epsilon {
		h = math.NaN()
	}
	return [3]float64{lab[0], c, h}
}

func cssFromPolar(lch [3]float64) [3]float64 {
	h := lch[2] * math.Pi / 180
	return [3]float64{lch[0], lch[1] * math.Cos(h), lch[1] * math.Sin(h)}
}

// cssRGBToHSL converts sRGB (0-1) to HSL; achromatic colors have a missing
// hue.
func cssRGBToHSL(r, g, b float64) [3]float64 {
	max := math.Max(r, math.Max(g, b))
	min := math.Min(r, math.Min(g, b))
	hue, sat, light := math.NaN(), 0.0, (min+max)/2
	if d := max - min; d != 0 {
		if light != 0 && light != 1 {
			sat = (max - light) / math.Min(light, 1-light)
		}
		switch max {
		case r:
			hue = (g - b) / d
			if g < b {
				hue += 6
			}
		case g:
			hue = (b-r)/d + 2
		default:
			hue = (r-g)/d + 4
		}
		hue *= 60
	}
	if sat < 0 { // very out of gamut colors
		hue += 180
		sat = -sat
	}
	if hue >= 360 {
		hue -= 360
	}
	return [3]float64{hue, sat * 100, light * 100}
}

func cssHWBToRGB(h, w, b float64) [3]float64 {
	w, b = w/100, b/100
	if w+b >= 1 {
		g := w / (w + b)
		return [3]float64{g, g, g}
	}
	r, g, bl := cssHSLToRGB(h, 1, 0.5)
	conv := func(x float64) float64 { return x/255*(1-w-b) + w }
	return [3]float64{conv(r), conv(g), conv(bl)}
}

// toXYZD65 converts a color to CIE XYZ relative to D65; missing components
// count as zero.
func (c cssColor) toXYZD65() [3]float64 {
	v := c.c
	for i := range v {
		if math.IsNaN(v[i]) {
			v[i] = 0
		}
	}
	switch c.space {
	case csSRGB:
		return cssSRGBToXYZ.mul(cssTransfer(v, cssLinSRGB))
	case csSRGBLinear:
		return cssSRGBToXYZ.mul(v)
	case csDisplayP3:
		return cssP3ToXYZ.mul(cssTransfer(v, cssLinSRGB))
	case csA98:
		return cssA98ToXYZ.mul(cssTransfer(v, cssLinA98))
	case csProPhoto:
		return cssD50ToD65.mul(cssProPhotoToXYZ.mul(cssTransfer(v, cssLinProPhoto)))
	case csRec2020:
		return cssRec2020ToXYZ.mul(cssTransfer(v, cssLin2020))
	case csXYZD50:
		return cssD50ToD65.mul(v)
	case csXYZD65:
		return v
	case csLab:
		return cssD50ToD65.mul(cssLabToXYZ(v))
	case csLCH:
		return cssD50ToD65.mul(cssLabToXYZ(cssFromPolar(v)))
	case csOklab:
		return cssOklabToXYZ(v)
	case csOklch:
		return cssOklabToXYZ(cssFromPolar(v))
	case csHSL, csHWB:
		return cssSRGBToXYZ.mul(cssTransfer(c.to(csSRGB).c, cssLinSRGB))
	}
	return v
}

// to converts a color to another space. Missing components count as zero;
// hues that become powerless are missing.
func (c cssColor) to(s cssColorSpace) cssColor {
	if c.space == s {
		return c
	}
	out := cssColor{space: s, alpha: c.alpha}
	z := c.c
	for i := range z {
		if math.IsNaN(z[i]) {
			z[i] = 0
		}
	}
	// sRGB and its cylindrical forms convert directly.
	switch {
	case c.space == csHSL && s == csSRGB:
		r, g, b := cssHSLToRGB(z[0], z[1]/100, z[2]/100)
		out.c = [3]float64{r / 255, g / 255, b / 255}
		return out
	case c.space == csHWB && s == csSRGB:
		out.c = cssHWBToRGB(z[0], z[1], z[2])
		return out
	case (c.space == csHSL || c.space == csHWB) && s != csSRGB:
		return c.to(csSRGB).to(s)
	case s == csHSL || s == csHWB:
		rgb := c.to(csSRGB).c
		hsl := cssRGBToHSL(rgb[0], rgb[1], rgb[2])
		if s == csHSL {
			out.c = hsl
		} else {
			mn := math.Min(rgb[0], math.Min(rgb[1], rgb[2]))
			mx := math.Max(rgb[0], math.Max(rgb[1], rgb[2]))
			out.c = [3]float64{hsl[0], mn * 100, (1 - mx) * 100}
		}
		return out
	}
	xyz := c.toXYZD65()
	switch s {
	case csSRGB:
		out.c = cssTransfer(cssXYZToSRGB.mul(xyz), cssGamSRGB)
	case csSRGBLinear:
		out.c = cssXYZToSRGB.mul(xyz)
	case csDisplayP3:
		out.c = cssTransfer(cssXYZToP3.mul(xyz), cssGamSRGB)
	case csA98:
		out.c = cssTransfer(cssXYZToA98.mul(xyz), cssGamA98)
	case csProPhoto:
		out.c = cssTransfer(cssXYZToProPhoto.mul(cssD65ToD50.mul(xyz)), cssGamProPhoto)
	case csRec2020:
		out.c = cssTransfer(cssXYZToRec2020.mul(xyz), cssGam2020)
	case csXYZD50:
		out.c = cssD65ToD50.mul(xyz)
	case csXYZD65:
		out.c = xyz
	case csLab:
		out.c = cssXYZToLab(cssD65ToD50.mul(xyz))
	case csLCH:
		out.c = cssToPolar(cssXYZToLab(cssD65ToD50.mul(xyz)), 0.0015)
	case csOklab:
		out.c = cssXYZToOklab(xyz)
	case csOklch:
		out.c = cssToPolar(cssXYZToOklab(xyz), 0.000004)
	}
	return out
}

// cssAnalogous gives the analogous component set of a component (CSS Color
// 4 §12.2): reds, greens, blues, lightness, colorfulness, hue, opponent a,
// opponent b; -1 for none.
func cssAnalogous(s cssColorSpace, i int) int {
	switch s {
	case csLab, csOklab:
		return [3]int{3, 6, 7}[i]
	case csLCH, csOklch:
		return [3]int{3, 4, 5}[i]
	case csHSL:
		return [3]int{5, 4, 3}[i]
	case csHWB:
		return [3]int{5, -1, -1}[i]
	}
	return i // the RGB and XYZ spaces: reds, greens, blues
}

// toForInterpolation converts a color into an interpolation space,
// carrying its missing components forward to the analogous ones (CSS Color
// 4 §12.4).
func (c cssColor) toForInterpolation(s cssColorSpace) cssColor {
	if c.space == s {
		return c
	}
	out := c.to(s)
	for i, v := range c.c {
		if !math.IsNaN(v) {
			continue
		}
		a := cssAnalogous(c.space, i)
		if a < 0 {
			continue
		}
		for j := range out.c {
			if cssAnalogous(s, j) == a {
				out.c[j] = math.NaN()
			}
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Interpolation (CSS Color 4 §12, CSS Color 5 color-mix())

type cssHueMethod uint8

const (
	hueShorter cssHueMethod = iota
	hueLonger
	hueIncreasing
	hueDecreasing
)

var cssHueMethodNames = [...]string{"shorter", "longer", "increasing", "decreasing"}

// cssInterpolate mixes two colors in space s: t is the weight of b.
func cssInterpolate(a, b cssColor, t float64, s cssColorSpace, hm cssHueMethod) cssColor {
	a, b = a.toForInterpolation(s), b.toForInterpolation(s)
	// a component missing in one color takes the other's value
	for i := range a.c {
		switch {
		case math.IsNaN(a.c[i]) && !math.IsNaN(b.c[i]):
			a.c[i] = b.c[i]
		case math.IsNaN(b.c[i]) && !math.IsNaN(a.c[i]):
			b.c[i] = a.c[i]
		}
	}
	switch {
	case math.IsNaN(a.alpha) && !math.IsNaN(b.alpha):
		a.alpha = b.alpha
	case math.IsNaN(b.alpha) && !math.IsNaN(a.alpha):
		b.alpha = a.alpha
	}
	hue := -1
	if s.polar() {
		hue = s.hueIndex()
	}
	alpha := math.NaN()
	if !math.IsNaN(a.alpha) {
		alpha = a.alpha*(1-t) + b.alpha*t
	}
	// premultiplied alpha, except for the hue
	pa, pb := a.alpha, b.alpha
	if math.IsNaN(pa) {
		pa, pb = 1, 1
	}
	out := cssColor{space: s, alpha: alpha}
	if hue >= 0 && !math.IsNaN(a.c[hue]) {
		h1, h2 := a.c[hue], b.c[hue]
		d := h2 - h1
		switch hm {
		case hueShorter:
			if d > 180 {
				h1 += 360
			} else if d < -180 {
				h2 += 360
			}
		case hueLonger:
			if d > 0 && d < 180 {
				h1 += 360
			} else if d > -180 && d <= 0 {
				h2 += 360
			}
		case hueIncreasing:
			if d < 0 {
				h2 += 360
			}
		case hueDecreasing:
			if d > 0 {
				h1 += 360
			}
		}
		a.c[hue], b.c[hue] = h1, h2
	}
	for i := range out.c {
		x, y := a.c[i], b.c[i]
		if math.IsNaN(x) {
			out.c[i] = math.NaN()
			continue
		}
		if i == hue {
			h := math.Mod(x*(1-t)+y*t, 360)
			if h < 0 {
				h += 360
			}
			out.c[i] = h
			continue
		}
		v := x*pa*(1-t) + y*pb*t
		if am := pa*(1-t) + pb*t; am != 0 {
			v /= am
		}
		out.c[i] = v
	}
	return out
}

// ---------------------------------------------------------------------------
// Parsing

// cssColorParser parses colors; cur is the current color (currentcolor),
// nil when it is not known, in which case currentcolor reads as black and
// usedCur records that it was read. dark picks the dark colors of
// light-dark() and of the system colors.
type cssColorParser struct {
	cur     *cssColor
	usedCur bool
	dark    bool
}

// cssModernColorFunction reports whether a color function is parsed here:
// the ones that keep a color space, color-mix(), contrast-color(), and
// rgb()/hsl()/hwb() in the relative syntax.
func cssModernColorFunction(v *cssValue) bool {
	if !v.fn {
		return false
	}
	switch strings.ToLower(v.tok.value) {
	case "lab", "lch", "oklab", "oklch", "color", "color-mix", "contrast-color":
		return true
	case "rgb", "rgba", "hsl", "hsla", "hwb":
		return cssRelativeOrigin(v) != nil
	}
	return false
}

// cssRelativeOrigin returns the arguments after "from" of a color function
// in the relative syntax, or nil.
func cssRelativeOrigin(v *cssValue) []cssValue {
	args := cssTrimWS(v.children)
	if len(args) > 0 && args[0].isIdent("from") {
		return cssTrimWS(args[1:])
	}
	return nil
}

// color parses any color.
func (p *cssColorParser) color(v *cssValue) (cssColor, bool) {
	if v.isIdent("currentcolor") {
		p.usedCur = true
		if p.cur != nil {
			return *p.cur, true
		}
		return cssColor{space: csSRGB, alpha: 1, legacy: true}, true
	}
	if cssModernColorFunction(v) {
		return p.modern(v)
	}
	if v.fn && strings.EqualFold(v.tok.value, "light-dark") {
		l, d, ok := cssLightDarkArgs(v)
		if !ok {
			return cssColor{}, false
		}
		if p.dark {
			l, d = d, l
		}
		// (both must be colors; currentcolor is read only if used)
		q := cssColorParser{cur: p.cur, dark: p.dark}
		if _, ok := q.color(d); !ok {
			return cssColor{}, false
		}
		return p.color(l)
	}
	c, kw, ok := cssParseColorIn(v, p.dark)
	if !ok || kw != "" {
		return cssColor{}, false
	}
	return cssColorFromRGBA(c), true
}

func (p *cssColorParser) modern(v *cssValue) (cssColor, bool) {
	name := strings.ToLower(v.tok.value)
	switch name {
	case "color-mix":
		return p.colorMix(v)
	case "contrast-color":
		args := cssTrimWS(v.children)
		if len(args) != 1 {
			return cssColor{}, false
		}
		c, ok := p.color(&args[0])
		if !ok {
			return cssColor{}, false
		}
		return cssContrastColor(c), true
	}
	if from := cssRelativeOrigin(v); from != nil {
		return p.relative(name, from)
	}
	if name == "color" {
		args := cssTrimWS(v.children)
		if len(args) == 0 || !args[0].isToken(tkIdent) {
			return cssColor{}, false
		}
		s, ok := cssColorSpaceByName(args[0].tok.value, true)
		if !ok {
			return cssColor{}, false
		}
		return cssParseColorComponents(s, args[1:], false)
	}
	return cssParseColorComponents(cssFunctionSpace(name), v.children, false)
}

// cssFunctionSpace is the space of lab(), lch(), oklab() and oklch().
func cssFunctionSpace(name string) cssColorSpace {
	switch name {
	case "lab":
		return csLab
	case "lch":
		return csLCH
	case "oklab":
		return csOklab
	case "oklch":
		return csOklch
	case "hsl", "hsla":
		return csHSL
	case "hwb":
		return csHWB
	}
	return csSRGB
}

// cssColorComponent reads a number, a percentage (of pct100) or none (NaN).
func cssColorComponent(v *cssValue, pct100 float64) (float64, bool) {
	n, u, ok := cssColorNumber(v)
	if !ok {
		return 0, false
	}
	switch u {
	case "":
		return n, true
	case "%":
		return n / 100 * pct100, true
	case "none":
		return math.NaN(), true
	}
	return 0, false
}

// cssHueComponent reads a hue in degrees, normalized to [0, 360), or none.
func cssHueComponent(v *cssValue) (float64, bool) {
	if v.isIdent("none") {
		return math.NaN(), true
	}
	h, ok := cssHue(v)
	return h, ok
}

// cssAlphaComponent reads an alpha (1 when absent), clamped to [0, 1], or
// none.
func cssAlphaComponent(v *cssValue) (float64, bool) {
	if v == nil {
		return 1, true
	}
	if v.isIdent("none") {
		return math.NaN(), true
	}
	return cssAlphaValue(v)
}

// cssParseColorComponents parses the three components and the alpha of a
// color in the modern syntax (CSS Color 4 §5.1, §8.1, §8.2, §9.1, §9.2,
// §10.1).
//
// rgbFn selects rgb()'s channels, which run from 0 to 255, over color(srgb
// …)'s.
func cssParseColorComponents(s cssColorSpace, children []cssValue, rgbFn bool) (cssColor, bool) {
	args, alpha, legacy, ok := cssColorArgs(children)
	if !ok || legacy {
		return cssColor{}, false
	}
	a, ok := cssAlphaComponent(alpha)
	if !ok {
		return cssColor{}, false
	}
	c := cssColor{space: s, alpha: a}
	clamp := func(x, lo, hi float64) float64 {
		if math.IsNaN(x) {
			return x
		}
		return math.Max(lo, math.Min(hi, x))
	}
	comp := func(i int, pct100 float64) bool {
		x, ok := cssColorComponent(&args[i], pct100)
		c.c[i] = x
		return ok
	}
	switch s {
	case csLab:
		if !comp(0, 100) || !comp(1, 125) || !comp(2, 125) {
			return cssColor{}, false
		}
		c.c[0] = clamp(c.c[0], 0, 100)
	case csOklab:
		if !comp(0, 1) || !comp(1, 0.4) || !comp(2, 0.4) {
			return cssColor{}, false
		}
		c.c[0] = clamp(c.c[0], 0, 1)
	case csLCH, csOklch:
		lmax, cmax := 100.0, 150.0
		if s == csOklch {
			lmax, cmax = 1, 0.4
		}
		h, ok := cssHueComponent(&args[2])
		if !comp(0, lmax) || !comp(1, cmax) || !ok {
			return cssColor{}, false
		}
		c.c[0] = clamp(c.c[0], 0, lmax)
		c.c[1] = clamp(c.c[1], 0, math.Inf(1))
		c.c[2] = h
	case csSRGB:
		if !rgbFn {
			for i := range 3 {
				if !comp(i, 1) {
					return cssColor{}, false
				}
			}
			break
		}
		// rgb() in the relative syntax
		for i := range 3 {
			if !comp(i, 255) {
				return cssColor{}, false
			}
			c.c[i] = clamp(c.c[i], 0, 255) / 255
		}
	case csHSL, csHWB:
		h, ok := cssHueComponent(&args[0])
		if !ok || !comp(1, 100) || !comp(2, 100) {
			return cssColor{}, false
		}
		c.c[0] = h
		c.c[1] = clamp(c.c[1], 0, 100)
		c.c[2] = clamp(c.c[2], 0, 100)
	default: // color(): the predefined RGB and XYZ spaces
		for i := range 3 {
			if !comp(i, 1) {
				return cssColor{}, false
			}
		}
	}
	return c, true
}

// colorMix parses color-mix() (CSS Color 5 §3).
func (p *cssColorParser) colorMix(v *cssValue) (cssColor, bool) {
	m, ok := cssParseColorMix(v)
	if !ok {
		return cssColor{}, false
	}
	c1, ok1 := p.color(&m.c1)
	c2, ok2 := p.color(&m.c2)
	if !ok1 || !ok2 {
		return cssColor{}, false
	}
	_, w2, mult := m.weights()
	out := cssInterpolate(c1, c2, w2, m.space, m.hue)
	if !math.IsNaN(out.alpha) {
		out.alpha *= mult
	}
	return out, true
}

type cssColorMix struct {
	space        cssColorSpace
	explicitIn   bool
	hue          cssHueMethod
	c1, c2       cssValue
	p1, p2       float64 // NaN when omitted
	p1Src, p2Src *cssValue
}

// cssParseColorMix parses color-mix([in <space> [<hue> hue]]?, <color>
// <percentage>?, <color> <percentage>?).
func cssParseColorMix(v *cssValue) (*cssColorMix, bool) {
	parts := cssSplitCommas(v.children)
	m := &cssColorMix{space: csOklab, p1: math.NaN(), p2: math.NaN()}
	if len(parts) == 3 {
		words := cssSplitSpaces(cssTrimWS(parts[0]))
		if len(words) < 2 || len(words[0]) != 1 || !words[0][0].isIdent("in") || len(words[1]) != 1 || !words[1][0].isToken(tkIdent) {
			return nil, false
		}
		s, ok := cssColorSpaceByName(words[1][0].tok.value, false)
		if !ok {
			return nil, false
		}
		m.space, m.explicitIn = s, true
		switch len(words) {
		case 2:
		case 4:
			if !s.polar() || len(words[2]) != 1 || len(words[3]) != 1 || !words[3][0].isIdent("hue") || !words[2][0].isToken(tkIdent) {
				return nil, false
			}
			found := false
			for i, n := range cssHueMethodNames {
				if strings.EqualFold(words[2][0].tok.value, n) {
					m.hue, found = cssHueMethod(i), true
				}
			}
			if !found {
				return nil, false
			}
		default:
			return nil, false
		}
		parts = parts[1:]
	}
	if len(parts) != 2 {
		return nil, false
	}
	for i, part := range parts {
		words := cssSplitSpaces(cssTrimWS(part))
		var col, pct *cssValue
		for _, w := range words {
			if len(w) != 1 {
				return nil, false
			}
			x := w[0]
			if n, u, ok := cssColorNumber(&x); ok && u == "%" && pct == nil {
				if n < 0 || n > 100 {
					return nil, false
				}
				pct = &x
				if i == 0 {
					m.p1 = n
				} else {
					m.p2 = n
				}
				continue
			}
			if col != nil {
				return nil, false
			}
			col = &x
		}
		if col == nil {
			return nil, false
		}
		if i == 0 {
			m.c1, m.p1Src = *col, pct
		} else {
			m.c2, m.p2Src = *col, pct
		}
	}
	// validate the colors
	var probe cssColorParser
	if _, ok := probe.color(&m.c1); !ok {
		return nil, false
	}
	if _, ok := probe.color(&m.c2); !ok {
		return nil, false
	}
	return m, true
}

// weights normalizes the percentages (CSS Color 5 §3.1): the weights of
// the two colors, summing to 1, and the alpha multiplier.
func (m *cssColorMix) weights() (w1, w2, mult float64) {
	p1, p2 := m.p1, m.p2
	switch {
	case math.IsNaN(p1) && math.IsNaN(p2):
		p1, p2 = 50, 50
	case math.IsNaN(p2):
		p2 = 100 - p1
	case math.IsNaN(p1):
		p1 = 100 - p2
	}
	sum := p1 + p2
	if sum == 0 { // Chrome mixes evenly and makes the result transparent
		return 0.5, 0.5, 0
	}
	mult = 1
	if sum < 100 {
		mult = sum / 100
	}
	return p1 / sum, p2 / sum, mult
}

// relative parses the relative color syntax (CSS Color 5 §4): the origin
// color's channels, in the function's space, are available as keywords.
func (p *cssColorParser) relative(name string, from []cssValue) (cssColor, bool) {
	if len(from) == 0 {
		return cssColor{}, false
	}
	origin, ok := p.color(&from[0])
	if !ok {
		return cssColor{}, false
	}
	rest := cssTrimWS(from[1:])
	var s cssColorSpace
	var keys [3]string
	switch name {
	case "rgb", "rgba":
		s, keys = csSRGB, [3]string{"r", "g", "b"}
	case "hsl", "hsla":
		s, keys = csHSL, [3]string{"h", "s", "l"}
	case "hwb":
		s, keys = csHWB, [3]string{"h", "w", "b"}
	case "lab", "oklab":
		s, keys = cssFunctionSpace(name), [3]string{"l", "a", "b"}
	case "lch", "oklch":
		s, keys = cssFunctionSpace(name), [3]string{"l", "c", "h"}
	case "color":
		if len(rest) == 0 || !rest[0].isToken(tkIdent) {
			return cssColor{}, false
		}
		sp, ok := cssColorSpaceByName(rest[0].tok.value, true)
		if !ok {
			return cssColor{}, false
		}
		s, keys = sp, [3]string{"r", "g", "b"}
		if sp == csXYZD50 || sp == csXYZD65 {
			keys = [3]string{"x", "y", "z"}
		}
		rest = rest[1:]
	default:
		return cssColor{}, false
	}
	rgbFn := name == "rgb" || name == "rgba"
	oc := origin.to(s)
	vals := map[string]float64{}
	for i, k := range keys {
		x := oc.c[i]
		if math.IsNaN(x) {
			x = 0
		}
		if rgbFn {
			x *= 255
		}
		vals[k] = x
	}
	a := oc.alpha
	if math.IsNaN(a) {
		a = 0
	}
	vals["alpha"] = a
	args := cssSubstituteChannels(rest, vals)
	c, ok := cssParseColorComponents(s, args, rgbFn)
	if !ok {
		return cssColor{}, false
	}
	return c, true
}

// cssSubstituteChannels replaces channel keywords with their values.
func cssSubstituteChannels(vals []cssValue, keys map[string]float64) []cssValue {
	out := make([]cssValue, len(vals))
	for i, v := range vals {
		switch {
		case v.isToken(tkIdent):
			if x, ok := keys[strings.ToLower(v.tok.value)]; ok {
				v = cssValue{tok: cssTk{typ: tkNumber, num: x, repr: strconv.FormatFloat(x, 'g', -1, 64)}}
			}
		case v.fn || v.block != 0:
			v.children = cssSubstituteChannels(v.children, keys)
		}
		out[i] = v
	}
	return out
}

// cssContrastColor resolves contrast-color(): white or black, whichever
// contrasts more with the color (WCAG 2.1 contrast ratio).
func cssContrastColor(c cssColor) cssColor {
	y := c.to(csXYZD65).c[1]
	y = math.Max(0, math.Min(1, y))
	white := cssColor{space: csSRGB, c: [3]float64{1, 1, 1}, alpha: 1, legacy: true}
	if 1.05/(y+0.05) >= (y+0.05)/0.05 {
		return white
	}
	return cssColor{space: csSRGB, alpha: 1, legacy: true}
}

// ---------------------------------------------------------------------------
// Serialization (CSS Color 4 §15)

// cssColorNumString formats a component the way Chrome does: six
// significant digits.
func cssColorNumString(x float64) string {
	if math.IsNaN(x) {
		return "none"
	}
	if math.Abs(x) < 1e-10 {
		return "0"
	}
	s := strconv.FormatFloat(x, 'g', 6, 64)
	if i := strings.IndexByte(s, 'e'); i >= 0 {
		// Chrome writes e-9, not e-09
		mant, exp := s[:i], s[i+1:]
		sign := ""
		if exp[0] == '-' || exp[0] == '+' {
			if exp[0] == '-' {
				sign = "-"
			}
			exp = exp[1:]
		}
		exp = strings.TrimLeft(exp, "0")
		if sign == "" {
			sign = "+"
		}
		s = mant + "e" + sign + exp
	}
	return s
}

// String serializes a computed color: rgb() for the legacy syntaxes, the
// function of its space for Lab, LCH, OKLab and OKLCH, else color(); HSL
// and HWB results are written as color(srgb …).
func (c cssColor) String() string {
	if c.legacy {
		return c.rgba().String()
	}
	if c.space == csHSL || c.space == csHWB {
		c = c.to(csSRGB)
	}
	var b strings.Builder
	switch c.space {
	case csLab, csLCH, csOklab, csOklch:
		b.WriteString(cssColorSpaceNames[c.space])
		b.WriteByte('(')
	default:
		b.WriteString("color(")
		b.WriteString(cssColorSpaceNames[c.space])
		b.WriteByte(' ')
	}
	for i, x := range c.c {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(cssColorNumString(x))
	}
	if math.IsNaN(c.alpha) || c.alpha < 1 {
		b.WriteString(" / ")
		b.WriteString(cssColorNumString(c.alpha))
	}
	b.WriteByte(')')
	return b.String()
}

// cssModernColorSpecified serializes the specified value of a color handled
// here: components normalized (percentages as numbers, hues in degrees),
// and color-mix() and the relative syntax kept with their colors
// serialized.
func cssModernColorSpecified(v *cssValue) (string, bool) {
	var p cssColorParser
	c, ok := p.modern(v)
	if !ok {
		return "", false
	}
	name := strings.ToLower(v.tok.value)
	switch name {
	case "color-mix":
		m, _ := cssParseColorMix(v)
		var b strings.Builder
		b.WriteString("color-mix(")
		if m.space != csOklab {
			b.WriteString("in ")
			b.WriteString(cssColorSpaceNames[m.space])
			if m.hue != hueShorter {
				b.WriteString(" " + cssHueMethodNames[m.hue] + " hue")
			}
			b.WriteString(", ")
		}
		p1, p2 := m.p1, m.p2
		switch {
		case math.IsNaN(p1) && !math.IsNaN(p2):
			p1 = 100 - p2
		case math.IsNaN(p2) && !math.IsNaN(p1):
			p2 = 100 - p1
		}
		if p1 == 50 && p2 == 50 {
			p1, p2 = math.NaN(), math.NaN()
		}
		item := func(col *cssValue, pct float64) {
			s, _ := cssColorSpecified(col)
			b.WriteString(s)
			if !math.IsNaN(pct) {
				b.WriteString(" " + cssNumberString(pct) + "%")
			}
		}
		item(&m.c1, p1)
		b.WriteString(", ")
		item(&m.c2, p2)
		b.WriteByte(')')
		return b.String(), true
	case "contrast-color":
		args := cssTrimWS(v.children)
		s, _ := cssColorSpecified(&args[0])
		return "contrast-color(" + s + ")", true
	}
	if from := cssRelativeOrigin(v); from != nil {
		s, _ := cssColorSpecified(&from[0])
		rest := cssTrimWS(from[1:])
		out := name + "(from " + s
		if name == "color" && len(rest) > 0 {
			sp, _ := cssColorSpaceByName(rest[0].tok.value, true)
			out += " " + cssColorSpaceNames[sp]
			rest = cssTrimWS(rest[1:])
		}
		if len(rest) > 0 {
			out += " " + cssSerializeValues(rest)
		}
		return out + ")", true
	}
	// components as computed, but calc() kept around the ones written so
	args := cssTrimWS(v.children)
	if name == "color" {
		args = cssTrimWS(args[1:])
	}
	var comps []cssValue
	var alpha *cssValue
	for i := 0; i < len(args); i++ {
		if args[i].isWS() {
			continue
		}
		if args[i].isDelim("/") {
			rest := cssTrimWS(args[i+1:])
			alpha = &rest[0]
			break
		}
		comps = append(comps, args[i])
	}
	s := c.String()
	if !strings.Contains(cssSerializeValues(args), "(") {
		return s, true
	}
	// rebuild with calc() wrappers
	open := strings.IndexByte(s, '(') + 1
	if name == "color" {
		open = strings.IndexByte(s, ' ') + 1
	}
	inner := s[open : len(s)-1]
	words := strings.Fields(strings.ReplaceAll(inner, " / ", " "))
	for i := range comps {
		if comps[i].fn && i < len(words) {
			words[i] = "calc(" + words[i] + ")"
		}
	}
	out := s[:open] + strings.Join(words[:3], " ")
	if len(words) > 3 {
		a := words[3]
		if alpha != nil && alpha.fn {
			a = "calc(" + a + ")"
		}
		out += " / " + a
	}
	return out + ")", true
}

// cssModernColorComputed computes a color handled here: cur is the
// current color's computed value ("" when unknown, which keeps a color
// that reads currentcolor as specified).
func cssModernColorComputed(v *cssValue, cur string, dark bool) (string, bool) {
	p := cssColorParser{dark: dark}
	if cur != "" {
		vals := cssTrimWS(cssParseComponents(cur))
		if len(vals) == 1 {
			var q cssColorParser
			if cc, ok := q.color(&vals[0]); ok {
				p.cur = &cc
			}
		}
	}
	c, ok := p.modern(v)
	if !ok {
		return "", false
	}
	if p.usedCur && p.cur == nil {
		return cssModernColorSpecified(v)
	}
	return c.String(), true
}

// cssParseColorNRGBA parses a color value for painting, current being
// currentcolor (paint.SVG's ParseColor).
func cssParseColorNRGBA(v string, current color.NRGBA) (color.NRGBA, bool) {
	c, ok := cssParsePaintColor(v, current)
	if !ok {
		return color.NRGBA{}, false
	}
	return c.nrgba(), true
}

func cssPaintColor(current color.NRGBA) cssColor {
	return cssColor{space: csSRGB, alpha: float64(current.A) / 255, legacy: true,
		c: [3]float64{float64(current.R) / 255, float64(current.G) / 255, float64(current.B) / 255}}
}

func cssParsePaintColor(v string, current color.NRGBA) (cssColor, bool) {
	vals := cssTrimWS(cssParseComponents(v))
	if len(vals) != 1 {
		return cssColor{}, false
	}
	cur := cssPaintColor(current)
	p := cssColorParser{cur: &cur}
	return p.color(&vals[0])
}

func (c cssColor) nrgba() color.NRGBA {
	rgba := c.rgba()
	cl := func(f float64) uint8 { return uint8(math.Max(0, math.Min(255, math.Round(f)))) }
	return color.NRGBA{cl(rgba.r), cl(rgba.g), cl(rgba.b), cl(rgba.a * 255)}
}
