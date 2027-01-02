package browser

// HTML element interfaces: attribute reflection and element-specific
// behavior that complements the base definitions in js_html.go/forms.go.

import (
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// htmlState is per-document state of HTML elements that isn't stored in
// the tree.
type htmlState struct {
	outputOverride nodeMap[string] // <output> default value override
	hasOverride    nodeMap[bool]
	// selInit has the selects whose selectedness was set up, with the one
	// option it left selected, if it did.
	selInit        nodeMap[*html.Node]
	optDirty       nodeMap[bool] // option dirtiness
	selectedOpts   js.ObjectMap[js.Value]
	fieldsetLists  js.ObjectMap[js.Value]
	datalistOpts   js.ObjectMap[js.Value]
	resetting      nodeMap[bool]
	typed          nodeMap[string]    // what the user typed that is not the value (fieldText)
	cleanValue     nodeMap[bool]      // input value carried over a type change, not dirty
	dates          nodeMap[*dateEdit] // the fields of date and time inputs the user edits (date_edit.go)
	listBox        nodeMap[*listBox]  // what the user selects in lists (keys.go)
	selDir         nodeMap[string]
	selChange      nodeMap[bool] // selectionchange event scheduled
	selEvent       nodeMap[bool] // select event scheduled
	gen            nodeMap[int]  // how often scripts set the text of fields the user edits (edit_history.go)
	files          nodeMap[fileSelection]
	sameObj        nodeMap[map[string]js.Value]
	dialogFocus    nodeMap[*html.Node] // previously focused element of open dialogs
	dialogWatchers nodeMap[*closeWatcher]
	detailsToggles nodeMap[*toggleTask]
	img            nodeMap[*imgState]  // image requests (html_image.go)
	imgs           nodeList            // the elements that have one
	objectImages   map[*html.Node]bool // connected object and embed elements with image requests
	posters        nodeMap[*posterLoad]
	media          nodeMap[*mediaState]
	medias         nodeList
	busyMedia      map[*mediaState]bool // those with a resource: they live until it is closed
	mediaSources   js.ObjectMap[*msObj] // (media_source.go)
	mediaLists     js.ObjectMap[*msObj] // by its buffers lists
	sourceBuffers  js.ObjectMap[*sbObj]
	blobURLs       map[string]struct{} // revoked together on disposal (blob_urls.go)
	msURLs         map[string]*msObj   // object URLs of media sources
	timeRanges     js.ObjectMap[[]float64]
	submitDefer    nodeMap[*submitDeferral] // forms whose submit button is being clicked
}

func (c *Context) hstate() *htmlState {
	if c.hs == nil {
		c.hs = &htmlState{}
	}
	return c.hs
}

// resetOutput implements the output element's reset algorithm.
func (c *Context) resetOutput(n *html.Node) {
	hs := c.hstate()
	if hs.hasOverride.get(n) {
		v := hs.outputOverride.get(n)
		hs.hasOverride.del(n)
		hs.outputOverride.del(n)
		c.setTextContent(n, v)
	}
}

// legacyFactory defines a legacy factory function (new Image(), new
// Option(), new Audio()) creating elements with the given prototype.
func (c *Context) legacyFactory(name string, proto *js.Object, build func(call *js.Call) *html.Node) {
	vm := c.realm()
	create := newFn(vm, "", func(call *js.Call) (js.Value, error) {
		return c.wrap(build(call)), nil
	})
	// A script function, so that calling it without new can be detected.
	mk, err := vm.RunBuiltin("", `(function (make, msg) {
		return function `+name+`(...args) {
			if (new.target === undefined) throw new TypeError(msg);
			return make(...args);
		};
	})`)
	if err != nil {
		throwErr(err)
	}
	fn, _ := assertFunction(mk)
	v, err := fn(js.Undefined, create, js.Str("Failed to construct '"+name+"': Please use the 'new' operator, this DOM object constructor cannot be called as a function."))
	if err != nil {
		throwErr(err)
	}
	ctor := v.Object()
	_ = defineData(ctor, "prototype", proto.Value(), false, false, false)
	_ = defineData(c.window(), name, ctor.Value(), true, true, false)
}

// installHTMLElementsExtra completes the HTML element interfaces. It runs
// after installMiscElements and installFormElements, so its definitions
// take precedence.
func (c *Context) installHTMLElementsExtra(sub func(string) *class) {
	c.installFormCollections()
	c.installHTMLTables(sub)
	c.installHTMLMedia(sub("HTMLMediaElement"), sub("HTMLAudioElement"), sub("HTMLVideoElement"))
	if c.mediaSourceEnabled() {
		c.installMediaSource()
	}

	c.installHyperlinkUtils(sub("HTMLAnchorElement"))
	c.installHyperlinkUtils(sub("HTMLAreaElement"))
	a := sub("HTMLAnchorElement")
	c.reflectStrings(a, "target", "download", "ping", "rel", "hreflang", "type", "name", "charset", "coords", "rev", "shape")
	c.reflectReferrerPolicy(a)
	area := sub("HTMLAreaElement")
	c.reflectStrings(area, "alt", "coords", "shape", "target", "download", "ping", "rel")
	c.reflectReferrerPolicy(area)
	c.reflectBool(area, "noHref", "nohref")
	area.getter("relList", func(this js.Value) (js.Value, error) { return c.tokenList(c.thisElement(this), "rel"), nil })

	// Reflected URLs.
	for _, p := range []struct{ cl, prop, attr string }{
		{"HTMLImageElement", "src", "src"}, {"HTMLScriptElement", "src", "src"}, {"HTMLLinkElement", "href", "href"},
		{"HTMLIFrameElement", "src", "src"}, {"HTMLEmbedElement", "src", "src"}, {"HTMLObjectElement", "data", "data"},
		{"HTMLSourceElement", "src", "src"}, {"HTMLTrackElement", "src", "src"}, {"HTMLQuoteElement", "cite", "cite"},
		{"HTMLModElement", "cite", "cite"}, {"HTMLInputElement", "src", "src"}, {"HTMLInputElement", "formAction", "formaction"},
		{"HTMLButtonElement", "formAction", "formaction"}, {"HTMLFrameElement", "src", "src"},
		{"HTMLFrameElement", "longDesc", "longdesc"}, {"HTMLIFrameElement", "longDesc", "longdesc"},
		{"HTMLImageElement", "longDesc", "longdesc"}, {"HTMLObjectElement", "codeBase", "codebase"},
	} {
		c.reflectURL(sub(p.cl), p.prop, p.attr)
	}
	for _, name := range []string{"HTMLInputElement", "HTMLButtonElement"} {
		cl := sub(name)
		cl.accessor("formAction", func(this js.Value) (js.Value, error) {
			n := c.thisElement(this)
			if v, ok := getAttr(n, "formaction"); ok && v != "" {
				return js.Str(c.reflectedURL(n, "formaction")), nil
			}
			return js.Str(c.url.String()), nil
		}, func(this js.Value, v js.Value) error {
			c.setAttribute(c.thisElement(this), "formaction", toStr(v))
			return nil
		})
		c.reflectEnumerated(cl, "formEnctype", "formenctype", formEnctypes, "", "application/x-www-form-urlencoded")
		c.reflectEnumerated(cl, "formMethod", "formmethod", []string{"get", "post", "dialog"}, "", "get")
	}

	// <option>
	opt := sub("HTMLOptionElement")
	c.legacyFactory("Option", opt.proto, func(call *js.Call) *html.Node {
		n := c.createHTMLElement("option")
		if t := call.Arg(0); !t.IsUndefined() && toStr(t) != "" {
			n.AppendChild(newText(toStr(t)))
		}
		if v := call.Arg(1); !v.IsUndefined() {
			setAttrRaw(n, "value", toStr(v))
		}
		if call.Bool(2) {
			setAttrRaw(n, "selected", "")
		}
		c.selectedState.set(n, call.Bool(3))
		return n
	})
	opt.getter("index", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if s := c.selectOf(n); s != nil {
			for i, o := range selectOptionNodes(s) {
				if o == n {
					return js.Int(int64(i)), nil
				}
			}
		}
		return js.Int(0), nil
	})
	dl := sub("HTMLDataListElement")
	dl.getter("options", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		o := this.Object()
		hs := c.hstate()
		if v := hs.datalistOpts.Get(o); !v.IsUndefined() {
			return v, nil
		}
		v := c.liveCollection(func() []*html.Node {
			return findAll(n, func(x *html.Node) bool { return x != n && isTag(x, "option") })
		})
		hs.datalistOpts.Set(o, v)
		return v, nil
	})

	// <base>
	sub("HTMLBaseElement").accessor("href", func(this js.Value) (js.Value, error) {
		v := attr(c.thisElement(this), "href")
		fb, err := whatwgParse(c.fallbackBaseURL().String(), nil)
		if err == nil {
			if u, err := whatwgParse(v, fb); err == nil {
				return js.Str(u.String()), nil
			}
		}
		return js.Str(v), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "href", toStr(v))
		return nil
	})

	// <img>
	img := sub("HTMLImageElement")
	c.reflectCrossOrigin(img)
	c.reflectReferrerPolicy(img)
	c.reflectEnumerated(img, "loading", "loading", []string{"lazy", "eager"}, "eager", "eager")
	c.reflectEnumerated(img, "decoding", "decoding", []string{"sync", "async", "auto"}, "auto", "auto")
	c.reflectEnumerated(img, "fetchPriority", "fetchpriority", []string{"high", "low", "auto"}, "auto", "auto")
	c.reflectStrings(img, "name", "align", "border", "lowsrc")
	c.reflectULong(img, "hspace", "hspace", 0, false)
	c.reflectULong(img, "vspace", "vspace", 0, false)
	c.legacyFactory("Image", img.proto, func(call *js.Call) *html.Node {
		n := c.createHTMLElement("img")
		if call.Len() > 0 && !call.Args()[0].IsUndefined() {
			setAttrRaw(n, "width", strconv.FormatUint(uint64(toUint32(call.Args()[0])), 10))
		}
		if call.Len() > 1 && !call.Args()[1].IsUndefined() {
			setAttrRaw(n, "height", strconv.FormatUint(uint64(toUint32(call.Args()[1])), 10))
		}
		return n
	})

	// <link>
	link := sub("HTMLLinkElement")
	c.reflectCrossOrigin(link)
	c.reflectReferrerPolicy(link)
	c.reflectStrings(link, "rel", "as", "media", "type", "hreflang", "integrity", "imageSrcset", "imageSizes", "charset", "rev", "target")
	c.reflectEnumerated(link, "fetchPriority", "fetchpriority", []string{"high", "low", "auto"}, "auto", "auto")
	link.getter("sizes", func(this js.Value) (js.Value, error) { return c.tokenList(c.thisElement(this), "sizes"), nil })
	link.getter("blocking", func(this js.Value) (js.Value, error) { return c.tokenList(c.thisElement(this), "blocking"), nil })

	// <script>
	script := sub("HTMLScriptElement")
	c.reflectCrossOrigin(script)
	c.reflectReferrerPolicy(script)
	c.reflectEnumerated(script, "fetchPriority", "fetchpriority", []string{"high", "low", "auto"}, "auto", "auto")
	script.getter("blocking", func(this js.Value) (js.Value, error) { return c.tokenList(c.thisElement(this), "blocking"), nil })

	// <embed>
	embed := sub("HTMLEmbedElement")
	c.reflectStrings(embed, "type", "width", "height", "name", "align")
	embed.method("getSVGDocument", func(call *js.Call) (js.Value, error) { return js.Null, nil })

	// <object>
	obj := sub("HTMLObjectElement")
	c.reflectStrings(obj, "type", "name", "useMap", "width", "height", "align", "archive", "code", "standby", "codeType")
	c.reflectStringLegacyNull(obj, "border", "border")
	c.reflectULong(obj, "hspace", "hspace", 0, false)
	c.reflectULong(obj, "vspace", "vspace", 0, false)
	c.reflectBool(obj, "declare", "declare")
	obj.method("getSVGDocument", func(call *js.Call) (js.Value, error) { return js.Null, nil })

	// <param>
	param := sub("HTMLParamElement")
	c.reflectStrings(param, "name", "value", "type", "valueType")

	// <font>
	font := sub("HTMLFontElement")
	c.reflectStringLegacyNull(font, "color", "color")
	c.reflectStrings(font, "face", "size")

	// <frame>
	frame := sub("HTMLFrameElement")
	c.reflectStrings(frame, "name", "scrolling", "frameBorder")
	c.reflectBool(frame, "noResize", "noresize")
	c.reflectStringLegacyNull(frame, "marginHeight", "marginheight")
	c.reflectStringLegacyNull(frame, "marginWidth", "marginwidth")
	iframe := sub("HTMLIFrameElement")
	c.reflectStrings(iframe, "srcdoc", "name", "width", "height", "allow", "align", "scrolling", "frameBorder")
	c.reflectStringLegacyNull(iframe, "marginHeight", "marginheight")
	c.reflectStringLegacyNull(iframe, "marginWidth", "marginwidth")
	c.reflectReferrerPolicy(iframe)
	c.reflectEnumerated(iframe, "loading", "loading", []string{"lazy", "eager"}, "eager", "eager")
	frameset := sub("HTMLFrameSetElement")
	c.reflectStrings(frameset, "cols", "rows")
	c.defineHandlerProps(frameset.proto, windowEventHandlers) // Window-reflecting (js_events.go)

	// <marquee>
	mq := sub("HTMLMarqueeElement")
	c.reflectStrings(mq, "behavior", "bgColor", "direction", "height", "width")
	c.reflectULong(mq, "hspace", "hspace", 0, false)
	c.reflectULong(mq, "vspace", "vspace", 0, false)
	c.reflectULong(mq, "scrollAmount", "scrollamount", 6, false)
	c.reflectULong(mq, "scrollDelay", "scrolldelay", 85, false)
	c.reflectBool(mq, "trueSpeed", "truespeed")
	c.reflectLong(mq, "loop", "loop", -1)
	mq.method("start", func(call *js.Call) (js.Value, error) { return js.Undefined, nil })
	mq.method("stop", func(call *js.Call) (js.Value, error) { return js.Undefined, nil })

	// <source>
	source := sub("HTMLSourceElement")
	c.reflectStrings(source, "srcset", "sizes", "media", "type")
	c.reflectULong(source, "width", "width", 0, false)
	c.reflectULong(source, "height", "height", 0, false)

	// <track>
	track := sub("HTMLTrackElement")
	c.reflectEnumerated(track, "kind", "kind", []string{"subtitles", "captions", "descriptions", "chapters", "metadata"}, "subtitles", "metadata")
	c.reflectStrings(track, "srclang", "label")
	c.reflectBool(track, "default", "default")
	for i, k := range []string{"NONE", "LOADING", "LOADED", "ERROR"} {
		track.constant(k, i)
	}
	track.getter("readyState", func(this js.Value) (js.Value, error) { return js.Int(0), nil })

	// <output>
	out := sub("HTMLOutputElement")
	out.accessor("value", func(this js.Value) (js.Value, error) { return js.Str(textContent(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			n := c.thisElement(this)
			hs := c.hstate()
			if !hs.hasOverride.get(n) {
				hs.outputOverride.set(n, textContent(n))
				hs.hasOverride.set(n, true)
			}
			c.setTextContent(n, toStr(v))
			return nil
		})
	out.accessor("defaultValue", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if hs := c.hstate(); hs.hasOverride.get(n) {
			return js.Str(hs.outputOverride.get(n)), nil
		}
		return js.Str(textContent(n)), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		if hs := c.hstate(); hs.hasOverride.get(n) {
			hs.outputOverride.set(n, toStr(v))
			return nil
		}
		c.setTextContent(n, toStr(v))
		return nil
	})

	// <meter> and <progress>
	meter := sub("HTMLMeterElement")
	meterVal := func(n *html.Node, which string) float64 {
		num := func(name string, def float64) float64 {
			if f, ok := parseHTMLFloat(attr(n, name)); ok {
				return f
			}
			return def
		}
		mn := num("min", 0)
		mx := num("max", 1)
		if mx < mn {
			mx = mn
		}
		clamp := func(v float64) float64 { return max(mn, min(mx, v)) }
		switch which {
		case "min":
			return mn
		case "max":
			return mx
		case "value":
			return clamp(num("value", 0))
		case "low":
			return clamp(num("low", mn))
		case "high":
			low := clamp(num("low", mn))
			return max(low, clamp(num("high", mx)))
		case "optimum":
			return clamp(num("optimum", (mn+mx)/2))
		}
		return 0
	}
	for _, p := range []string{"value", "min", "max", "low", "high", "optimum"} {
		p := p
		meter.accessor(p, func(this js.Value) (js.Value, error) { return js.Number(meterVal(c.thisElement(this), p)), nil },
			func(this js.Value, v js.Value) error {
				c.setAttribute(c.thisElement(this), p, formatNumber(c.finiteDouble(v)))
				return nil
			})
	}
	progress := sub("HTMLProgressElement")
	progMax := func(n *html.Node) float64 {
		if f, ok := parseHTMLFloat(attr(n, "max")); ok && f > 0 {
			return f
		}
		return 1
	}
	progVal := func(n *html.Node) float64 {
		f, ok := parseHTMLFloat(attr(n, "value"))
		if !ok || f < 0 {
			return 0
		}
		return min(f, progMax(n))
	}
	progress.accessor("value", func(this js.Value) (js.Value, error) { return js.Number(progVal(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setAttribute(c.thisElement(this), "value", formatNumber(c.finiteDouble(v)))
			return nil
		})
	progress.accessor("max", func(this js.Value) (js.Value, error) { return js.Number(progMax(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			if f := c.finiteDouble(v); f > 0 {
				c.setAttribute(c.thisElement(this), "max", formatNumber(f))
			}
			return nil
		})
	progress.getter("position", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if !hasAttr(n, "value") {
			return js.Int(-1), nil
		}
		return js.Number(progVal(n) / progMax(n)), nil
	})
	for _, cl := range []*class{meter, progress, out} {
		cl.getter("labels", func(this js.Value) (js.Value, error) { return c.staticNodeList(c.labelsFor(c.thisElement(this))), nil })
	}

	// Tables
	td := sub("HTMLTableCellElement")
	c.reflectULongRange(td, "colSpan", "colspan", 1, false, 1, 1000)
	c.reflectULongRange(td, "rowSpan", "rowspan", 1, false, 0, 65534)
	c.reflectStrings(td, "headers", "abbr", "axis", "height", "width", "align", "ch", "chOff", "vAlign")
	c.reflectEnumerated(td, "scope", "scope", []string{"row", "col", "rowgroup", "colgroup"}, "", "")
	c.reflectBool(td, "noWrap", "nowrap")
	c.reflectStringLegacyNull(td, "bgColor", "bgcolor")
	col := sub("HTMLTableColElement")
	c.reflectULongRange(col, "span", "span", 1, false, 1, 1000)
	c.reflectStrings(col, "align", "ch", "chOff", "vAlign", "width")
	table := sub("HTMLTableElement")
	c.reflectStrings(table, "align", "border", "frame", "rules", "summary", "width")
	c.reflectStringLegacyNull(table, "bgColor", "bgcolor")
	c.reflectStringLegacyNull(table, "cellPadding", "cellpadding")
	c.reflectStringLegacyNull(table, "cellSpacing", "cellspacing")
	for _, name := range []string{"HTMLTableSectionElement", "HTMLTableRowElement"} {
		c.reflectStrings(sub(name), "align", "ch", "chOff", "vAlign")
	}
	c.reflectStringLegacyNull(sub("HTMLTableRowElement"), "bgColor", "bgcolor")
	c.reflectString(sub("HTMLTableCaptionElement"), "align", "align")

	// Misc legacy reflections.
	for _, p := range []struct{ cl, props string }{
		{"HTMLBRElement", "clear"}, {"HTMLHRElement", "align color size width"}, {"HTMLLegendElement", "align"},
		{"HTMLPreElement", ""}, {"HTMLDListElement", ""}, {"HTMLUListElement", "type"}, {"HTMLLIElement", "type"},
		{"HTMLHeadingElement", "align"}, {"HTMLDivElement", "align"}, {"HTMLParagraphElement", "align"},
		{"HTMLBodyElement", "text link vLink aLink background"}, {"HTMLMenuElement", ""}, {"HTMLDirectoryElement", ""},
		{"HTMLMapElement", "name"}, {"HTMLHtmlElement", "version"}, {"HTMLHeadElement", ""},
	} {
		if p.props != "" {
			c.reflectStrings(sub(p.cl), strings.Fields(p.props)...)
		}
	}
	c.reflectBool(sub("HTMLHRElement"), "noShade", "noshade")
	c.reflectLong(sub("HTMLPreElement"), "width", "width", 0)
	for _, name := range []string{"HTMLDListElement", "HTMLUListElement", "HTMLMenuElement", "HTMLDirectoryElement", "HTMLOListElement"} {
		c.reflectBool(sub(name), "compact", "compact")
	}
	body := sub("HTMLBodyElement")
	for _, p := range []string{"text", "link", "vLink", "aLink", "bgColor"} {
		c.reflectStringLegacyNull(body, p, strings.ToLower(p))
	}
}

var formEnctypes = []string{"application/x-www-form-urlencoded", "multipart/form-data", "text/plain"}

// createHTMLElement creates an HTML element owned by the document.
func (c *Context) createHTMLElement(tag string) *html.Node {
	return newElement(tag, "")
}

// ---------------------------------------------------------------------------
// HTMLHyperlinkElementUtils (<a>, <area>)

func (c *Context) installHyperlinkUtils(cl *class) {
	hrefURL := func(n *html.Node) *wURL {
		v, ok := getAttr(n, "href")
		if !ok {
			return nil
		}
		return c.parseURLW(v)
	}
	href := func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if u := hrefURL(n); u != nil {
			return js.Str(u.String()), nil
		}
		return js.Str(attr(n, "href")), nil
	}
	cl.accessor("href", href, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "href", toStr(v))
		return nil
	})
	cl.method("toString", func(call *js.Call) (js.Value, error) { return href(call.This()) })
	cl.getter("origin", func(this js.Value) (js.Value, error) {
		if u := hrefURL(c.thisElement(this)); u != nil {
			return js.Str(u.origin()), nil
		}
		return js.Str(""), nil
	})
	part := func(u *wURL, name string) string {
		switch name {
		case "protocol":
			return u.scheme + ":"
		case "username":
			return u.username
		case "password":
			return u.password
		case "host":
			return u.hostPort()
		case "hostname":
			if u.hasHost {
				return u.host
			}
			return ""
		case "port":
			if u.port >= 0 {
				return strconv.Itoa(u.port)
			}
			return ""
		case "pathname":
			return u.pathString()
		case "search":
			if u.hasQuery && u.query != "" {
				return "?" + u.query
			}
			return ""
		case "hash":
			if u.hasFrag && u.frag != "" {
				return "#" + u.frag
			}
		}
		return ""
	}
	for _, name := range []string{"protocol", "username", "password", "host", "hostname", "port", "pathname", "search", "hash"} {
		name := name
		cl.accessor(name, func(this js.Value) (js.Value, error) {
			u := hrefURL(c.thisElement(this))
			if u == nil {
				if name == "protocol" {
					return js.Str(":"), nil
				}
				return js.Str(""), nil
			}
			return js.Str(part(u, name)), nil
		}, func(this js.Value, v js.Value) error {
			n := c.thisElement(this)
			u := hrefURL(n)
			if u == nil {
				return nil
			}
			switch name {
			case "username", "password", "port":
				if u.cannotHaveCredentials() {
					return nil
				}
			case "host", "hostname", "pathname":
				if u.opaque {
					return nil
				}
			}
			u.set(name, toStr(v), false)
			c.setAttribute(n, "href", u.String())
			return nil
		})
	}
}

// defaultTabIndex is the tabIndex of an element without a valid tabindex
// attribute.
func defaultTabIndex(n *html.Node) int {
	switch n.Namespace {
	case "":
		switch n.Data {
		case "a", "area", "button", "frame", "iframe", "input", "object", "select", "textarea":
			return 0
		case "summary":
			if p := n.Parent; p != nil && isTag(p, "details") && firstChildTag(p, "summary") == n {
				return 0
			}
		}
	case "svg":
		if n.Data == "a" {
			return 0
		}
	}
	return -1
}
