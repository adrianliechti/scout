package browser

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// Fetch, data: URL processor. Only the body is percent-decoded. A
// fragment selects a view of the resource after decoding.
func fetchDataURL(u *url.URL) (*resourceResponse, error) {
	raw, _, _ := strings.Cut(u.String(), "#")
	meta, data, ok := strings.Cut(strings.TrimPrefix(raw, "data:"), ",")
	if !ok {
		return nil, errors.New("invalid data URL")
	}
	meta = strings.Trim(meta, " \t\n\r\f")
	var body []byte
	if i := strings.LastIndexByte(meta, ';'); i >= 0 && strings.EqualFold(strings.TrimLeft(meta[i+1:], " "), "base64") {
		meta = meta[:i]
		var err error
		body, err = forgivingBase64(percentDecode(data))
		if err != nil {
			return nil, err
		}
	} else {
		body = pctDecodeBytes(data)
	}
	if strings.HasPrefix(meta, ";") {
		meta = "text/plain" + meta
	}
	return &resourceResponse{url: u, status: 200, statusText: "OK", headers: http.Header{"Content-Type": {dataMIME(meta)}}, body: body}, nil
}

// Infra's forgiving-base64 decode, shared with atob. Only a complete
// group of four can end in padding.
func forgivingBase64(s string) ([]byte, error) {
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\n', '\f', '\r':
			return -1
		}
		return r
	}, s)
	if len(s)%4 == 0 {
		s = strings.TrimSuffix(strings.TrimSuffix(s, "="), "=")
	}
	return base64.RawStdEncoding.DecodeString(s)
}

// Parse and serialize the data URL's MIME type (MIME Sniffing §4).
// Unlike mime.ParseMediaType, a malformed parameter is ignored, and
// the first occurrence of each name is kept, in input order.
func dataMIME(meta string) string {
	essence := mimeEssence(meta)
	if essence == "" {
		return "text/plain;charset=US-ASCII"
	}
	_, rest, ok := strings.Cut(meta, ";")
	if !ok {
		return essence
	}
	const ws = " \t\r\n"
	seen := make(map[string]bool)
	var out strings.Builder
	out.WriteString(essence)
	for rest != "" {
		rest = strings.TrimLeft(rest, ws)
		i := strings.IndexAny(rest, ";=")
		if i < 0 {
			break
		}
		if rest[i] == ';' {
			rest = rest[i+1:]
			continue
		}
		name := strings.ToLower(rest[:i])
		rest = rest[i+1:]
		var value string
		if strings.HasPrefix(rest, `"`) {
			var unquoted strings.Builder
			rest = rest[1:]
			for rest != "" {
				b := rest[0]
				rest = rest[1:]
				if b == '"' {
					break
				}
				if b == '\\' && rest != "" {
					b, rest = rest[0], rest[1:]
				}
				unquoted.WriteByte(b)
			}
			value = unquoted.String()
			_, rest, _ = strings.Cut(rest, ";")
		} else {
			value, rest, _ = strings.Cut(rest, ";")
			if value = strings.TrimRight(value, ws); value == "" {
				continue
			}
		}
		if seen[name] || !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(value) {
			continue
		}
		seen[name] = true
		out.WriteByte(';')
		out.WriteString(name)
		out.WriteByte('=')
		if httpguts.ValidHeaderFieldName(value) {
			out.WriteString(value)
		} else {
			out.WriteByte('"')
			for i := 0; i < len(value); i++ {
				if value[i] == '"' || value[i] == '\\' {
					out.WriteByte('\\')
				}
				out.WriteByte(value[i])
			}
			out.WriteByte('"')
		}
	}
	return out.String()
}
