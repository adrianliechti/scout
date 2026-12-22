package browser

import (
	"math"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

var htmlTagClass = map[string]string{
	"a": "HTMLAnchorElement", "area": "HTMLAreaElement", "audio": "HTMLAudioElement", "base": "HTMLBaseElement",
	"body": "HTMLBodyElement", "br": "HTMLBRElement", "button": "HTMLButtonElement", "canvas": "HTMLCanvasElement",
	"data": "HTMLDataElement", "datalist": "HTMLDataListElement", "details": "HTMLDetailsElement",
	"dialog": "HTMLDialogElement", "div": "HTMLDivElement", "dl": "HTMLDListElement", "embed": "HTMLEmbedElement",
	"fieldset": "HTMLFieldSetElement", "form": "HTMLFormElement", "h1": "HTMLHeadingElement", "h2": "HTMLHeadingElement",
	"h3": "HTMLHeadingElement", "h4": "HTMLHeadingElement", "h5": "HTMLHeadingElement", "h6": "HTMLHeadingElement",
	"head": "HTMLHeadElement", "hr": "HTMLHRElement", "html": "HTMLHtmlElement", "iframe": "HTMLIFrameElement",
	"img": "HTMLImageElement", "input": "HTMLInputElement", "label": "HTMLLabelElement", "legend": "HTMLLegendElement",
	"li": "HTMLLIElement", "link": "HTMLLinkElement", "map": "HTMLMapElement", "meta": "HTMLMetaElement",
	"meter": "HTMLMeterElement", "del": "HTMLModElement", "ins": "HTMLModElement", "object": "HTMLObjectElement",
	"ol": "HTMLOListElement", "optgroup": "HTMLOptGroupElement", "option": "HTMLOptionElement",
	"output": "HTMLOutputElement", "p": "HTMLParagraphElement", "picture": "HTMLPictureElement",
	"pre": "HTMLPreElement", "listing": "HTMLPreElement", "xmp": "HTMLPreElement", "progress": "HTMLProgressElement",
	"q": "HTMLQuoteElement", "blockquote": "HTMLQuoteElement", "script": "HTMLScriptElement",
	"select": "HTMLSelectElement", "slot": "HTMLSlotElement", "source": "HTMLSourceElement", "span": "HTMLSpanElement",
	"style": "HTMLStyleElement", "caption": "HTMLTableCaptionElement", "td": "HTMLTableCellElement",
	"th": "HTMLTableCellElement", "col": "HTMLTableColElement", "colgroup": "HTMLTableColElement",
	"table": "HTMLTableElement", "tr": "HTMLTableRowElement", "thead": "HTMLTableSectionElement",
	"tbody": "HTMLTableSectionElement", "tfoot": "HTMLTableSectionElement", "template": "HTMLTemplateElement",
	"textarea": "HTMLTextAreaElement", "time": "HTMLTimeElement", "title": "HTMLTitleElement",
	"track": "HTMLTrackElement", "ul": "HTMLUListElement", "video": "HTMLVideoElement", "frameset": "HTMLFrameSetElement",
	"frame": "HTMLFrameElement", "menu": "HTMLMenuElement", "font": "HTMLFontElement", "dir": "HTMLDirectoryElement",
	"marquee": "HTMLMarqueeElement", "param": "HTMLParamElement",
}

var knownHTMLElements = map[string]bool{}

func init() {
	for _, t := range strings.Fields(`article aside footer header main nav section abbr b bdi bdo cite code dd dfn dt em
	figcaption figure hgroup i kbd mark noscript rp rt ruby s samp small strong sub summary sup u var wbr address center
	search acronym big nobr noembed noframes plaintext strike tt basefont rb rtc`) {
		knownHTMLElements[t] = true
	}
}

// svgTagClass maps SVG element local names (case-sensitive) to their
// interfaces (svg.go defines the classes).
var svgTagClass = map[string]string{
	"g": "SVGGElement", "path": "SVGPathElement", "rect": "SVGRectElement", "circle": "SVGCircleElement",
	"text": "SVGTextElement", "use": "SVGUseElement", "image": "SVGImageElement", "title": "SVGTitleElement",
	"ellipse": "SVGEllipseElement", "line": "SVGLineElement", "polyline": "SVGPolylineElement",
	"polygon": "SVGPolygonElement", "a": "SVGAElement", "defs": "SVGDefsElement", "symbol": "SVGSymbolElement",
	"switch": "SVGSwitchElement", "foreignObject": "SVGForeignObjectElement", "view": "SVGViewElement",
	"desc": "SVGDescElement", "metadata": "SVGMetadataElement", "linearGradient": "SVGLinearGradientElement",
	"radialGradient": "SVGRadialGradientElement", "clipPath": "SVGClipPathElement", "mask": "SVGMaskElement",
	"marker": "SVGMarkerElement", "pattern": "SVGPatternElement", "stop": "SVGStopElement",
	"tspan": "SVGTSpanElement", "textPath": "SVGTextPathElement", "script": "SVGScriptElement",
}

// ---------------------------------------------------------------------------
// Attribute reflection helpers

func (c *Context) reflectString(cl *class, prop, attrName string) {
	cl.accessor(prop, func(this js.Value) (js.Value, error) {
		return js.Str(attr(c.thisElement(this), attrName)), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), attrName, toStr(v))
		return nil
	})
}

func (c *Context) reflectNullableString(cl *class, prop, attrName string) {
	cl.accessor(prop, func(this js.Value) (js.Value, error) {
		v, ok := getAttr(c.thisElement(this), attrName)
		return c.strOrNull(v, ok), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		if v.IsNull() {
			c.removeAttribute(n, attrName)
			return nil
		}
		c.setAttribute(n, attrName, toStr(v))
		return nil
	})
}

func (c *Context) reflectBool(cl *class, prop, attrName string) {
	cl.accessor(prop, func(this js.Value) (js.Value, error) {
		return js.Bool(hasAttr(c.thisElement(this), attrName)), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		if v.Truthy() {
			c.setAttribute(n, attrName, "")
		} else {
			c.removeAttribute(n, attrName)
		}
		return nil
	})
}

func (c *Context) reflectURL(cl *class, prop, attrName string) {
	cl.accessor(prop, func(this js.Value) (js.Value, error) {
		return js.Str(c.reflectedURL(c.thisElement(this), attrName)), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), attrName, toStr(v))
		return nil
	})
}

func (c *Context) reflectInt(cl *class, prop, attrName string, def int64, nonNegative bool) {
	cl.accessor(prop, func(this js.Value) (js.Value, error) {
		s, ok := getAttr(c.thisElement(this), attrName)
		if !ok {
			return js.Int(def), nil
		}
		v, ok := parseHTMLInt(s)
		if !ok || (nonNegative && v < 0) {
			return js.Int(def), nil
		}
		return js.Int(v), nil
	}, func(this js.Value, v js.Value) error {
		i := toInt(v)
		if nonNegative && i < 0 {
			return js.DOMException("IndexSizeError", "The value provided ("+strconv.FormatInt(i, 10)+") is negative.")
		}
		c.setAttribute(c.thisElement(this), attrName, strconv.FormatInt(i, 10))
		return nil
	})
}

func (c *Context) reflectEnum(cl *class, prop, attrName string, values []string, missing, invalid string) {
	cl.accessor(prop, func(this js.Value) (js.Value, error) {
		s, ok := getAttr(c.thisElement(this), attrName)
		if !ok {
			return js.Str(missing), nil
		}
		ls := strings.ToLower(s)
		for _, v := range values {
			if v == ls {
				return js.Str(v), nil
			}
		}
		return js.Str(invalid), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), attrName, toStr(v))
		return nil
	})
}

var htmlIntRe = regexp.MustCompile(`^[\t\n\f\r ]*([+-]?\d+)`)

func parseHTMLInt(s string) (int64, bool) {
	m := htmlIntRe.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	v, err := strconv.ParseInt(strings.TrimPrefix(m[1], "+"), 10, 64)
	if err != nil || v > math.MaxInt32 || v < math.MinInt32 {
		return 0, false
	}
	return v, true
}

// ---------------------------------------------------------------------------

func (c *Context) installHTMLClasses() {
	c.installTokenList()
	c.installStyleDecl()
	elem := c.classes()["Element"]
	he := c.defineClass("HTMLElement", elem, func(call *js.Call, this *js.Object) (*js.Object, error) {
		return c.constructCustomElement(call, this)
	})
	c.defineClass("HTMLUnknownElement", he, nil)

	// Shared by HTML and SVG elements.
	for _, cl := range []*class{he} {
		cl.getter("dataset", func(this js.Value) (js.Value, error) { return c.dataset(c.thisElement(this)), nil })
		cl.accessor("style", func(this js.Value) (js.Value, error) { return c.styleObject(c.thisElement(this)), nil },
			func(this js.Value, v js.Value) error {
				c.setAttribute(c.thisElement(this), "style", toStr(v))
				return nil
			})
		cl.method("focus", func(call *js.Call) (js.Value, error) {
			c.focus(c.thisElement(call.This()))
			return js.Undefined, nil
		})
		cl.method("blur", func(call *js.Call) (js.Value, error) {
			if n := c.thisElement(call.This()); c.focused == n {
				c.blur()
			}
			return js.Undefined, nil
		})
		cl.accessor("tabIndex", func(this js.Value) (js.Value, error) {
			n := c.thisElement(this)
			if v, ok := parseHTMLInt(attr(n, "tabindex")); ok {
				return js.Int(v), nil
			}
			return js.Int(int64(defaultTabIndex(n))), nil
		}, func(this js.Value, v js.Value) error {
			c.setAttribute(c.thisElement(this), "tabindex", strconv.FormatInt(toInt(v), 10))
			return nil
		})
		cl.accessor("nonce", func(this js.Value) (js.Value, error) { return js.Str(attr(c.thisElement(this), "nonce")), nil },
			func(this js.Value, v js.Value) error {
				c.setAttribute(c.thisElement(this), "nonce", toStr(v))
				return nil
			})
		c.reflectBool(cl, "autofocus", "autofocus")
	}
	c.defineHandlerProps(he.proto, globalEventHandlers)
	c.reflectString(he, "title", "title")
	c.reflectString(he, "lang", "lang")
	c.reflectString(he, "accessKey", "accesskey")
	c.reflectString(he, "autocapitalize", "autocapitalize")
	c.reflectString(he, "enterKeyHint", "enterkeyhint")
	c.reflectString(he, "inputMode", "inputmode")
	c.reflectNullableString(he, "popover", "popover")
	c.reflectBool(he, "inert", "inert")
	// Chrome's: EditContext (none can be made here), focusgroup and the
	// virtual keyboard policy
	he.accessor("editContext", func(this js.Value) (js.Value, error) {
		c.thisElement(this)
		return js.Null, nil
	}, func(this js.Value, v js.Value) error {
		c.thisElement(this)
		if !v.IsNull() {
			return js.TypeError("Failed to set the 'editContext' property on 'HTMLElement': Failed to convert value to 'EditContext'.")
		}
		return nil
	})
	he.accessor("focusGroup", func(this js.Value) (js.Value, error) {
		return c.tokenList(c.thisElement(this), "focusgroup"), nil
	}, func(this js.Value, v js.Value) error { // [PutForwards=value]
		c.setAttribute(c.thisElement(this), "focusgroup", toStr(v))
		return nil
	})
	c.reflectBool(he, "focusGroupStart", "focusgroupstart")
	c.reflectEnumerated(he, "virtualKeyboardPolicy", "virtualkeyboardpolicy", []string{"auto", "manual"}, "", "")
	c.reflectEnum(he, "dir", "dir", []string{"ltr", "rtl", "auto"}, "", "")
	he.accessor("hidden", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		v, ok := getAttr(n, "hidden")
		if !ok {
			return js.Bool(false), nil
		}
		if strings.EqualFold(v, "until-found") {
			return js.Str("until-found"), nil
		}
		return js.Bool(true), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		if s, ok := stringOf(v); ok && strings.EqualFold(s, "until-found") {
			c.setAttribute(n, "hidden", "until-found")
		} else if v.Truthy() {
			c.setAttribute(n, "hidden", "")
		} else {
			c.removeAttribute(n, "hidden")
		}
		return nil
	})
	he.accessor("translate", func(this js.Value) (js.Value, error) {
		for n := c.thisElement(this); n != nil && n.Type == html.ElementNode; n = n.Parent {
			if v, ok := getAttr(n, "translate"); ok {
				return js.Bool(!strings.EqualFold(v, "no")), nil
			}
		}
		return js.Bool(true), nil
	}, func(this js.Value, v js.Value) error {
		val := "no"
		if v.Truthy() {
			val = "yes"
		}
		c.setAttribute(c.thisElement(this), "translate", val)
		return nil
	})
	he.accessor("draggable", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		v := strings.ToLower(attr(n, "draggable"))
		if v == "true" {
			return js.Bool(true), nil
		}
		if v == "false" {
			return js.Bool(false), nil
		}
		return js.Bool(isTag(n, "img") || (isTag(n, "a") && hasAttr(n, "href"))), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "draggable", strconv.FormatBool(v.Truthy()))
		return nil
	})
	// writingSuggestions: "false" when the attribute is false, or missing
	// and the parent element's value is "false".
	he.accessor("writingSuggestions", func(this js.Value) (js.Value, error) {
		for n := c.thisElement(this); n != nil && n.Type == html.ElementNode; n = n.Parent {
			if v, ok := getAttr(n, "writingsuggestions"); ok {
				if strings.EqualFold(v, "false") {
					return js.Str("false"), nil
				}
				break
			}
		}
		return js.Str("true"), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "writingsuggestions", toStr(v))
		return nil
	})
	// autocorrect: the used autocorrection state.
	he.accessor("autocorrect", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if isTag(n, "input") && slices.Contains([]string{"url", "email", "password"}, inputType(n)) {
			return js.False, nil
		}
		state := func(n *html.Node) (bool, bool) {
			v, ok := getAttr(n, "autocorrect")
			return !strings.EqualFold(v, "off"), ok
		}
		if on, ok := state(n); ok {
			return js.Bool(on), nil
		}
		if isTag(n, "button", "fieldset", "input", "output", "select", "textarea") {
			if f := c.formOwner(n); f != nil {
				if on, ok := state(f); ok {
					return js.Bool(on), nil
				}
			}
		}
		return js.True, nil
	}, func(this js.Value, v js.Value) error {
		val := "off"
		if v.Truthy() {
			val = "on"
		}
		c.setAttribute(c.thisElement(this), "autocorrect", val)
		return nil
	})
	he.accessor("spellcheck", func(this js.Value) (js.Value, error) {
		for n := c.thisElement(this); n != nil && n.Type == html.ElementNode; n = n.Parent {
			if v, ok := getAttr(n, "spellcheck"); ok {
				if v == "" || strings.EqualFold(v, "true") {
					return js.Bool(true), nil
				}
				if strings.EqualFold(v, "false") {
					return js.Bool(false), nil
				}
			}
		}
		return js.Bool(true), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "spellcheck", strconv.FormatBool(v.Truthy()))
		return nil
	})
	he.accessor("contentEditable", func(this js.Value) (js.Value, error) {
		v, ok := getAttr(c.thisElement(this), "contenteditable")
		if !ok {
			return js.Str("inherit"), nil
		}
		switch strings.ToLower(v) {
		case "", "true":
			return js.Str("true"), nil
		case "false":
			return js.Str("false"), nil
		case "plaintext-only":
			return js.Str("plaintext-only"), nil
		}
		return js.Str("inherit"), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		s := strings.ToLower(toStr(v))
		switch s {
		case "inherit":
			c.removeAttribute(n, "contenteditable")
		case "true", "false", "plaintext-only":
			c.setAttribute(n, "contenteditable", s)
		default:
			return js.DOMException("SyntaxError", "The value provided ('"+toStr(v)+"') is not one of 'true', 'false', 'plaintext-only', or 'inherit'.")
		}
		return nil
	})
	he.getter("isContentEditable", func(this js.Value) (js.Value, error) { return js.Bool(c.isEditable(c.thisElement(this))), nil })
	he.accessor("innerText", func(this js.Value) (js.Value, error) {
		return js.Str(c.innerText(c.thisElement(this))), nil // css_innertext.go
	}, func(this js.Value, v js.Value) error {
		c.setInnerText(c.thisElement(this), htmlString(v))
		return nil
	})
	he.accessor("outerText", func(this js.Value) (js.Value, error) {
		return js.Str(c.innerText(c.thisElement(this))), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		if n.Parent == nil {
			return js.DOMException("NoModificationAllowedError", "The element has no parent.")
		}
		t := newText(htmlString(v))
		c.insertBefore(n.Parent, t, n)
		c.removeNode(n)
		return nil
	})
	he.getter("offsetParent", func(this js.Value) (js.Value, error) {
		if p := c.cssOffsetParent(c.thisElement(this)); p != nil { // css_innertext.go
			return c.wrap(p), nil
		}
		return js.Null, nil
	})
	c.installOffsetGeometry(he) // geometry.go
	he.method("click", func(call *js.Call) (js.Value, error) {
		c.clickFromScript(c.thisElement(call.This()))
		return js.Undefined, nil
	})
	c.installPopoverAPI(he) // popover.go
	c.installElementInternals(he)

	// SVG
	svg := c.defineClass("SVGElement", elem, nil)
	svg.getter("dataset", func(this js.Value) (js.Value, error) { return c.dataset(c.thisElement(this)), nil })
	svg.accessor("style", func(this js.Value) (js.Value, error) { return c.styleObject(c.thisElement(this)), nil },
		func(this js.Value, v js.Value) error {
			c.setAttribute(c.thisElement(this), "style", toStr(v))
			return nil
		})
	svg.method("focus", func(call *js.Call) (js.Value, error) { c.focus(c.thisElement(call.This())); return js.Undefined, nil })
	svg.method("blur", func(call *js.Call) (js.Value, error) { c.blur(); return js.Undefined, nil })
	svg.getter("ownerSVGElement", func(this js.Value) (js.Value, error) {
		for p := c.thisElement(this).Parent; p != nil; p = p.Parent {
			if p.Namespace == "svg" && p.Data == "svg" {
				return c.wrap(p), nil
			}
		}
		return js.Null, nil
	})
	svg.getter("viewportElement", func(this js.Value) (js.Value, error) { return js.Null, nil })
	c.defineHandlerProps(svg.proto, globalEventHandlers)
	// MathML: HTMLOrSVGElement, ElementCSSInlineStyle, GlobalEventHandlers.
	math := c.defineClass("MathMLElement", elem, nil)
	math.getter("dataset", func(this js.Value) (js.Value, error) { return c.dataset(c.thisElement(this)), nil })
	math.accessor("style", func(this js.Value) (js.Value, error) { return c.styleObject(c.thisElement(this)), nil },
		func(this js.Value, v js.Value) error {
			c.setAttribute(c.thisElement(this), "style", toStr(v))
			return nil
		})
	math.accessor("nonce", func(this js.Value) (js.Value, error) { return js.Str(attr(c.thisElement(this), "nonce")), nil },
		func(this js.Value, v js.Value) error {
			c.setAttribute(c.thisElement(this), "nonce", toStr(v))
			return nil
		})
	c.reflectBool(math, "autofocus", "autofocus")
	math.method("focus", func(call *js.Call) (js.Value, error) { c.focus(c.thisElement(call.This())); return js.Undefined, nil })
	math.method("blur", func(call *js.Call) (js.Value, error) { c.blur(); return js.Undefined, nil })
	c.defineHandlerProps(math.proto, globalEventHandlers)
	gfx := c.defineClass("SVGGraphicsElement", svg, nil)
	gfx.method("getBBox", func(call *js.Call) (js.Value, error) { return c.domRect(c.box(c.thisElement(call.This()))), nil })
	gfx.method("getCTM", func(call *js.Call) (js.Value, error) { return js.Null, nil })
	gfx.method("getScreenCTM", func(call *js.Call) (js.Value, error) { return js.Null, nil })
	c.defineClass("SVGSVGElement", gfx, nil)
	c.installSVGClasses(svg, gfx) // svg.go
	c.defineHandlerProps(c.classes()["Document"].proto, slices.Concat(globalEventHandlers, documentEventHandlers, elementEventHandlers))
	c.defineHandlerProps(c.classes()["Element"].proto, elementEventHandlers)

	// Specific HTML elements
	sub := func(name string) *class {
		if cl := c.classes()[name]; cl != nil {
			return cl
		}
		return c.defineClass(name, he, nil)
	}
	for _, name := range htmlTagClass {
		if name == "HTMLAudioElement" || name == "HTMLVideoElement" {
			continue
		}
		sub(name)
	}
	media := c.defineClass("HTMLMediaElement", he, nil)
	c.defineClass("HTMLAudioElement", media, nil)
	c.defineClass("HTMLVideoElement", media, nil)

	c.installAnchor(sub("HTMLAnchorElement"), true)
	c.installAnchor(sub("HTMLAreaElement"), false)
	c.installFormElements()
	c.installMiscElements(sub)
	c.installHTMLElementsExtra(sub)
	c.installCustomElements()
	c.installMutationObserver()
}

// installAnchor adds the members <a> and <area> share; anchor adds <a>'s
// hreflang, type and text (Chrome's <area> has none).
func (c *Context) installAnchor(cl *class, anchor bool) {
	c.reflectURL(cl, "href", "href")
	c.reflectString(cl, "target", "target")
	c.reflectString(cl, "rel", "rel")
	c.reflectString(cl, "download", "download")
	if anchor {
		c.reflectString(cl, "hreflang", "hreflang")
		c.reflectString(cl, "type", "type")
	}
	c.reflectString(cl, "ping", "ping")
	c.reflectString(cl, "referrerPolicy", "referrerpolicy")
	cl.getter("relList", func(this js.Value) (js.Value, error) { return c.tokenList(c.thisElement(this), "rel"), nil })
	if anchor {
		cl.accessor("text", func(this js.Value) (js.Value, error) { return js.Str(textContent(c.thisElement(this))), nil },
			func(this js.Value, v js.Value) error {
				c.setTextContent(c.thisElement(this), toStr(v))
				return nil
			})
	}
	cl.method("toString", func(call *js.Call) (js.Value, error) {
		return js.Str(c.resolveAttrURL(c.thisElement(call.This()), "href")), nil
	})
	parsed := func(n *html.Node) *url.URL {
		h, ok := getAttr(n, "href")
		if !ok {
			return nil
		}
		u, err := c.resolve(h)
		if err != nil {
			return nil
		}
		return u
	}
	parts := []string{"protocol", "host", "hostname", "port", "pathname", "search", "hash", "username", "password"}
	for _, part := range parts {
		part := part
		cl.accessor(part, func(this js.Value) (js.Value, error) {
			u := parsed(c.thisElement(this))
			if u == nil {
				return js.Str(""), nil
			}
			return js.Str(urlPart(u, part)), nil
		}, func(this js.Value, v js.Value) error {
			n := c.thisElement(this)
			u := parsed(n)
			if u == nil {
				return nil
			}
			setURLPart(u, part, toStr(v))
			c.setAttribute(n, "href", u.String())
			return nil
		})
	}
	cl.getter("origin", func(this js.Value) (js.Value, error) {
		u := parsed(c.thisElement(this))
		if u == nil {
			return js.Str(""), nil
		}
		return js.Str(urlOrigin(u)), nil
	})
}

func urlOrigin(u *url.URL) string {
	switch u.Scheme {
	case "http", "https", "ws", "wss", "ftp":
		return u.Scheme + "://" + u.Host
	case "blob":
		if inner, err := url.Parse(u.Opaque); err == nil {
			return urlOrigin(inner)
		}
	}
	return "null"
}

func urlPart(u *url.URL, part string) string {
	switch part {
	case "protocol":
		return u.Scheme + ":"
	case "host":
		return u.Host
	case "hostname":
		return u.Hostname()
	case "port":
		return u.Port()
	case "pathname":
		if u.Opaque != "" {
			return u.Opaque
		}
		p := u.EscapedPath()
		if p == "" && (u.Scheme == "http" || u.Scheme == "https") {
			return "/"
		}
		return p
	case "search":
		if u.RawQuery == "" {
			return ""
		}
		return "?" + u.RawQuery
	case "hash":
		if u.Fragment == "" {
			return ""
		}
		return "#" + u.EscapedFragment()
	case "username":
		return u.User.Username()
	case "password":
		p, _ := u.User.Password()
		return p
	case "href":
		return u.String()
	}
	return ""
}

func setURLPart(u *url.URL, part, v string) {
	switch part {
	case "protocol":
		u.Scheme = strings.TrimSuffix(v, ":")
	case "host":
		u.Host = v
	case "hostname":
		if p := u.Port(); p != "" {
			u.Host = v + ":" + p
		} else {
			u.Host = v
		}
	case "port":
		if v == "" {
			u.Host = u.Hostname()
		} else {
			u.Host = u.Hostname() + ":" + v
		}
	case "pathname":
		if !strings.HasPrefix(v, "/") {
			v = "/" + v
		}
		if pu, err := url.Parse(v); err == nil {
			u.Path, u.RawPath = pu.Path, pu.RawPath
		}
	case "search":
		u.RawQuery = strings.TrimPrefix(v, "?")
	case "hash":
		u.Fragment = strings.TrimPrefix(v, "#")
		u.RawFragment = ""
	case "username":
		p, ok := u.User.Password()
		if ok {
			u.User = url.UserPassword(v, p)
		} else {
			u.User = url.User(v)
		}
	case "password":
		u.User = url.UserPassword(u.User.Username(), v)
	}
}

func (c *Context) installMiscElements(sub func(string) *class) {
	img := sub("HTMLImageElement")
	c.reflectURL(img, "src", "src")
	c.reflectString(img, "srcset", "srcset")
	c.reflectString(img, "sizes", "sizes")
	c.reflectString(img, "alt", "alt")
	c.reflectString(img, "loading", "loading")
	c.reflectString(img, "decoding", "decoding")
	c.reflectString(img, "useMap", "usemap")
	c.reflectBool(img, "isMap", "ismap")
	c.reflectString(img, "referrerPolicy", "referrerpolicy")
	c.reflectNullableString(img, "crossOrigin", "crossorigin")
	c.reflectInt(img, "width", "width", 0, true)
	c.reflectInt(img, "height", "height", 0, true)
	c.installHTMLImage(img) // html_image.go: currentSrc, complete, natural size, decode

	script := sub("HTMLScriptElement")
	c.reflectURL(script, "src", "src")
	c.reflectString(script, "type", "type")
	c.reflectString(script, "charset", "charset")
	c.reflectString(script, "integrity", "integrity")
	c.reflectString(script, "referrerPolicy", "referrerpolicy")
	c.reflectString(script, "event", "event")
	c.reflectString(script, "htmlFor", "for")
	c.reflectBool(script, "defer", "defer")
	c.reflectBool(script, "noModule", "nomodule")
	c.reflectNullableString(script, "crossOrigin", "crossorigin")
	script.accessor("async", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		return js.Bool(hasAttr(n, "async") || !c.nonAsync.get(n)), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		c.nonAsync.set(n, !v.Truthy())
		if v.Truthy() {
			c.setAttribute(n, "async", "")
		} else {
			c.removeAttribute(n, "async")
		}
		return nil
	})
	script.accessor("text", func(this js.Value) (js.Value, error) { return js.Str(childText(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setTextContent(c.thisElement(this), toStr(v))
			return nil
		})
	script.staticMethod("supports", 1, func(call *js.Call) (js.Value, error) {
		t := call.String(0)
		return js.Bool(t == "classic" || t == "module" || t == "importmap"), nil
	})

	link := sub("HTMLLinkElement")
	c.reflectURL(link, "href", "href")
	c.reflectString(link, "rel", "rel")
	c.reflectString(link, "as", "as")
	c.reflectString(link, "media", "media")
	c.reflectString(link, "type", "type")
	c.reflectString(link, "hreflang", "hreflang")
	c.reflectString(link, "integrity", "integrity")
	c.reflectString(link, "referrerPolicy", "referrerpolicy")
	c.reflectNullableString(link, "crossOrigin", "crossorigin")
	c.reflectBool(link, "disabled", "disabled")
	link.getter("relList", func(this js.Value) (js.Value, error) { return c.tokenList(c.thisElement(this), "rel"), nil })

	style := sub("HTMLStyleElement")
	c.reflectString(style, "media", "media")
	c.reflectString(style, "type", "type")
	c.cssInstallElementSheets(link, style)

	meta := sub("HTMLMetaElement")
	c.reflectString(meta, "name", "name")
	c.reflectString(meta, "content", "content")
	c.reflectString(meta, "httpEquiv", "http-equiv")
	c.reflectString(meta, "media", "media")
	c.reflectString(meta, "scheme", "scheme")

	base := sub("HTMLBaseElement")
	base.accessor("href", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		h, ok := getAttr(n, "href")
		if !ok {
			return js.Str(c.url.String()), nil
		}
		r, err := url.Parse(h)
		if err != nil {
			return js.Str(h), nil
		}
		return js.Str(c.url.ResolveReference(r).String()), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "href", toStr(v))
		return nil
	})
	c.reflectString(base, "target", "target")

	iframe := sub("HTMLIFrameElement")
	c.reflectURL(iframe, "src", "src")
	c.reflectString(iframe, "srcdoc", "srcdoc")
	c.reflectString(iframe, "name", "name")
	c.reflectString(iframe, "width", "width")
	c.reflectString(iframe, "height", "height")
	c.reflectString(iframe, "allow", "allow")
	c.reflectString(iframe, "loading", "loading")
	c.reflectString(iframe, "referrerPolicy", "referrerpolicy")
	c.reflectBool(iframe, "allowFullscreen", "allowfullscreen")
	iframe.getter("sandbox", func(this js.Value) (js.Value, error) { return c.tokenList(c.thisElement(this), "sandbox"), nil })
	iframe.getter("contentWindow", func(this js.Value) (js.Value, error) { return js.Null, nil })
	iframe.getter("contentDocument", func(this js.Value) (js.Value, error) { return js.Null, nil })

	canvas := sub("HTMLCanvasElement")
	c.reflectInt(canvas, "width", "width", 300, true)
	c.reflectInt(canvas, "height", "height", 150, true)
	canvas.method("getContext", func(call *js.Call) (js.Value, error) { return js.Null, nil })
	canvas.method("toDataURL", func(call *js.Call) (js.Value, error) { return js.Str("data:,"), nil })
	canvas.method("toBlob", func(call *js.Call) (js.Value, error) {
		if fn, ok := assertFunction(call.Arg(0)); ok {
			c.queueTask(0, func() { _, _ = fn(js.Undefined, js.Null) })
		}
		return js.Undefined, nil
	})

	tmpl := sub("HTMLTemplateElement")
	tmpl.getter("content", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		f := c.templateContent.get(n)
		if f == nil {
			f = c.newTemplateContent(n)
			c.setTemplateContent(n, f)
		}
		return c.wrap(f), nil
	})
	c.reflectEnum(tmpl, "shadowRootMode", "shadowrootmode", []string{"open", "closed"}, "", "")
	c.reflectBool(tmpl, "shadowRootDelegatesFocus", "shadowrootdelegatesfocus")
	c.reflectBool(tmpl, "shadowRootClonable", "shadowrootclonable")
	c.reflectBool(tmpl, "shadowRootSerializable", "shadowrootserializable")

	slot := sub("HTMLSlotElement")
	c.reflectString(slot, "name", "name")
	c.installSlots(slot)

	details := sub("HTMLDetailsElement")
	c.reflectBool(details, "open", "open")
	c.reflectString(details, "name", "name")

	dialog := sub("HTMLDialogElement")
	c.reflectBool(dialog, "open", "open")
	c.installHTMLDialog(dialog) // html_dialog.go

	ol := sub("HTMLOListElement")
	c.reflectInt(ol, "start", "start", 1, false)
	c.reflectBool(ol, "reversed", "reversed")
	c.reflectString(ol, "type", "type")
	li := sub("HTMLLIElement")
	c.reflectInt(li, "value", "value", 0, false)
	c.reflectString(sub("HTMLTimeElement"), "dateTime", "datetime")
	c.reflectString(sub("HTMLDataElement"), "value", "value")
	c.reflectURL(sub("HTMLQuoteElement"), "cite", "cite")
	mod := sub("HTMLModElement")
	c.reflectURL(mod, "cite", "cite")
	c.reflectString(mod, "dateTime", "datetime")
	c.reflectString(sub("HTMLHtmlElement"), "version", "version")
	c.reflectString(sub("HTMLHeadingElement"), "align", "align")
	c.reflectString(sub("HTMLDivElement"), "align", "align")
	c.reflectString(sub("HTMLParagraphElement"), "align", "align")
	body := sub("HTMLBodyElement")
	c.defineHandlerProps(body.proto, windowEventHandlers)
	c.reflectString(body, "bgColor", "bgcolor")
	c.reflectString(body, "background", "background")
	embed := sub("HTMLEmbedElement")
	c.reflectURL(embed, "src", "src")
	c.reflectString(embed, "type", "type")
	obj := sub("HTMLObjectElement")
	c.reflectURL(obj, "data", "data")
	c.reflectString(obj, "type", "type")
	c.reflectString(obj, "name", "name")
	obj.getter("contentDocument", func(this js.Value) (js.Value, error) { return js.Null, nil })
	source := sub("HTMLSourceElement")
	c.reflectURL(source, "src", "src")
	c.reflectString(source, "srcset", "srcset")
	c.reflectString(source, "sizes", "sizes")
	c.reflectString(source, "media", "media")
	c.reflectString(source, "type", "type")
	track := sub("HTMLTrackElement")
	c.reflectURL(track, "src", "src")
	c.reflectString(track, "kind", "kind")
	c.reflectString(track, "label", "label")
	c.reflectString(track, "srclang", "srclang")
	c.reflectBool(track, "default", "default")
	mapEl := sub("HTMLMapElement")
	c.reflectString(mapEl, "name", "name")
	mapEl.getter("areas", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		return c.liveCollection(func() []*html.Node { return findAll(n, func(x *html.Node) bool { return isTag(x, "area") }) }), nil
	})
	progress := sub("HTMLProgressElement")
	progress.accessor("value", func(this js.Value) (js.Value, error) {
		f, err := strconv.ParseFloat(attr(c.thisElement(this), "value"), 64)
		if err != nil {
			return js.Int(0), nil
		}
		return js.Number(f), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "value", formatNumber(toNum(v)))
		return nil
	})
	progress.accessor("max", func(this js.Value) (js.Value, error) {
		f, err := strconv.ParseFloat(attr(c.thisElement(this), "max"), 64)
		if err != nil || f <= 0 {
			return js.Int(1), nil
		}
		return js.Number(f), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "max", formatNumber(toNum(v)))
		return nil
	})
	meter := sub("HTMLMeterElement")
	for _, p := range []string{"value", "min", "max", "low", "high", "optimum"} {
		p := p
		meter.accessor(p, func(this js.Value) (js.Value, error) {
			f, err := strconv.ParseFloat(attr(c.thisElement(this), p), 64)
			if err != nil {
				if p == "max" {
					return js.Int(1), nil
				}
				return js.Int(0), nil
			}
			return js.Number(f), nil
		}, func(this js.Value, v js.Value) error {
			c.setAttribute(c.thisElement(this), p, formatNumber(toNum(v)))
			return nil
		})
	}

	// Tables: html_tables.go
	col := sub("HTMLTableColElement")
	c.reflectInt(col, "span", "span", 1, true)
}

func elementChildrenTag(n *html.Node, tag string) []*html.Node {
	return findAllChildren(n, func(x *html.Node) bool { return isTag(x, tag) })
}

func findAllChildren(n *html.Node, pred func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode && pred(ch) {
			out = append(out, ch)
		}
	}
	return out
}

func formatNumber(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e21 {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// ---------------------------------------------------------------------------
// DOMTokenList

type tokenList struct {
	c    *Context
	n    *html.Node
	attr string
}

func (t *tokenList) tokens() []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range strings.Fields(attr(t.n, t.attr)) {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

func (t *tokenList) Get(key string) js.Value {
	if i, err := strconv.Atoi(key); err == nil {
		toks := t.tokens()
		if i >= 0 && i < len(toks) {
			return js.Str(toks[i])
		}
		return js.Undefined
	}
	return js.Undefined
}
func (t *tokenList) Set(string, js.Value) bool { return false }
func (t *tokenList) Has(key string) bool       { return !t.Get(key).IsUndefined() }
func (t *tokenList) Delete(string) bool        { return false }
func (t *tokenList) Keys() []string {
	toks := t.tokens()
	keys := make([]string, len(toks))
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

func (c *Context) tokenList(n *html.Node, attrName string) js.Value {
	key := n
	if attrName != "class" {
		// one list per (element, attribute)
		if o := c.otherTokenLists.get(n)[attrName]; o != nil {
			return o.Value()
		}
	} else if o := c.tokenLists.get(key); o != nil {
		return o.Value()
	}
	tl := &tokenList{c: c, n: n, attr: attrName}
	o := c.newDynamic(dynKindList, tl, c.classes()["DOMTokenList"].proto)
	c.tokenListState.Set(o, tl)
	if attrName == "class" {
		c.tokenLists.set(key, o)
	} else {
		m := c.otherTokenLists.get(n)
		if m == nil {
			m = map[string]*js.Object{}
			c.otherTokenLists.set(n, m)
		}
		m[attrName] = o
	}
	return o.Value()
}

func (c *Context) installTokenList() {
	cl := c.defineClass("DOMTokenList", nil, nil)
	get := func(this js.Value) *tokenList {
		o, _ := asObj(this)
		if t := c.tokenListState.Get(o); t != nil {
			return t
		}
		c.throwType("Illegal invocation")
		return nil
	}
	check := func(tok string) {
		if tok == "" {
			c.throwDOM("SyntaxError", "The token provided must not be empty.")
		}
		if strings.IndexFunc(tok, unicode.IsSpace) >= 0 {
			c.throwDOM("InvalidCharacterError", "The token provided ('"+tok+"') contains HTML space characters, which are not valid in tokens.")
		}
	}
	write := func(t *tokenList, toks []string) {
		c.setAttribute(t.n, t.attr, strings.Join(toks, " "))
	}
	cl.getter("length", func(this js.Value) (js.Value, error) { return js.Int(int64(len(get(this).tokens()))), nil })
	cl.accessor("value", func(this js.Value) (js.Value, error) { return js.Str(attr(get(this).n, get(this).attr)), nil },
		func(this js.Value, v js.Value) error {
			t := get(this)
			c.setAttribute(t.n, t.attr, toStr(v))
			return nil
		})
	cl.method("toString", func(call *js.Call) (js.Value, error) {
		t := get(call.This())
		return js.Str(attr(t.n, t.attr)), nil
	})
	cl.method("item", func(call *js.Call) (js.Value, error) {
		toks := get(call.This()).tokens()
		i := int(toInt(call.Arg(0)))
		if i < 0 || i >= len(toks) {
			return js.Null, nil
		}
		return js.Str(toks[i]), nil
	})
	cl.method("contains", func(call *js.Call) (js.Value, error) {
		tok := call.String(0)
		for _, x := range get(call.This()).tokens() {
			if x == tok {
				return js.Bool(true), nil
			}
		}
		return js.Bool(false), nil
	})
	cl.method("add", func(call *js.Call) (js.Value, error) {
		t := get(call.This())
		toks := t.tokens()
		for i := range call.Args() {
			tok := call.String(i)
			check(tok)
			if !containsStr(toks, tok) {
				toks = append(toks, tok)
			}
		}
		write(t, toks)
		return js.Undefined, nil
	})
	cl.method("remove", func(call *js.Call) (js.Value, error) {
		t := get(call.This())
		toks := t.tokens()
		for i := range call.Args() {
			tok := call.String(i)
			check(tok)
			toks = removeStr(toks, tok)
		}
		if hasAttr(t.n, t.attr) {
			write(t, toks)
		}
		return js.Undefined, nil
	})
	cl.method("toggle", func(call *js.Call) (js.Value, error) {
		t := get(call.This())
		tok := call.String(0)
		check(tok)
		toks := t.tokens()
		has := containsStr(toks, tok)
		force := call.Arg(1)
		if has {
			if force.IsUndefined() || !force.Truthy() {
				write(t, removeStr(toks, tok))
				return js.Bool(false), nil
			}
			return js.Bool(true), nil
		}
		if force.IsUndefined() || force.Truthy() {
			write(t, append(toks, tok))
			return js.Bool(true), nil
		}
		return js.Bool(false), nil
	})
	cl.method("replace", func(call *js.Call) (js.Value, error) {
		t := get(call.This())
		old, nw := call.String(0), call.String(1)
		check(old)
		check(nw)
		toks := t.tokens()
		if !containsStr(toks, old) {
			return js.Bool(false), nil
		}
		var out []string
		for _, x := range toks {
			if x == old {
				if !containsStr(out, nw) {
					out = append(out, nw)
				}
			} else if x != nw || !containsStr(out, nw) {
				out = append(out, x)
			}
		}
		write(t, out)
		return js.Bool(true), nil
	})
	cl.method("supports", func(call *js.Call) (js.Value, error) {
		t := get(call.This())
		set := supportedTokens(t.n, t.attr)
		if set == nil {
			return js.Undefined, js.TypeError("Failed to execute 'supports' on 'DOMTokenList': DOMTokenList has no supported tokens.")
		}
		return js.Bool(set[strings.ToLower(call.String(0))]), nil
	})
}

// supportedTokens returns the supported tokens of a DOMTokenList's
// attribute (nil: the attribute defines none, supports() throws).
func supportedTokens(n *html.Node, attrName string) map[string]bool {
	set := func(toks ...string) map[string]bool {
		m := map[string]bool{}
		for _, t := range toks {
			m[t] = true
		}
		return m
	}
	switch attrName {
	case "blocking":
		return set("render")
	case "controlslist":
		return set("nodownload", "nofullscreen", "noplaybackrate", "noremoteplayback")
	case "sandbox":
		return set("allow-downloads", "allow-forms", "allow-modals", "allow-orientation-lock",
			"allow-pointer-lock", "allow-popups", "allow-popups-to-escape-sandbox", "allow-presentation",
			"allow-same-origin", "allow-scripts", "allow-storage-access-by-user-activation",
			"allow-top-navigation", "allow-top-navigation-by-user-activation",
			"allow-top-navigation-to-custom-protocols")
	case "rel":
		if n.Data == "link" && n.Namespace == "" {
			return set("alternate", "stylesheet", "preload", "modulepreload", "dns-prefetch", "preconnect",
				"prefetch", "icon", "manifest", "next", "search", "canonical", "expect",
				"compression-dictionary", "privacy-policy", "terms-of-service")
		}
		return set("noopener", "noreferrer", "opener")
	}
	return nil
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func removeStr(list []string, s string) []string {
	out := list[:0:0]
	for _, x := range list {
		if x != s {
			out = append(out, x)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// dataset

type datasetMap struct {
	c *Context
	n *html.Node
}

func dataAttrName(key string) string {
	var sb strings.Builder
	sb.WriteString("data-")
	for _, r := range key {
		if r >= 'A' && r <= 'Z' {
			sb.WriteByte('-')
			sb.WriteRune(r + 32)
		} else {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

func dataKey(attrName string) (string, bool) {
	if !strings.HasPrefix(attrName, "data-") {
		return "", false
	}
	s := attrName[5:]
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '-' && i+1 < len(s) && s[i+1] >= 'a' && s[i+1] <= 'z' {
			sb.WriteByte(s[i+1] - 32)
			i++
			continue
		}
		sb.WriteByte(s[i])
	}
	return sb.String(), true
}

// datasetNamed reports whether key can name a data-* attribute (a
// hyphen followed by a lowercase ASCII letter can't come from one).
func datasetNamed(key string) bool {
	for i := 0; i+1 < len(key); i++ {
		if key[i] == '-' && key[i+1] >= 'a' && key[i+1] <= 'z' {
			return false
		}
	}
	return true
}

func (d *datasetMap) Get(key string) js.Value {
	if !datasetNamed(key) {
		return js.Undefined
	}
	if v, ok := getAttr(d.n, dataAttrName(key)); ok {
		return js.Str(v)
	}
	return js.Undefined
}
func (d *datasetMap) Set(key string, val js.Value) bool {
	if !datasetNamed(key) {
		d.c.throwDOM("SyntaxError", "Failed to set a named property '"+key+"' on 'DOMStringMap': '"+key+"' is not a valid property name.")
	}
	name := dataAttrName(key)
	d.c.validateAttrName(name)
	v := toStr(val)
	d.c.ceScope(func() { d.c.setAttribute(d.n, name, v) })
	return true
}
func (d *datasetMap) Has(key string) bool {
	return datasetNamed(key) && hasAttr(d.n, dataAttrName(key))
}
func (d *datasetMap) Delete(key string) bool {
	if datasetNamed(key) {
		d.c.ceScope(func() { d.c.removeAttribute(d.n, dataAttrName(key)) })
	}
	return true
}
func (d *datasetMap) Keys() []string {
	var keys []string
	for _, a := range d.n.Attr {
		if k, ok := dataKey(a.Key); ok {
			keys = append(keys, k)
		}
	}
	return keys
}

func (c *Context) dataset(n *html.Node) js.Value {
	if o := c.datasets.get(n); o != nil {
		return o.Value()
	}
	o := c.newDynamic(dynKindMap, &datasetMap{c: c, n: n}, c.classes()["DOMStringMap"].proto)
	c.datasets.set(n, o)
	return o.Value()
}

// ---------------------------------------------------------------------------
// Inline style (CSSStyleDeclaration)

type styleProp struct{ name, value, priority string }

func parseStyle(s string) []styleProp {
	var out []styleProp
	for _, decl := range splitCSSDecls(s) {
		i := strings.IndexByte(decl, ':')
		if i < 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(decl[:i]))
		val := strings.TrimSpace(decl[i+1:])
		prio := ""
		if j := strings.LastIndex(strings.ToLower(val), "!important"); j >= 0 && strings.TrimSpace(val[j+10:]) == "" {
			prio = "important"
			val = strings.TrimSpace(val[:j])
		}
		if name == "" || val == "" {
			continue
		}
		out = setStyleProp(out, name, val, prio)
	}
	return out
}

func splitCSSDecls(s string) []string {
	var out []string
	depth := 0
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case quote != 0:
			if ch == '\\' {
				i++
			} else if ch == quote {
				quote = 0
			}
		case ch == '"' || ch == '\'':
			quote = ch
		case ch == '(':
			depth++
		case ch == ')':
			if depth > 0 {
				depth--
			}
		case ch == ';' && depth == 0:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

func setStyleProp(props []styleProp, name, val, prio string) []styleProp {
	for i := range props {
		if props[i].name == name {
			props[i].value, props[i].priority = val, prio
			return props
		}
	}
	return append(props, styleProp{name, val, prio})
}

func serializeStyle(props []styleProp) string {
	parts := make([]string, 0, len(props))
	for _, p := range props {
		s := p.name + ": " + p.value
		if p.priority != "" {
			s += " !important"
		}
		parts = append(parts, s+";")
	}
	return strings.Join(parts, " ")
}

func cssPropName(js string) string {
	if strings.HasPrefix(js, "--") {
		return js
	}
	if js == "cssFloat" {
		return "float"
	}
	var sb strings.Builder
	for i, r := range js {
		if r >= 'A' && r <= 'Z' {
			sb.WriteByte('-')
			sb.WriteRune(r + 32)
		} else {
			sb.WriteRune(r)
		}
		_ = i
	}
	s := sb.String()
	if strings.HasPrefix(s, "webkit-") || strings.HasPrefix(s, "moz-") || strings.HasPrefix(s, "ms-") {
		s = "-" + s
	}
	return s
}

func (c *Context) styleObject(n *html.Node) js.Value { return c.cssInlineStyle(n) }

func (c *Context) computedStyle(n *html.Node) js.Value { return c.cssComputedStyle(n, "") }

func (c *Context) installStyleDecl() {
	c.defineClass("DOMStringMap", nil, nil)
	c.cssInstall()
}

// ---------------------------------------------------------------------------
// Focus

func (c *Context) naturallyFocusable(n *html.Node) bool {
	if n.Namespace == "svg" && n.Data == "a" {
		return hasAttr(n, "href") || hasAttr(n, "xlink:href")
	}
	if n.Namespace != "" {
		return false
	}
	switch n.Data {
	case "a", "area":
		return hasAttr(n, "href")
	case "button", "select", "textarea", "iframe", "summary":
		return true
	case "input":
		return !strings.EqualFold(attr(n, "type"), "hidden")
	}
	return c.isEditable(n) && (n.Parent == nil || !c.isEditable(n.Parent))
}

func (c *Context) isFocusable(n *html.Node) bool {
	if n == nil || n.Type != html.ElementNode || !c.isConnected(n) {
		return false
	}
	if c.isDisabled(n) || c.inertAttr(n) {
		return false
	}
	// An element that is not being rendered is not a focusable area
	// (image map areas have no box of their own).
	if !isTag(n, "area") && !c.isRendered(n) {
		return false
	}
	if _, ok := parseHTMLInt(attr(n, "tabindex")); ok {
		return true
	}
	return c.naturallyFocusable(n)
}

// inertAttr reports whether n is inert through the inert attribute on
// itself or a flat-tree inclusive ancestor (slots, shadow hosts).
func (c *Context) inertAttr(n *html.Node) bool {
	if m := c.topModal(); m != nil && !c.flatContains(m, n) {
		return true
	}
	for x, i := n, 0; x != nil && i < 4096; i++ {
		if x.Type == html.ElementNode && x.Namespace == "" && hasAttr(x, "inert") {
			return true
		}
		if s := c.assignedSlot(x); s != nil {
			x = s
		} else {
			x = c.parentOrHost(x)
		}
	}
	return false
}

func (c *Context) isEditable(n *html.Node) bool {
	return c.selEditable(n) // selector.go: contenteditable inheritance, designMode on connected nodes
}

func (c *Context) focus(n *html.Node) { c.focusTo(n, false) }

// focusTo runs the focusing steps for n; force focuses an element that
// isn't focusable (a dialog with no focusable descendant).
func (c *Context) focusTo(n *html.Node, force bool) {
	if c.focused == n || n == nil {
		return
	}
	if !c.isFocusable(n) && !(force && n.Type == html.ElementNode && c.isConnected(n)) {
		return
	}
	if !c.focusChain(n) { // frames.go
		return
	}
	old := c.focused
	if old != nil {
		if c.commitChange(old); c.disposed || c.focused != old || !c.isConnected(n) {
			return
		}
	}
	c.focused = n
	c.listFocusChanged(old, n)
	if !slices.Contains(c.page.focusing, c) {
		c.page.focusing = append(c.page.focusing, c)
	}
	c.restartCaret(n)
	if old != nil {
		c.fireFocusEvent(old, "blur", false, n)
		c.fireFocusEvent(old, "focusout", true, n)
	}
	if c.focused != n {
		return
	}
	c.focusCaret(n) // an editing host gets the caret (selection.go)
	if isTextLike(n) {
		c.selectionToField(n)
	}
	c.fireFocusEvent(n, "focus", false, old)
	c.fireFocusEvent(n, "focusin", true, old)
}

func (c *Context) blur() {
	old := c.focused
	if old == nil {
		return
	}
	if c.commitChange(old); c.focused != old {
		return
	}
	c.focused = nil
	c.listFocusChanged(old)
	c.fireFocusEvent(old, "blur", false, nil)
	c.fireFocusEvent(old, "focusout", true, nil)
}

func (c *Context) fireFocusEvent(n *html.Node, typ string, bubbles bool, related *html.Node) {
	ev := c.newEventObject("FocusEvent", typ, bubbles, false)
	c.events.Get(ev).composed = true
	c.setEventField(ev, "view", c.window())
	if related != nil {
		c.setEventField(ev, "relatedTarget", c.wrap(related))
	}
	if c.focusSource {
		c.setEventField(ev, "sourceCapabilities", false) // moved by the mouse or keyboard
	}
	c.dispatch(c.wrap(n).Object(), ev)
}

// ---------------------------------------------------------------------------
// innerText

// innerText implements the innerText and outerText getters (the rendered
// text collection steps, css_innertext.go).
func (c *Context) innerText(n *html.Node) string {
	return c.cssInnerText(n)
}

func collapseSpace(s string) string {
	var sb strings.Builder
	space := false
	for _, r := range s {
		if r == ' ' || r == '\n' || r == '\t' || r == '\r' || r == '\f' {
			if !space {
				sb.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		sb.WriteRune(r)
	}
	return sb.String()
}

func (c *Context) setInnerText(n *html.Node, s string) {
	var nodes []*html.Node
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if i > 0 {
			nodes = append(nodes, newElement("br", ""))
		}
		if line != "" {
			nodes = append(nodes, newText(line))
		}
	}
	c.replaceChildren(n, nodes)
}

// sortNodes orders nodes in tree order.
func sortNodes(nodes []*html.Node) {
	sort.SliceStable(nodes, func(i, j int) bool { return documentPosition(nodes[i], nodes[j]) == -1 })
}
