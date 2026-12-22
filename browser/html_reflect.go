package browser

// Reflection of content attributes by IDL attributes, per the HTML
// standard's "Reflecting content attributes in IDL attributes" section,
// plus the WebIDL integer conversions the setters use.

import (
	"math"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// toInt32 is WebIDL's conversion to long (ECMAScript ToInt32).
func toInt32(v js.Value) int32 {
	f := toNum(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return int32(uint32(int64(math.Mod(math.Trunc(f), 4294967296))))
}

// toUint32 is WebIDL's conversion to unsigned long (ECMAScript ToUint32).
func toUint32(v js.Value) uint32 {
	f := toNum(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return uint32(int64(math.Mod(math.Trunc(f), 4294967296)))
}

// parseHTMLNonNegInt implements the rules for parsing non-negative integers.
func parseHTMLNonNegInt(s string) (int64, bool) {
	v, ok := parseHTMLInt(s)
	if !ok || v < 0 {
		return 0, false
	}
	return v, true
}

// reflectLong reflects a "long" attribute with a default value.
func (c *Context) reflectLong(cl *class, prop, attrName string, def int64) {
	cl.accessor(prop, func(this js.Value) (js.Value, error) {
		if v, ok := parseHTMLInt(attr(c.thisElement(this), attrName)); ok {
			return js.Int(v), nil
		}
		return js.Int(def), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), attrName, strconv.FormatInt(int64(toInt32(v)), 10))
		return nil
	})
}

// reflectLongNonNeg reflects a "long" attribute limited to only
// non-negative numbers (negative values throw IndexSizeError on setting).
func (c *Context) reflectLongNonNeg(cl *class, prop, attrName string, def int64) {
	cl.accessor(prop, func(this js.Value) (js.Value, error) {
		if v, ok := parseHTMLNonNegInt(attr(c.thisElement(this), attrName)); ok {
			return js.Int(v), nil
		}
		return js.Int(def), nil
	}, func(this js.Value, v js.Value) error {
		i := toInt32(v)
		if i < 0 {
			return js.DOMException("IndexSizeError", "The value provided ("+strconv.FormatInt(int64(i), 10)+") is negative.")
		}
		c.setAttribute(c.thisElement(this), attrName, strconv.FormatInt(int64(i), 10))
		return nil
	})
}

// reflectULong reflects an "unsigned long" attribute. With positive set,
// the attribute is limited to only positive numbers: zero is not a valid
// value and setting it throws IndexSizeError. Values in [lo, hi] are
// clamped there when hi > 0 ("clamped to the range").
func (c *Context) reflectULong(cl *class, prop, attrName string, def int64, positive bool) {
	c.reflectULongRange(cl, prop, attrName, def, positive, 0, 0)
}

func (c *Context) reflectULongRange(cl *class, prop, attrName string, def int64, positive bool, lo, hi int64) {
	minValid := int64(0)
	if positive {
		minValid = 1
	}
	cl.accessor(prop, func(this js.Value) (js.Value, error) {
		v, ok := parseHTMLNonNegInt(attr(c.thisElement(this), attrName))
		if !ok || v < minValid || v > math.MaxInt32 {
			return js.Int(def), nil
		}
		if hi > 0 {
			v = max(lo, min(hi, v))
		}
		return js.Int(v), nil
	}, func(this js.Value, v js.Value) error {
		u := int64(toUint32(v))
		if positive && u == 0 {
			return js.DOMException("IndexSizeError", "The value provided is 0, which is an invalid size.")
		}
		if u > math.MaxInt32 {
			u = def
		}
		c.setAttribute(c.thisElement(this), attrName, strconv.FormatInt(u, 10))
		return nil
	})
}

// reflectDouble reflects a "double" attribute; the setter rejects NaN and
// infinities (TypeError) as WebIDL requires for unrestricted conversions.
func (c *Context) reflectDouble(cl *class, prop, attrName string, def float64) {
	cl.accessor(prop, func(this js.Value) (js.Value, error) {
		if f, ok := parseHTMLFloat(attr(c.thisElement(this), attrName)); ok {
			return js.Number(f), nil
		}
		return js.Number(def), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), attrName, formatNumber(c.finiteDouble(v)))
		return nil
	})
}

// finiteDouble converts v to a WebIDL "double", throwing on NaN/Infinity.
func (c *Context) finiteDouble(v js.Value) float64 {
	f := toNum(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		c.throwType("The provided double value is non-finite.")
	}
	return f
}

// parseHTMLFloat implements the rules for parsing floating-point number
// values: leading whitespace, an optional sign, digits with an optional
// fraction and exponent; trailing garbage is ignored.
func parseHTMLFloat(s string) (float64, bool) {
	s = strings.TrimLeft(s, "\t\n\f\r ")
	i := 0
	if i < len(s) && (s[i] == '-' || s[i] == '+') {
		i++
	}
	start := i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	digits := i - start
	if i < len(s) && s[i] == '.' {
		j := i + 1
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j > i+1 {
			digits += j - i - 1
			i = j
		}
	}
	if digits == 0 {
		return 0, false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		j := i + 1
		if j < len(s) && (s[j] == '-' || s[j] == '+') {
			j++
		}
		k := j
		for k < len(s) && s[k] >= '0' && s[k] <= '9' {
			k++
		}
		if k > j {
			i = k
		}
	}
	f, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || math.IsInf(f, 0) {
		return 0, false
	}
	if f == 0 {
		f = 0 // no negative zero
	}
	return f, true
}

// reflectEnumerated reflects an enumerated attribute: keywords are matched
// ASCII case-insensitively and returned in canonical form; missing and
// invalid value defaults apply otherwise. A nullable attribute (invalid
// "") returns null when the attribute is absent and missing is "\x00".
func (c *Context) reflectEnumerated(cl *class, prop, attrName string, keywords []string, missing, invalid string) {
	cl.accessor(prop, func(this js.Value) (js.Value, error) {
		return c.enumValue(c.thisElement(this), attrName, keywords, missing, invalid), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		if missing == "\x00" && v.IsNull() {
			c.removeAttribute(n, attrName)
			return nil
		}
		c.setAttribute(n, attrName, toStr(v))
		return nil
	})
}

func (c *Context) enumValue(n *html.Node, attrName string, keywords []string, missing, invalid string) js.Value {
	s, ok := getAttr(n, attrName)
	if !ok {
		if missing == "\x00" {
			return js.Null
		}
		return js.Str(missing)
	}
	for _, k := range keywords {
		if strings.EqualFold(k, s) {
			return js.Str(k)
		}
	}
	return js.Str(invalid)
}

// reflectStringLegacyNull reflects a [LegacyNullToEmptyString] DOMString.
func (c *Context) reflectStringLegacyNull(cl *class, prop, attrName string) {
	cl.accessor(prop, func(this js.Value) (js.Value, error) {
		return js.Str(attr(c.thisElement(this), attrName)), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), attrName, htmlString(v))
		return nil
	})
}

// reflectStrings reflects plain DOMString attributes; each name is the IDL
// name, the content attribute is its lowercase form.
func (c *Context) reflectStrings(cl *class, props ...string) {
	for _, p := range props {
		c.reflectString(cl, p, strings.ToLower(p))
	}
}

var referrerPolicies = []string{"", "no-referrer", "no-referrer-when-downgrade", "same-origin", "origin",
	"strict-origin", "origin-when-cross-origin", "strict-origin-when-cross-origin", "unsafe-url"}

func (c *Context) reflectReferrerPolicy(cl *class) {
	c.reflectEnumerated(cl, "referrerPolicy", "referrerpolicy", referrerPolicies, "", "")
}

// reflectCrossOrigin reflects the nullable crossorigin enumerated attribute.
func (c *Context) reflectCrossOrigin(cl *class) {
	c.reflectEnumerated(cl, "crossOrigin", "crossorigin", []string{"anonymous", "use-credentials"}, "\x00", "anonymous")
}

// ---------------------------------------------------------------------------
// URLs

// documentBaseW returns the document base URL as a WHATWG URL record.
func (c *Context) documentBaseW() *wURL {
	return c.urlCacheFor().base
}

// urlCache holds the URLs parseURLW parsed against one base URL and
// encoding: scripts read the href of the same links again and again.
type urlCache struct {
	baseText, enc string
	base          *wURL // parsed baseText
	urls          map[string]*wURL
}

// urlCacheFor returns the cache of the current base URL and encoding.
func (c *Context) urlCacheFor() *urlCache {
	text, enc := c.baseURL().String(), c.urlEncoding()
	if uc := c.urlCache; uc != nil && uc.baseText == text && uc.enc == enc {
		return uc
	}
	b, err := whatwgParse(text, nil)
	if err != nil {
		b, _ = whatwgParse("about:blank", nil)
	}
	c.urlCache = &urlCache{baseText: text, enc: enc, base: b, urls: map[string]*wURL{}}
	return c.urlCache
}

// parseURLW parses s relative to the document base URL (the "encoding-
// parsing a URL" steps); nil on failure. The result is the caller's to
// change.
func (c *Context) parseURLW(s string) *wURL {
	uc := c.urlCacheFor()
	u, ok := uc.urls[s]
	if !ok {
		var err error
		if u, err = whatwgParseEnc(s, uc.base, uc.enc); err != nil { // encoding.go
			u = nil
		}
		if len(uc.urls) >= 4096 {
			clear(uc.urls)
		}
		uc.urls[s] = u
	}
	if u == nil {
		return nil
	}
	return u.clone()
}

// reflectedURL is the getter of a reflected USVString URL attribute: "" if
// absent, the resolved URL, or the raw value when it can't be parsed.
func (c *Context) reflectedURL(n *html.Node, attrName string) string {
	v, ok := getAttr(n, attrName)
	if !ok {
		return ""
	}
	if u := c.parseURLW(v); u != nil {
		return u.String()
	}
	return v
}
