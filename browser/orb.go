package browser

// The checks a classic script's response goes through before it runs, as
// in Chrome: Fetch's "should response to request be blocked due to its MIME
// type?" and "due to nosniff?", and, for a cross-origin no-cors response,
// Opaque Response Blocking (ORB). A blocked script fires error at its
// element and does not run: a cross-origin JSON reply, an HTML error page
// or an XML document loaded through <script src> throws no SyntaxError.

import (
	"bytes"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// mimeEssence is the lowercased essence of a Content-Type ("" if none or
// unparsable).
func mimeEssence(ct string) string {
	// Only the two HTTP tokens matter. Avoid parsing the parameters
	// and allocating a parameter map for every script and style.
	m, _, _ := strings.Cut(ct, ";")
	m = strings.Trim(m, " \t\r\n")
	typ, sub, ok := strings.Cut(m, "/")
	if !ok || !httpguts.ValidHeaderFieldName(typ) || !httpguts.ValidHeaderFieldName(sub) {
		return ""
	}
	return strings.ToLower(m)
}

// Fetch's "extract a MIME type" takes the last valid type other than
// */*, ignoring commas inside quoted parameter values.
func extractedMIME(h http.Header) string {
	last := ""
	for _, v := range h.Values("Content-Type") {
		for v != "" {
			end := len(v)
			if strings.IndexByte(v, ',') >= 0 {
				quoted := false
				for i := 0; i < len(v); i++ {
					if v[i] == ',' && !quoted {
						end = i
						break
					}
					if v[i] == '"' {
						quoted = !quoted
					} else if quoted && v[i] == '\\' {
						i++
					}
				}
			}
			if typ := mimeEssence(v[:end]); typ != "" && typ != "*/*" {
				last = typ
			}
			if end == len(v) {
				break
			}
			v = v[end+1:]
		}
	}
	return last
}

// jsMIMEEssence reports whether a MIME type essence is a JavaScript MIME
// type (MIME Sniffing §4.6).
func jsMIMEEssence(m string) bool {
	switch m {
	case "application/ecmascript", "application/javascript", "application/x-ecmascript", "application/x-javascript",
		"text/ecmascript", "text/javascript", "text/javascript1.0", "text/javascript1.1", "text/javascript1.2",
		"text/javascript1.3", "text/javascript1.4", "text/javascript1.5", "text/jscript", "text/livescript",
		"text/x-ecmascript", "text/x-javascript":
		return true
	}
	return false
}

// headerNosniff reports whether X-Content-Type-Options is nosniff (its
// first value, Fetch §3.6).
func headerNosniff(h http.Header) bool {
	v := strings.Join(h.Values("X-Content-Type-Options"), ",")
	first, _, _ := strings.Cut(v, ",")
	return strings.EqualFold(strings.Trim(first, " \t"), "nosniff")
}

// responseCrossOrigin reports whether a response, or a redirect it came
// through, is from another origin than origin (a no-cors request's
// response is opaque then). A data: URL's is not, nor a file's to a file.
func responseCrossOrigin(origin string, res *resourceResponse) bool {
	cross := func(u *url.URL) bool {
		switch u.Scheme {
		case "data":
			return false
		case "file":
			return origin != "file://"
		}
		return urlOrigin(u) != origin
	}
	for _, s := range res.urlList {
		if u, err := url.Parse(s); err != nil || cross(u) {
			return true
		}
	}
	return res.url != nil && cross(res.url)
}

// scriptResponseBlocked returns why a script response must not run ("" if
// it may): its MIME type is an image, audio, video or CSV one; it is
// nosniff and not JavaScript; or, opaque (a cross-origin response to a
// no-cors request), ORB blocks it.
func scriptResponseBlocked(h http.Header, body []byte, opaque bool) string {
	m := mimeEssence(h.Get("Content-Type"))
	if strings.HasPrefix(m, "image/") || strings.HasPrefix(m, "audio/") || strings.HasPrefix(m, "video/") || m == "text/csv" {
		return "Refused to execute script because its MIME type ('" + m + "') is not executable."
	}
	if headerNosniff(h) && !jsMIMEEssence(m) {
		return "Refused to execute script because its MIME type ('" + m + "') is not executable, and strict MIME type checking is enabled."
	}
	if opaque && orbBlocks(m, body) {
		return "net::ERR_BLOCKED_BY_ORB"
	}
	return ""
}

// orbBlocks reports whether Chrome's Opaque Response Blocking blocks an
// opaque script response. Chrome lets a style sheet through, blocks the
// types no script has (PDF, archives, Office documents...), and blocks a
// body that sniffs as HTML, XML or a JSON object, or starts with a parser
// breaker, whatever its MIME type, JavaScript ones included.
func orbBlocks(m string, body []byte) bool {
	switch m {
	case "text/css":
		return false
	case "application/gzip", "application/x-gzip", "application/x-protobuf", "application/zip",
		"application/msexcel", "application/mspowerpoint", "application/msword", "application/msword-template",
		"application/pdf", "application/vnd.ces-quickpoint", "application/vnd.ces-quicksheet",
		"application/vnd.ces-quickword", "application/vnd.ms-excel", "application/vnd.ms-excel.sheet.macroenabled.12",
		"application/vnd.ms-powerpoint", "application/vnd.ms-powerpoint.presentation.macroenabled.12",
		"application/vnd.ms-word", "application/vnd.ms-word.document.12",
		"application/vnd.ms-word.document.macroenabled.12", "application/vnd.msword",
		"application/vnd.openxmlformats-officedocument.presentationml.presentation",
		"application/vnd.openxmlformats-officedocument.presentationml.template",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.template",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.template",
		"application/vnd.presentation-openxml", "application/vnd.presentation-openxmlm",
		"application/vnd.spreadsheet-openxml", "application/vnd.wordprocessing-openxml",
		"multipart/byteranges", "multipart/signed", "text/event-stream":
		return true
	}
	body = bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))
	return sniffHTML(body) || sniffXML(body) || sniffJSONObject(body) || sniffParserBreaker(body)
}

func skipSniffSpace(b []byte) []byte {
	return bytes.TrimLeft(b, " \t\n\r\f")
}

// sniffHTML reports whether a body starts, after white space and
// comments, with one of the HTML signatures of Chrome's CORB sniffer.
func sniffHTML(b []byte) bool {
	sigs := []string{"<!doctype html", "<html", "<script", "<head", "<iframe", "<h1", "<div", "<font",
		"<table", "<a", "<style", "<title", "<b", "<body", "<br", "<p"}
	for {
		b = skipSniffSpace(b)
		if bytes.HasPrefix(b, []byte("<!--")) {
			end := bytes.Index(b[4:], []byte("-->"))
			if end < 0 {
				return false
			}
			b = b[4+end+3:]
			continue
		}
		break
	}
	for _, s := range sigs {
		if len(b) > len(s) && strings.EqualFold(string(b[:len(s)]), s) {
			// the signature ends the tag name: a space or >
			if c := b[len(s)]; c == ' ' || c == '>' {
				return true
			}
		}
	}
	return false
}

// sniffXML reports whether a body starts with an XML declaration.
func sniffXML(b []byte) bool {
	return bytes.HasPrefix(skipSniffSpace(b), []byte("<?xml"))
}

// sniffJSONObject reports whether a body starts like a JSON object: {, a
// string, then a colon. A JavaScript block cannot start that way.
func sniffJSONObject(b []byte) bool {
	b = skipSniffSpace(b)
	if len(b) == 0 || b[0] != '{' {
		return false
	}
	b = skipSniffSpace(b[1:])
	if len(b) == 0 || b[0] != '"' {
		return false
	}
	i := 1
	for ; i < len(b) && b[i] != '"'; i++ {
		if b[i] == '\\' {
			i++
		} else if b[i] == '\n' || b[i] == '\r' {
			return false
		}
	}
	if i >= len(b) {
		return false
	}
	b = skipSniffSpace(b[i+1:])
	return len(b) > 0 && b[0] == ':'
}

// sniffParserBreaker reports whether a body starts with a prefix that
// keeps a JSON reply from running as a script.
func sniffParserBreaker(b []byte) bool {
	b = skipSniffSpace(b)
	for _, p := range []string{")]}'", "{}&&", "{} &&", "for(;;);"} {
		if bytes.HasPrefix(b, []byte(p)) {
			return true
		}
	}
	return false
}
