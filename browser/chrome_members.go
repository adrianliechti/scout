package browser

import (
	"math"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// installChromeMembers adds members Chrome has that scripts fingerprinting
// the browser list or read, with Chrome's values for a page that is not
// fullscreen, not in Picture-in-Picture, has storage access as a top-level
// document and has no layout zoom: prefixed and legacy aliases, reflected
// attributes of features scout does not implement further (CSP embedded
// enforcement, Private State Tokens, Element Timing) and ARIA element
// references.
func (c *Context) installChromeMembers() {
	cls := func(name string) *class { return c.classes()[name] }
	null := func(this js.Value) (js.Value, error) { return js.Null, nil }
	ignore := func(this js.Value, v js.Value) error { return nil }
	constant := func(v js.Value) getterFunc {
		return func(this js.Value) (js.Value, error) { return v, nil }
	}

	if d := cls("Document"); d != nil {
		docOf := func(this js.Value) *html.Node { return c.thisNode(this) }
		d.getter("xmlEncoding", null)
		d.accessor("xmlStandalone", constant(js.Bool(false)), ignore)
		d.accessor("xmlVersion", func(this js.Value) (js.Value, error) {
			if c.xmlDocs.get(docOf(this)) {
				return js.Str("1.0"), nil
			}
			return js.Null, nil
		}, ignore)
		d.accessor("fullscreen", constant(js.Bool(false)), ignore)
		d.getter("wasDiscarded", constant(js.Bool(false)))
		d.getter("rootElement", func(this js.Value) (js.Value, error) {
			if r := documentElement(docOf(this)); r != nil && r.Namespace == "svg" && r.Data == "svg" {
				return c.wrap(r), nil
			}
			return js.Null, nil
		})
		d.getter("pictureInPictureEnabled", constant(js.Bool(true)))
		d.getter("pictureInPictureElement", null)
		d.method("exitPictureInPicture", func(call *js.Call) (js.Value, error) {
			return c.rejectedPromise(c.domExceptionValue("InvalidStateError", "Failed to execute 'exitPictureInPicture' on 'Document': There is no Picture-in-Picture element in this document.")), nil
		})
		// the prefixed Page Visibility and Fullscreen members
		d.getter("webkitHidden", func(this js.Value) (js.Value, error) { return js.Bool(c.visibility(docOf(this)) == "hidden"), nil })
		d.getter("webkitVisibilityState", func(this js.Value) (js.Value, error) { return js.Str(c.visibility(docOf(this))), nil })
		d.getter("webkitFullscreenEnabled", constant(js.Bool(true)))
		d.getter("webkitFullscreenElement", null)
		d.getter("webkitCurrentFullScreenElement", null)
		d.getter("webkitIsFullScreen", constant(js.Bool(false)))
		for _, name := range []string{"webkitExitFullscreen", "webkitCancelFullScreen", "captureEvents", "releaseEvents", "clear"} {
			d.method(name, func(call *js.Call) (js.Value, error) { return js.Undefined, nil })
		}
		d.method("queryCommandIndeterm", func(call *js.Call) (js.Value, error) { return js.Bool(false), nil })
		d.method("queryCommandValue", func(call *js.Call) (js.Value, error) { return js.Str(""), nil })
		// Storage Access: a top-level document has it
		d.method("hasStorageAccess", func(call *js.Call) (js.Value, error) { return c.resolvedPromise(js.Bool(true)), nil })
		d.method("requestStorageAccess", func(call *js.Call) (js.Value, error) { return c.resolvedPromise(js.Undefined), nil })
		d.method("hasUnpartitionedCookieAccess", func(call *js.Call) (js.Value, error) { return c.resolvedPromise(js.Bool(true)), nil })
		fd := c.defineClass("FragmentDirective", nil, nil)
		var directive *js.Object
		d.getter("fragmentDirective", func(this js.Value) (js.Value, error) {
			if directive == nil {
				directive = fd.instance()
			}
			return directive.Value(), nil
		})
	}

	if e := cls("Element"); e != nil {
		e.getter("currentCSSZoom", constant(js.Int(1)))
		c.reflectString(e, "elementTiming", "elementtiming")
		for _, name := range []string{"webkitRequestFullScreen", "webkitRequestFullscreen"} {
			e.method(name, func(call *js.Call) (js.Value, error) { return js.Undefined, nil })
		}
		e.method("ariaNotify", func(call *js.Call) (js.Value, error) {
			if call.Len() < 1 {
				return js.Undefined, js.TypeError("Failed to execute 'ariaNotify' on 'Element': 1 argument required, but only 0 present.")
			}
			return js.Undefined, nil
		})
		c.reflectElement(e, "ariaActiveDescendantElement", "aria-activedescendant")
		for _, a := range [][2]string{{"ariaActionsElements", "aria-actions"}, {"ariaControlsElements", "aria-controls"},
			{"ariaDescribedByElements", "aria-describedby"}, {"ariaDetailsElements", "aria-details"},
			{"ariaErrorMessageElements", "aria-errormessage"}, {"ariaFlowToElements", "aria-flowto"},
			{"ariaLabelledByElements", "aria-labelledby"}} {
			c.reflectElements(e, a[0], a[1])
		}
	}

	if svg := cls("SVGElement"); svg != nil {
		svg.accessor("focusGroup", func(this js.Value) (js.Value, error) {
			return c.tokenList(c.thisElement(this), "focusgroup"), nil
		}, func(this js.Value, v js.Value) error {
			c.setAttribute(c.thisElement(this), "focusgroup", toStr(v))
			return nil
		})
		c.reflectBool(svg, "focusGroupStart", "focusgroupstart")
	}

	if in := cls("HTMLInputElement"); in != nil {
		c.reflectString(in, "align", "align")
		c.reflectString(in, "useMap", "usemap")
		c.reflectBool(in, "incremental", "incremental")
		c.reflectBool(in, "webkitdirectory", "webkitdirectory")
		in.getter("webkitEntries", func(this js.Value) (js.Value, error) {
			c.thisElement(this)
			return c.frozenArray(nil), nil
		})
	}
	if img := cls("HTMLImageElement"); img != nil {
		// the border box's position in the document
		img.getter("x", func(this js.Value) (js.Value, error) {
			sx, _ := c.windowScroll()
			return js.Number(math.Round(c.box(c.thisElement(this)).x + sx)), nil
		})
		img.getter("y", func(this js.Value) (js.Value, error) {
			_, sy := c.windowScroll()
			return js.Number(math.Round(c.box(c.thisElement(this)).y + sy)), nil
		})
	}
	if a := cls("HTMLAnchorElement"); a != nil {
		c.reflectString(a, "hrefTranslate", "hreftranslate")
		c.reflectElement(a, "interestForElement", "interestfor")
	}
	if f := cls("HTMLIFrameElement"); f != nil {
		c.reflectBool(f, "allowPaymentRequest", "allowpaymentrequest")
		c.reflectBool(f, "credentialless", "credentialless")
		c.reflectString(f, "csp", "csp")
		c.reflectString(f, "privateToken", "privatetoken")
		c.reflectBool(f, "adAuctionHeaders", "adauctionheaders")
		f.method("getSVGDocument", func(call *js.Call) (js.Value, error) { return js.Null, nil })
	}

	if sr := cls("ShadowRoot"); sr != nil {
		sr.getter("fullscreenElement", null)
		sr.getter("pictureInPictureElement", null)
		sr.getter("pointerLockElement", null)
		targets := map[*js.Object]js.Value{}
		sr.accessor("referenceTarget", func(this js.Value) (js.Value, error) {
			if v, ok := targets[this.Object()]; ok {
				return v, nil
			}
			return js.Null, nil
		}, func(this js.Value, v js.Value) error {
			if isNullish(v) {
				delete(targets, this.Object())
			} else {
				targets[this.Object()] = js.Str(toStr(v))
			}
			return nil
		})
		sr.method("getSelection", func(call *js.Call) (js.Value, error) {
			fn, _ := assertFunction(jsGet(c.window(), "getSelection"))
			if fn == nil {
				return js.Null, nil
			}
			return c.Call(fn, c.window().Value())
		})
	}

	if sel := cls("Selection"); sel != nil {
		// the legacy names of the anchor and focus
		for alias, name := range map[string]string{"baseNode": "anchorNode", "baseOffset": "anchorOffset",
			"extentNode": "focusNode", "extentOffset": "focusOffset"} {
			sel.proto.DefineGetter(alias, sel.member(name).get, nil, js.Enumerable|js.Configurable)
		}
	}
}

// reflectElements reflects an attribute of element ids as a frozen array of
// the elements (ARIA's element references): null when the attribute is
// absent; elements set explicitly are kept while the attribute stays "".
func (c *Context) reflectElements(cl *class, prop, attrName string) {
	cl.accessor(prop, func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		v, ok := getAttr(n, attrName)
		if !ok {
			return js.Null, nil
		}
		var out []js.Value
		if set, ok := c.attrElementLists[attrElemKey{n, attrName}]; ok && v == "" {
			for _, el := range set {
				if rootOf(el) == rootOf(n) {
					out = append(out, c.wrap(el))
				}
			}
		} else {
			root := rootOf(n)
			for _, id := range strings.Fields(v) {
				if el := findFirst(root, func(x *html.Node) bool { return x.Type == html.ElementNode && attr(x, "id") == id }); el != nil {
					out = append(out, c.wrap(el))
				}
			}
		}
		return c.frozenArray(out), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		key := attrElemKey{n, attrName}
		if isNullish(v) {
			delete(c.attrElementLists, key)
			c.removeAttribute(n, attrName)
			return nil
		}
		items, ok := c.iterableToArray(v)
		if !ok {
			return js.TypeError("Failed to set the '" + prop + "' property on 'Element': The provided value cannot be converted to a sequence.")
		}
		var els []*html.Node
		for _, it := range items {
			el := c.nodeArg(it)
			if el == nil || el.Type != html.ElementNode {
				return js.TypeError("Failed to set the '" + prop + "' property on 'Element': Failed to convert value to 'Element'.")
			}
			els = append(els, el)
		}
		if c.attrElementLists == nil {
			c.attrElementLists = map[attrElemKey][]*html.Node{}
		}
		c.attrElementLists[key] = els
		c.setAttribute(n, attrName, "")
		return nil
	})
}
