package browser

// The DOM Parsing and Serialization "XML serialization" algorithm
// (XMLSerializer.serializeToString, and markup serialization of nodes in XML
// documents), over the engine's x/net/html node model.

import (
	"errors"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// xmlPrefixMap is a namespace prefix map: namespace ("" for null) -> the
// prefixes bound to it, in insertion order.
type xmlPrefixMap map[string][]string

func (m xmlPrefixMap) clone() xmlPrefixMap {
	out := make(xmlPrefixMap, len(m))
	for k, v := range m {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func (m xmlPrefixMap) found(ns, prefix string) bool {
	for _, p := range m[ns] {
		if p == prefix {
			return true
		}
	}
	return false
}

func (m xmlPrefixMap) add(ns, prefix string) { m[ns] = append(m[ns], prefix) }

// preferred implements "retrieving a preferred prefix string": the preferred
// prefix if it is bound to ns, else the last prefix bound to it.
func (m xmlPrefixMap) preferred(preferred string, ns string) (string, bool) {
	list := m[ns]
	if len(list) == 0 {
		return "", false
	}
	for _, p := range list {
		if p == preferred {
			return p, true
		}
	}
	return list[len(list)-1], true
}

type xmlSerializer struct {
	c           *Context
	sb          strings.Builder
	wellFormed  bool
	prefixIndex int
}

var errXMLNotWellFormed = errors.New("the node could not be serialized as well-formed XML")

// xmlSerialize produces the XML serialization of n. With requireWellFormed,
// a node that can't be serialized as well-formed XML returns an error.
func (c *Context) xmlSerialize(n *html.Node, requireWellFormed bool) (out string, err error) {
	s := &xmlSerializer{c: c, wellFormed: requireWellFormed, prefixIndex: 1}
	defer func() {
		if r := recover(); r != nil {
			if r != errXMLNotWellFormed {
				panic(r)
			}
			err = errXMLNotWellFormed
		}
	}()
	s.node(n, "", false, xmlPrefixMap{nsXML: {"xml"}})
	return s.sb.String(), nil
}

func (s *xmlSerializer) fail() { panic(errXMLNotWellFormed) }

// xmlElemParts returns an element's namespace ("" for null), prefix and
// local name.
func xmlElemParts(n *html.Node) (ns, prefix, local string) {
	if n.Namespace == "" {
		return nsHTML, "", n.Data
	}
	ns = elementNamespace(n)
	local = n.Data
	if i := strings.IndexByte(n.Data, ':'); i > 0 {
		prefix, local = n.Data[:i], n.Data[i+1:]
	}
	return ns, prefix, local
}

// xmlAttrParts returns an attribute's namespace ("" for null), prefix
// (hasPrefix false for null) and local name. Un-namespaced xmlns and
// xmlns:p attributes (as the HTML parser leaves them) count as namespace
// declarations.
func xmlAttrParts(a html.Attribute) (ns, prefix string, hasPrefix bool, local string) {
	switch a.Namespace {
	case "":
		if a.Key == "xmlns" {
			return nsXMLNS, "", false, "xmlns"
		}
		if p, ok := strings.CutPrefix(a.Key, "xmlns:"); ok && p != "" {
			return nsXMLNS, "xmlns", true, p
		}
		return "", "", false, a.Key
	case "xmlns":
		if a.Key == "xmlns" {
			return nsXMLNS, "", false, "xmlns"
		}
		return nsXMLNS, "xmlns", true, a.Key
	case "xml":
		return nsXML, "xml", true, a.Key
	case "xlink":
		return nsXLinkURI, "xlink", true, a.Key
	}
	if i := strings.IndexByte(a.Key, ':'); i > 0 {
		return a.Namespace, a.Key[:i], true, a.Key[i+1:]
	}
	return a.Namespace, "", false, a.Key
}

// node runs the XML serialization algorithm. ns is the context namespace
// (hasNS false for null).
func (s *xmlSerializer) node(n *html.Node, ns string, hasNS bool, m xmlPrefixMap) {
	c := s.c
	switch n.Type {
	case html.ElementNode:
		s.element(n, ns, hasNS, m)
	case html.DocumentNode:
		if c.fragments.get(n) {
			for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
				s.node(ch, ns, hasNS, m)
			}
			return
		}
		if s.wellFormed && documentElement(n) == nil {
			s.fail()
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			s.node(ch, ns, hasNS, m)
		}
	case html.TextNode:
		if c.cdata.get(n) {
			s.sb.WriteString("<![CDATA[")
			s.sb.WriteString(n.Data)
			s.sb.WriteString("]]>")
			return
		}
		if s.wellFormed && !xmlAllChars(n.Data) {
			s.fail()
		}
		xmlEscapeText(&s.sb, n.Data)
	case html.CommentNode:
		if s.wellFormed && (!xmlAllChars(n.Data) || strings.Contains(n.Data, "--") || strings.HasSuffix(n.Data, "-")) {
			s.fail()
		}
		s.sb.WriteString("<!--")
		s.sb.WriteString(n.Data)
		s.sb.WriteString("-->")
	case html.RawNode:
		target := c.piTarget.get(n)
		if s.wellFormed && (strings.IndexByte(target, ':') >= 0 || strings.EqualFold(target, "xml") ||
			!xmlAllChars(n.Data) || strings.Contains(n.Data, "?>")) {
			s.fail()
		}
		s.sb.WriteString("<?")
		s.sb.WriteString(target)
		s.sb.WriteByte(' ')
		s.sb.WriteString(n.Data)
		s.sb.WriteString("?>")
	case html.DoctypeNode:
		var pub, sys string
		for _, a := range n.Attr {
			switch a.Key {
			case "public":
				pub = a.Val
			case "system":
				sys = a.Val
			}
		}
		if s.wellFormed && (strings.ContainsAny(pub, "\"") || strings.Contains(sys, "\"") && strings.Contains(sys, "'")) {
			s.fail()
		}
		s.sb.WriteString("<!DOCTYPE ")
		s.sb.WriteString(n.Data)
		if pub != "" {
			s.sb.WriteString(" PUBLIC \"")
			s.sb.WriteString(pub)
			s.sb.WriteByte('"')
		} else if sys != "" {
			s.sb.WriteString(" SYSTEM")
		}
		if sys != "" {
			s.sb.WriteString(" \"")
			s.sb.WriteString(sys)
			s.sb.WriteByte('"')
		}
		s.sb.WriteByte('>')
	}
}

var xmlVoidElements = map[string]bool{
	"area": true, "base": true, "basefont": true, "bgsound": true, "br": true, "col": true,
	"embed": true, "frame": true, "hr": true, "img": true, "input": true, "keygen": true,
	"link": true, "meta": true, "param": true, "source": true, "track": true, "wbr": true,
}

// recordNamespaces implements "recording the namespace information": it
// returns the element's default namespace declaration (ok false if none)
// and fills the prefix map and the local prefixes map.
func recordNamespaces(n *html.Node, m xmlPrefixMap, local map[string]string) (string, bool) {
	def, hasDef := "", false
	for _, a := range n.Attr {
		ns, _, hasPrefix, ln := xmlAttrParts(a)
		if ns != nsXMLNS {
			continue
		}
		if !hasPrefix {
			def, hasDef = a.Val, true
			continue
		}
		if a.Val == nsXML {
			continue
		}
		if m.found(a.Val, ln) {
			continue
		}
		m.add(a.Val, ln)
		local[ln] = a.Val
	}
	return def, hasDef
}

func (s *xmlSerializer) element(n *html.Node, inheritedNS string, hasInherited bool, parentMap xmlPrefixMap) {
	ns, prefix, local := xmlElemParts(n)
	if s.wellFormed && (strings.IndexByte(local, ':') >= 0 || !xmlIsName(local)) {
		s.fail()
	}
	sb := &s.sb
	sb.WriteByte('<')
	var qname string
	ignoreNSDef := false
	m := parentMap.clone()
	localPrefixes := map[string]string{}
	localDef, hasLocalDef := recordNamespaces(n, m, localPrefixes)
	hasNS := ns != ""
	if hasInherited == hasNS && inheritedNS == ns {
		if hasLocalDef {
			ignoreNSDef = true
		}
		if ns == nsXML {
			qname = "xml:" + local
		} else {
			qname = local
		}
		sb.WriteString(qname)
	} else {
		candidate, ok := m.preferred(prefix, ns)
		if prefix == "xmlns" {
			if s.wellFormed {
				s.fail()
			}
			candidate, ok = prefix, true
		}
		switch {
		case ok:
			qname = candidate + ":" + local
			if hasLocalDef && localDef != nsXML {
				inheritedNS, hasInherited = localDef, localDef != ""
			}
			sb.WriteString(qname)
		case prefix != "":
			if _, taken := localPrefixes[prefix]; taken {
				prefix = s.generatePrefix(m, ns)
			} else {
				m.add(ns, prefix)
			}
			qname = prefix + ":" + local
			sb.WriteString(qname)
			sb.WriteString(" xmlns:")
			sb.WriteString(prefix)
			sb.WriteString("=\"")
			s.attrValue(ns)
			sb.WriteByte('"')
			if hasLocalDef {
				inheritedNS, hasInherited = localDef, localDef != ""
			}
		case !hasLocalDef || localDef != ns:
			ignoreNSDef = true
			qname = local
			inheritedNS, hasInherited = ns, hasNS
			sb.WriteString(qname)
			sb.WriteString(" xmlns=\"")
			s.attrValue(ns)
			sb.WriteByte('"')
		default:
			qname = local
			inheritedNS, hasInherited = ns, hasNS
			sb.WriteString(qname)
		}
	}
	s.attributes(n, m, localPrefixes, ignoreNSDef)

	content := n
	if ns == nsHTML && local == "template" {
		if f := s.c.templateContent.get(n); f != nil {
			content = f
		}
	}
	if content.FirstChild == nil {
		if ns == nsHTML && xmlVoidElements[local] {
			sb.WriteString(" />")
			return
		}
		if ns != nsHTML {
			sb.WriteString("/>")
			return
		}
	}
	sb.WriteByte('>')
	for ch := content.FirstChild; ch != nil; ch = ch.NextSibling {
		s.node(ch, inheritedNS, hasInherited, m)
	}
	sb.WriteString("</")
	sb.WriteString(qname)
	sb.WriteByte('>')
}

func (s *xmlSerializer) generatePrefix(m xmlPrefixMap, ns string) string {
	p := "ns" + strconv.Itoa(s.prefixIndex)
	s.prefixIndex++
	m.add(ns, p)
	return p
}

// attributes implements "XML serialization of the attributes".
func (s *xmlSerializer) attributes(n *html.Node, m xmlPrefixMap, localPrefixes map[string]string, ignoreNSDef bool) {
	sb := &s.sb
	type key struct{ ns, local string }
	var seen map[key]bool
	if s.wellFormed {
		seen = map[key]bool{}
	}
	for _, a := range n.Attr {
		ns, prefix, hasPrefix, local := xmlAttrParts(a)
		if s.wellFormed {
			k := key{ns, local}
			if seen[k] {
				s.fail()
			}
			seen[k] = true
		}
		candidate, hasCandidate := "", false
		if ns != "" {
			candidate, hasCandidate = m.preferred(prefix, ns)
			if ns == nsXMLNS {
				if a.Val == nsXML ||
					(!hasPrefix && ignoreNSDef) ||
					(hasPrefix && localPrefixes[local] != a.Val && m.found(a.Val, local)) {
					continue
				}
				if s.wellFormed && (a.Val == nsXMLNS || a.Val == "") {
					s.fail()
				}
				if prefix == "xmlns" {
					candidate, hasCandidate = "xmlns", true
				}
			} else if !hasCandidate {
				candidate, hasCandidate = s.generatePrefix(m, ns), true
				sb.WriteString(" xmlns:")
				sb.WriteString(candidate)
				sb.WriteString("=\"")
				s.attrValue(ns)
				sb.WriteByte('"')
			}
		}
		sb.WriteByte(' ')
		if hasCandidate {
			sb.WriteString(candidate)
			sb.WriteByte(':')
		}
		if s.wellFormed && (strings.IndexByte(local, ':') >= 0 || !xmlIsName(local) || (local == "xmlns" && ns == "")) {
			s.fail()
		}
		sb.WriteString(local)
		sb.WriteString("=\"")
		s.attrValue(a.Val)
		sb.WriteByte('"')
	}
}

// attrValue writes an escaped attribute value.
func (s *xmlSerializer) attrValue(v string) {
	if s.wellFormed && !xmlAllChars(v) {
		s.fail()
	}
	sb := &s.sb
	last := 0
	for i := 0; i < len(v); i++ {
		var esc string
		switch v[i] {
		case '&':
			esc = "&amp;"
		case '"':
			esc = "&quot;"
		case '<':
			esc = "&lt;"
		case '>':
			esc = "&gt;"
		case '\t':
			esc = "&#9;"
		case '\n':
			esc = "&#10;"
		case '\r':
			esc = "&#13;"
		default:
			continue
		}
		sb.WriteString(v[last:i])
		sb.WriteString(esc)
		last = i + 1
	}
	sb.WriteString(v[last:])
}

func xmlEscapeText(sb *strings.Builder, v string) {
	last := 0
	for i := 0; i < len(v); i++ {
		var esc string
		switch v[i] {
		case '&':
			esc = "&amp;"
		case '<':
			esc = "&lt;"
		case '>':
			esc = "&gt;"
		default:
			continue
		}
		sb.WriteString(v[last:i])
		sb.WriteString(esc)
		last = i + 1
	}
	sb.WriteString(v[last:])
}

// xmlAllChars reports whether every character of s matches Char.
func xmlAllChars(s string) bool {
	for _, r := range s {
		if !xmlIsChar(r) {
			return false
		}
	}
	return true
}
