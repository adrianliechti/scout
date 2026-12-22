package browser

import (
	"regexp"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// Documents loaded from XML resources (HTML "navigate to an XML document"):
// parsed with the XML parser (xml.go) into an XMLDocument whose scripts run
// in tree order like any parsed document's. A document that isn't
// well-formed falls back to the HTML parser.

// isXMLMIME reports whether a navigation response of this MIME type is an
// XML document.
func isXMLMIME(t string) bool {
	switch t {
	case "application/xhtml+xml", "text/xml", "application/xml":
		return true
	}
	return strings.HasSuffix(t, "+xml")
}

// xmlDeclEncoding matches the encoding declaration of an XML declaration.
var xmlDeclEncoding = regexp.MustCompile(`^(<\?xml[^?>]*?)\s+encoding\s*=\s*("[^"]*"|'[^']*')`)

// parseNavigatedXML parses an XML document's body (already decoded to
// UTF-8 by the loader); nil if mimeType isn't XML or it isn't well-formed.
func (c *Context) parseNavigatedXML(body []byte, mimeType string) *html.Node {
	if !isXMLMIME(mimeType) {
		return nil
	}
	src := strings.TrimPrefix(string(body), "\uFEFF")
	// The text is UTF-8 now: drop the encoding declaration it was decoded by.
	src = xmlDeclEncoding.ReplaceAllString(src, "$1")
	d, err := parseXMLTree(src, &c.cdata, &c.piTarget)
	if err != nil || d == nil || documentElement(d) == nil {
		return nil
	}
	c.xmlDocs.set(d, true)
	return d
}
