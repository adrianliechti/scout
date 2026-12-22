package browser

// Color schemes (css-color-adjust-1). An element's used color scheme
// picks the color of light-dark() and of the system colors (CSS Color 5),
// and the look of its form controls: the schemes its color-scheme lists,
// or with color-scheme: normal the ones the page's <meta
// name=color-scheme> lists, decide it with the preferred color scheme
// (prefers-color-scheme, Page.SetPrefersDark). As in Chrome, a list with
// dark is dark unless it also has light and the preferred scheme is
// light, and any other is light.

import (
	"strings"

	"github.com/adrianliechti/scout/html"
)

// cssPrefersDark reports whether the page's preferred color scheme is
// dark.
func (c *Context) cssPrefersDark() bool { return c.page != nil && c.page.prefersDark }

// cssSchemeDark reports whether a computed color-scheme value (a list of
// schemes) gives the dark color scheme.
func cssSchemeDark(v string, prefersDark bool) bool {
	light, dark := false, false
	for _, f := range strings.Fields(v) {
		switch f {
		case "light":
			light = true
		case "dark":
			dark = true
		}
	}
	return dark && (!light || prefersDark)
}

// cssUsedDark reports whether es's used color scheme is dark.
func (c *Context) cssUsedDark(es *cssElemStyle) bool {
	v := c.cssGet(es, "color-scheme")
	if v == "normal" {
		v = c.cssPageScheme()
	}
	return v != "" && v != "normal" && cssSchemeDark(v, c.cssPrefersDark())
}

// cssPageScheme returns the page's supported color schemes: the value of
// the first <meta name=color-scheme> of the document in tree order whose
// content is a valid color-scheme ("" if none), as HTML's "page's
// supported color-schemes".
func (c *Context) cssPageScheme() string {
	st := c.cssState()
	if !st.metaKnown {
		st.metaScheme, st.metaKnown = c.cssScanMetaScheme(), true
	}
	return st.metaScheme
}

func (c *Context) cssScanMetaScheme() string {
	if c.doc == nil {
		return ""
	}
	// tree order, without template contents
	for n := c.doc.FirstChild; n != nil; {
		if n.Type == html.ElementNode && n.Namespace == "" {
			if n.Data == "meta" {
				if v, ok := cssMetaScheme(n); ok {
					return v
				}
			}
		}
		if n.FirstChild != nil && !isTag(n, "template") {
			n = n.FirstChild
			continue
		}
		for n != nil && n.NextSibling == nil {
			n = n.Parent
			if n == c.doc {
				return ""
			}
		}
		if n != nil {
			n = n.NextSibling
		}
	}
	return ""
}

// cssMetaScheme returns the color schemes of a <meta name=color-scheme>,
// ok false if it is another meta or its content is not a color-scheme.
func cssMetaScheme(n *html.Node) (string, bool) {
	if name, ok := getAttr(n, "name"); !ok || !strings.EqualFold(strings.TrimSpace(name), "color-scheme") {
		return "", false
	}
	content, ok := getAttr(n, "content")
	if !ok {
		return "", false
	}
	vals := cssTrimWS(cssParseComponents(content))
	if len(vals) == 0 {
		return "", false
	}
	return cssNormalizeValue("color-scheme", vals)
}

// cssIsMetaScheme reports whether a mutation of n may change the page's
// color schemes: n is a <meta> element.
func cssIsMetaScheme(n *html.Node) bool {
	return n.Type == html.ElementNode && n.Namespace == "" && n.Data == "meta"
}

// cssColorIn computes a color value of es: currentcolor resolves to cur,
// and light-dark() and the system colors follow es's used color scheme
// (which is only looked up for the colors that depend on it).
func (c *Context) cssColorIn(es *cssElemStyle, spec, cur string) string {
	r := cssColorLookup(spec, cur)
	if !r.dep || !c.cssUsedDark(es) {
		return r.v
	}
	return cssColorComputed(spec, cur, true)
}

// cssSchemeIn resolves the colors of a value that has colors but is not
// one (shadows, filters, images) in es's used color scheme.
func (c *Context) cssSchemeIn(es *cssElemStyle, spec string) string {
	if spec == "none" || spec == "auto" || !cssSchemeDependent(spec) {
		return spec
	}
	return cssResolveScheme(spec, c.cssUsedDark(es))
}
