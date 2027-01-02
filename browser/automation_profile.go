package browser

import (
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/js"
)

// A Profile is the device scout presents to pages and servers. All of its
// values are derived from the user agent (and the viewport), so that
// navigator.platform, navigator.userAgentData, the Sec-CH-UA request headers,
// the screen and the window sizes agree with each other, as they do in a
// real browser. What the browser is told of the computer it runs on
// (Options.Device) and of the window it shows the page in (Page.SetWindow)
// goes before what is derived.
type Profile struct {
	UserAgent string
	// Chromium is true for Chrome/Edge user agents: only they have
	// navigator.userAgentData and send client hints.
	Chromium        bool
	Engine          string  // "chromium", "webkit", "gecko", "scout" or "" (unknown)
	Brands          []Brand // major versions, with Chromium's GREASE brand
	FullVersionList []Brand
	FullVersion     string
	Mobile          bool
	Platform        string // navigator.platform: MacIntel, Win32, Linux x86_64…
	UAPlatform      string // userAgentData.platform / Sec-CH-UA-Platform: macOS, Windows…
	PlatformVersion string
	Architecture    string // x86, arm
	Bitness         string
	Vendor          string
	Languages       []string

	HardwareConcurrency, DeviceMemory, MaxTouchPoints int

	// Screen and window geometry in CSS pixels. The window sits at the top
	// left of the available screen area, unless Page.SetWindow placed it;
	// OuterHeight includes the browser's tab strip and toolbar.
	ScreenWidth, ScreenHeight int
	AvailTop, AvailBottom     int // menu bar / taskbar
	AvailLeft, AvailRight     int // a dock or taskbar at the side
	WindowX, WindowY          int
	OuterWidth, OuterHeight   int
	DevicePixelRatio          float64
	ColorDepth                int
	extended                  bool // further screens
}

// Brand is one entry of a brand list (userAgentData.brands, Sec-CH-UA).
type Brand struct {
	Brand   string `json:"brand"`
	Version string `json:"version"`
}

var (
	reChrome = regexp.MustCompile(`Chrome/(\d+)((?:\.\d+){0,3})`)
	reEdge   = regexp.MustCompile(`Edg/(\d+)((?:\.\d+){0,3})`)
	reMacOS  = regexp.MustCompile(`Mac OS X (\d+)[_.](\d+)`)
	reAndr   = regexp.MustCompile(`Android (\d+)`)
)

// chromeBuilds are the stable build numbers of Chrome milestones, used for
// full versions when the user agent carries the reduced form "131.0.0.0".
var chromeBuilds = map[int]string{
	120: "6099.109", 121: "6167.85", 122: "6261.94", 123: "6312.86", 124: "6367.91", 125: "6422.112",
	126: "6478.126", 127: "6533.88", 128: "6613.119", 129: "6668.89", 130: "6723.116", 131: "6778.85",
	132: "6834.110", 133: "6943.98", 134: "6998.88", 135: "7049.84", 136: "7103.92", 137: "7151.68",
	138: "7204.100", 139: "7258.66", 140: "7339.80", 141: "7390.65", 142: "7444.59", 143: "7499.192",
	159: "8154.59",
}

func fullVersion(major int, rest string) string {
	if rest != "" && rest != ".0.0.0" && strings.Count(rest, ".") == 3 {
		return strconv.Itoa(major) + rest
	}
	if b, ok := chromeBuilds[major]; ok {
		return strconv.Itoa(major) + ".0." + b
	}
	return strconv.Itoa(major) + ".0.0.0"
}

// greasedBrands builds Chromium's brand list: the browser's brands plus a
// "Not A Brand" entry whose spelling, version and position depend on the
// major version (Chromium's GREASE algorithm, so the list matches what that
// Chrome version really sends).
func greasedBrands(seed int, chromium, brand Brand, full bool) []Brand {
	chars := []string{" ", "(", ":", "-", ".", "/", ")", ";", "=", "?", "_"}
	versions := []string{"8", "99", "24"}
	g := Brand{Brand: "Not" + chars[seed%len(chars)] + "A" + chars[(seed+1)%len(chars)] + "Brand", Version: versions[seed%len(versions)]}
	if full {
		g.Version += ".0.0.0"
	}
	orders := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	o := orders[seed%len(orders)]
	out := make([]Brand, 3)
	out[o[0]], out[o[1]], out[o[2]] = g, chromium, brand
	return out
}

type screenSize struct {
	w, h int
	dpr  float64
}

var (
	macScreens     = []screenSize{{1440, 900, 2}, {1512, 982, 2}, {1680, 1050, 2}, {1728, 1117, 2}, {1920, 1080, 1}, {2560, 1440, 1}, {3008, 1692, 1}, {3840, 2160, 1}}
	desktopScreens = []screenSize{{1366, 768, 1}, {1536, 864, 1.25}, {1920, 1080, 1}, {2560, 1440, 1}, {3840, 2160, 1}}
)

// A trailing compatibility comment is visible in the header and navigator,
// but its tokens do not select browser features or client hints.
func userAgentProducts(ua string) string {
	if base, comment, ok := strings.Cut(ua, " (like "); ok && strings.HasSuffix(comment, ")") {
		return base
	}
	return ua
}

// DeriveProfile computes the profile for a user agent, the preferred
// languages (nil means en-US, en) and the viewport (inner window) size.
func DeriveProfile(ua string, languages []string, viewportW, viewportH int) Profile {
	p := Profile{
		UserAgent: ua, Languages: languages, HardwareConcurrency: 8, DeviceMemory: 8, ColorDepth: 24,
		DevicePixelRatio: 1, Platform: "MacIntel", Vendor: "Google Inc.",
	}
	ua = userAgentProducts(ua)
	if len(p.Languages) == 0 {
		p.Languages = []string{"en-US", "en"}
	}
	toolbar := 85
	screens := desktopScreens
	switch {
	case strings.Contains(ua, "Windows NT"):
		p.Platform, p.UAPlatform, p.PlatformVersion = "Win32", "Windows", "15.0.0"
		p.Architecture, p.Bitness, p.AvailBottom = "x86", "64", 48
	case strings.Contains(ua, "iPhone") || strings.Contains(ua, "iPad"):
		p.Platform, p.Vendor, p.Mobile, p.MaxTouchPoints, p.DevicePixelRatio = "iPhone", "Apple Computer, Inc.", true, 5, 3
		if strings.Contains(ua, "iPad") {
			p.Platform = "MacIntel"
		}
	case strings.Contains(ua, "Android"):
		p.Platform, p.UAPlatform, p.Mobile, p.MaxTouchPoints, p.DevicePixelRatio = "Linux armv81", "Android", strings.Contains(ua, "Mobile"), 5, 2.625
		if m := reAndr.FindStringSubmatch(ua); m != nil {
			p.PlatformVersion = m[1] + ".0.0"
		}
	case strings.Contains(ua, "Macintosh"):
		p.Platform, p.UAPlatform, p.PlatformVersion = "MacIntel", "macOS", "15.1.0"
		p.Architecture, p.Bitness, p.AvailTop, screens, toolbar = "arm", "64", 25, macScreens, 87
		if m := reMacOS.FindStringSubmatch(ua); m != nil && m[1] != "10" {
			p.PlatformVersion = m[1] + "." + m[2] + ".0"
		}
	case strings.Contains(ua, "CrOS"):
		p.Platform, p.UAPlatform, p.PlatformVersion, p.Architecture, p.Bitness = "Linux x86_64", "Chrome OS", "16002.44.0", "x86", "64"
	case strings.Contains(ua, "Linux"):
		p.Platform, p.UAPlatform, p.PlatformVersion, p.Architecture, p.Bitness = "Linux x86_64", "Linux", "6.8.0", "x86", "64"
	}
	switch {
	case strings.Contains(ua, "Firefox/"):
		p.Engine, p.Vendor, p.DeviceMemory = "gecko", "", 0
	case strings.Contains(ua, "Chrome/") || strings.Contains(ua, "CriOS/"):
		p.Engine = "chromium"
	case strings.Contains(ua, " Scout/") || strings.HasPrefix(ua, "Scout/"):
		p.Engine, p.Vendor = "scout", ""
	case strings.Contains(ua, "AppleWebKit/") && strings.Contains(ua, "Safari/"):
		// Safari: no navigator.deviceMemory, no client hints.
		p.Engine, p.Vendor, p.DeviceMemory = "webkit", "Apple Computer, Inc.", 0
		if strings.Contains(ua, "Macintosh") {
			toolbar = 82
		}
	}

	if m := reChrome.FindStringSubmatch(ua); m != nil && strings.HasPrefix(ua, "Mozilla/") {
		major, _ := strconv.Atoi(m[1])
		full := fullVersion(major, m[2])
		p.Chromium, p.FullVersion = true, full
		brand, brandFull := Brand{"Google Chrome", m[1]}, Brand{"Google Chrome", full}
		if e := reEdge.FindStringSubmatch(ua); e != nil {
			brand, brandFull = Brand{"Microsoft Edge", e[1]}, Brand{"Microsoft Edge", e[1] + e[2]}
			if strings.Count(e[2], ".") != 3 {
				brandFull.Version = e[1] + ".0.0.0"
			}
			p.FullVersion = brandFull.Version
		}
		p.Brands = greasedBrands(major, Brand{"Chromium", m[1]}, brand, false)
		p.FullVersionList = greasedBrands(major, Brand{"Chromium", full}, brandFull, true)
	}

	// Window and screen.
	p.OuterWidth, p.OuterHeight = viewportW, viewportH+toolbar
	if p.Mobile {
		p.OuterHeight = viewportH
		p.ScreenWidth, p.ScreenHeight = viewportW, viewportH+80
		return p
	}
	needH := p.OuterHeight + p.AvailTop + p.AvailBottom
	p.ScreenWidth, p.ScreenHeight = viewportW, needH
	for _, s := range screens {
		if s.w >= p.OuterWidth && s.h >= needH {
			p.ScreenWidth, p.ScreenHeight, p.DevicePixelRatio = s.w, s.h, s.dpr
			break
		}
	}
	p.WindowY = p.AvailTop
	return p
}

// AcceptLanguage is the Accept-Language header for the profile's languages.
func (p Profile) AcceptLanguage() string {
	var sb strings.Builder
	for i, l := range p.Languages {
		if i > 0 {
			q := 1 - 0.1*float64(i)
			if q < 0.1 {
				q = 0.1
			}
			sb.WriteString("," + l + ";q=" + strconv.FormatFloat(q, 'f', 1, 64))
			continue
		}
		sb.WriteString(l)
	}
	return sb.String()
}

func brandHeader(bs []Brand) string {
	parts := make([]string, len(bs))
	for i, b := range bs {
		parts[i] = strconv.Quote(b.Brand) + ";v=" + strconv.Quote(b.Version)
	}
	return strings.Join(parts, ", ")
}

// SecCHUA is the Sec-CH-UA header value ("" for non-Chromium agents).
func (p Profile) SecCHUA() string { return brandHeader(p.Brands) }

// potentiallyTrustworthy reports whether u is a secure context origin, the
// only destinations Chromium sends client hints to.
func potentiallyTrustworthy(u *url.URL) bool {
	if u == nil {
		return false
	}
	switch u.Scheme {
	case "https", "wss", "file":
		return true
	}
	h := strings.ToLower(u.Hostname())
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// isSecureContext reports whether the document is a secure context: its
// URL is potentially trustworthy, and so are its ancestors' (as Chrome
// checks the frame tree). about:blank, about:srcdoc and data: documents
// count as trustworthy themselves, so a hidden iframe of an https page is
// secure, as in Chrome.
func (c *Context) isSecureContext() bool {
	if !trustworthyDocumentURL(c.url) {
		return false
	}
	if c.fr != nil && c.fr.frame != nil {
		for f := c.fr.frame.parent; f != nil; f = f.parent {
			if f.ctx != nil && f.ctx != c && !trustworthyDocumentURL(f.ctx.url) {
				return false
			}
		}
	}
	return true
}

// trustworthyDocumentURL is "Is url potentially trustworthy?" of Secure
// Contexts for a document's URL.
func trustworthyDocumentURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	switch u.Scheme {
	case "about", "data":
		return true
	case "blob":
		inner, err := url.Parse(urlOrigin(u))
		return err == nil && potentiallyTrustworthy(inner)
	}
	return potentiallyTrustworthy(u)
}

// profileFrom is what the page's profile is computed from, next to the
// browser's options.
type profileFrom struct {
	ua     string
	w, h   int
	scale  float64
	window Window
}

// viewportSize is the page's viewport, in CSS px.
func (p *Page) viewportSize() (w, h int) {
	if p.viewportW > 0 {
		return p.viewportW, p.viewportH
	}
	return p.b.opts.ViewportWidth, p.b.opts.ViewportHeight
}

// profile returns the page's current profile.
func (p *Page) profile() Profile {
	p = p.tab()
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	w, h := p.viewportSize()
	from := profileFrom{p.userAgent, w, h, p.deviceScale, p.window}
	if from.ua == "" {
		from.ua = p.b.opts.UserAgent
	}
	if p.profKnown && p.profFrom == from {
		return p.prof
	}
	prof := DeriveProfile(from.ua, p.b.opts.Languages, w, h)
	p.b.opts.Device.describe(&prof)
	p.window.place(&prof)
	if from.scale > 0 {
		prof.DevicePixelRatio = from.scale
	}
	p.prof, p.profFrom, p.profKnown = prof, from, true
	return prof
}

// Profile returns the device profile the page presents.
func (p *Page) Profile() Profile { return p.profile() }

// identify sets the identity headers of a request: User-Agent,
// Accept-Language and, for Chromium agents and secure destinations, the
// low-entropy client hints (as Chrome does by default).
func (p *Page) identify(u *url.URL, h http.Header) {
	prof := p.profile()
	if h.Get("User-Agent") == "" {
		h.Set("User-Agent", prof.UserAgent)
	}
	if h.Get("Accept-Language") == "" {
		h.Set("Accept-Language", prof.AcceptLanguage())
	}
	if !prof.Chromium {
		return
	}
	if potentiallyTrustworthy(u) {
		h.Set("Sec-Ch-Ua", prof.SecCHUA())
		h.Set("Sec-Ch-Ua-Mobile", map[bool]string{true: "?1", false: "?0"}[prof.Mobile])
		h.Set("Sec-Ch-Ua-Platform", strconv.Quote(prof.UAPlatform))
	} else {
		h.Del("Sec-Ch-Ua")
		h.Del("Sec-Ch-Ua-Mobile")
		h.Del("Sec-Ch-Ua-Platform")
	}
}

// installUAData defines navigator.userAgentData (secure contexts only, as in
// Chromium) on the Navigator class.
func (c *Context) installUAData(nav *class, prof Profile) {
	if !prof.Chromium || !c.isSecureContext() {
		return
	}
	vm := c.realm()
	cl := c.defineClass("NavigatorUAData", nil, nil)
	brands := func(bs []Brand) js.Value {
		arr := make([]any, len(bs))
		for i, b := range bs {
			o := vm.NewObject()
			_ = o.Set("brand", js.Str(b.Brand))
			_ = o.Set("version", js.Str(b.Version))
			freeze(vm, o.Value())
			arr[i] = o
		}
		a := toValue(vm, arr).Object()
		freeze(vm, a.Value())
		return a.Value()
	}
	low := brands(prof.Brands)
	cl.getter("brands", func(js.Value) (js.Value, error) { return low, nil })
	cl.getter("mobile", func(js.Value) (js.Value, error) { return js.Bool(prof.Mobile), nil })
	cl.getter("platform", func(js.Value) (js.Value, error) { return js.Str(prof.UAPlatform), nil })
	lowEntropy := func() *js.Object {
		o := vm.NewObject()
		_ = o.Set("brands", brands(prof.Brands))
		_ = o.Set("mobile", js.Bool(prof.Mobile))
		_ = o.Set("platform", js.Str(prof.UAPlatform))
		return o
	}
	cl.method("toJSON", func(*js.Call) (js.Value, error) { return lowEntropy().Value(), nil })
	cl.method("getHighEntropyValues", func(call *js.Call) (js.Value, error) {
		promise, resolve, reject := vm.NewPromise()
		hints := call.Arg(0)
		var list []string
		if err := exportTo(hints, &list); err != nil || hints.IsUndefined() {
			reject(newTypeError(vm, "Failed to execute 'getHighEntropyValues' on 'NavigatorUAData': The provided value cannot be converted to a sequence.").Value())
			return promise.Value(), nil
		}
		o := lowEntropy()
		for _, hnt := range list {
			switch hnt {
			case "architecture":
				_ = o.Set(hnt, js.Str(prof.Architecture))
			case "bitness":
				_ = o.Set(hnt, js.Str(prof.Bitness))
			case "formFactors":
				ff := "Desktop"
				if prof.Mobile {
					ff = "Mobile"
				}
				_ = o.Set(hnt, vm.NewArray(js.Str(ff)).Value())
			case "fullVersionList":
				_ = o.Set(hnt, brands(prof.FullVersionList))
			case "model":
				_ = o.Set(hnt, js.Str(""))
			case "platformVersion":
				_ = o.Set(hnt, js.Str(prof.PlatformVersion))
			case "uaFullVersion":
				_ = o.Set(hnt, js.Str(prof.FullVersion))
			case "wow64":
				_ = o.Set(hnt, js.Bool(false))
			}
		}
		resolve(o.Value())
		return promise.Value(), nil
	})
	data := cl.instance()
	nav.getter("userAgentData", func(js.Value) (js.Value, error) { return data.Value(), nil })
}

func freeze(vm *js.Realm, o js.Value) {
	if f, ok := assertFunction(jsGet(toObj(jsGet(vm.Global(), "Object")), "freeze")); ok {
		_, _ = f(js.Undefined, o)
	}
}
