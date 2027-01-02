package browser

// A WHATWG URL Standard parser: the "basic URL parser" state machine with
// state overrides (used by the URL setters and by URLPattern), host parsing
// (domains via UTS #46, IPv4 in all its legacy notations, IPv6, opaque
// hosts), percent-encode sets and the URL serializer.

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"

	"github.com/adrianliechti/scout/js"
)

// wURL is a URL record.
type wURL struct {
	scheme   string
	username string
	password string
	host     string // serialized host; meaningful when hasHost
	hasHost  bool
	port     int // -1 when null
	path     []string
	opaque   bool   // the path is an opaque path (opath)
	opath    string // opaque path
	query    string
	hasQuery bool
	frag     string
	hasFrag  bool
	qenc     string // while parsing: the query's legacy encoding ("" = UTF-8; encoding.go)
}

var errInvalidURL = errors.New("Invalid URL")

var wSpecialSchemes = map[string]int{"ftp": 21, "file": -1, "http": 80, "https": 443, "ws": 80, "wss": 443}

func wDefaultPort(scheme string) int {
	if p, ok := wSpecialSchemes[scheme]; ok {
		return p
	}
	return -1
}

// special reports whether the scheme is special (a switch: the parser asks
// for every character of a path).
func (u *wURL) special() bool {
	switch u.scheme {
	case "ftp", "file", "http", "https", "ws", "wss":
		return true
	}
	return false
}

func (u *wURL) credentials() bool { return u.username != "" || u.password != "" }

// cannotHaveCredentials: the URL cannot have a username/password/port.
func (u *wURL) cannotHaveCredentials() bool {
	return !u.hasHost || u.host == "" || u.scheme == "file"
}

func (u *wURL) clone() *wURL {
	c := *u
	c.path = append([]string(nil), u.path...)
	return &c
}

// Parser states.
const (
	stSchemeStart = iota + 1
	stScheme
	stNoScheme
	stSpecialRelativeOrAuthority
	stPathOrAuthority
	stRelative
	stRelativeSlash
	stSpecialAuthoritySlashes
	stSpecialAuthorityIgnoreSlashes
	stAuthority
	stHost
	stHostname
	stPort
	stFile
	stFileSlash
	stFileHost
	stPathStart
	stPath
	stOpaquePath
	stQuery
	stFragment
)

// whatwgParse runs the basic URL parser on input with an optional base.
func whatwgParse(input string, base *wURL) (*wURL, error) {
	input = strings.TrimFunc(input, func(r rune) bool { return r <= 0x20 })
	u := &wURL{port: -1}
	if err := u.parse(input, base, 0); err != nil {
		return nil, err
	}
	return u, nil
}

// whatwgParseEnc parses like whatwgParse with the query encoded in enc,
// a document's encoding ("encoding-parse a URL"); "" means UTF-8.
func whatwgParseEnc(input string, base *wURL, enc string) (*wURL, error) {
	if enc == "" {
		return whatwgParse(input, base)
	}
	input = strings.TrimFunc(input, func(r rune) bool { return r <= 0x20 })
	u := &wURL{port: -1, qenc: enc}
	err := u.parse(input, base, 0)
	u.qenc = ""
	if err != nil {
		return nil, err
	}
	return u, nil
}

// ---------------------------------------------------------------------------
// Percent-encode sets (on UTF-8 bytes).

func inC0Set(b byte) bool { return b < 0x20 || b > 0x7e }
func inFragmentSet(b byte) bool {
	return inC0Set(b) || b == ' ' || b == '"' || b == '<' || b == '>' || b == '`'
}
func inQuerySet(b byte) bool {
	return inC0Set(b) || b == ' ' || b == '"' || b == '#' || b == '<' || b == '>'
}
func inSpecialQuerySet(b byte) bool { return inQuerySet(b) || b == '\'' }

// rawQuery reports whether q has what the query of an HTTP URL may not have.
func rawQuery(q string) bool {
	for i := 0; i < len(q); i++ {
		if inSpecialQuerySet(q[i]) {
			return true
		}
	}
	return false
}

func inPathSet(b byte) bool {
	return inQuerySet(b) || b == '?' || b == '^' || b == '`' || b == '{' || b == '}'
}
func inUserinfoSet(b byte) bool {
	return inPathSet(b) || b == '/' || b == ':' || b == ';' || b == '=' || b == '@' || (b >= '[' && b <= '^') || b == '|'
}

const upperHex = "0123456789ABCDEF"

func pctEncodeRune(sb *strings.Builder, r rune, set func(byte) bool) {
	var tmp [4]byte
	if r < 0 || r > unicode.MaxRune || (r >= 0xd800 && r <= 0xdfff) {
		r = utf8.RuneError
	}
	n := utf8.EncodeRune(tmp[:], r)
	for _, b := range tmp[:n] {
		if set(b) {
			sb.WriteByte('%')
			sb.WriteByte(upperHex[b>>4])
			sb.WriteByte(upperHex[b&15])
		} else {
			sb.WriteByte(b)
		}
	}
}

func pctEncodeString(s string, set func(byte) bool) string {
	// Work on the original bytes. A Location header can contain bytes
	// which are not valid UTF-8 and must not become replacement characters.
	var sb strings.Builder
	start := 0
	for i := 0; i < len(s); i++ {
		if b := s[i]; set(b) {
			sb.WriteString(s[start:i])
			sb.WriteByte('%')
			sb.WriteByte(upperHex[b>>4])
			sb.WriteByte(upperHex[b&15])
			start = i + 1
		}
	}
	if start == 0 {
		return s
	}
	sb.WriteString(s[start:])
	return sb.String()
}

func hexVal(b byte) byte {
	switch {
	case b >= '0' && b <= '9':
		return b - '0'
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10
	default:
		return b - 'A' + 10
	}
}

// pctDecodeBytes percent-decodes s (invalid sequences pass through).
func pctDecodeBytes(s string) []byte {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			out = append(out, hexVal(s[i+1])<<4|hexVal(s[i+2]))
			i += 2
			continue
		}
		out = append(out, s[i])
	}
	return out
}

// ---------------------------------------------------------------------------
// The basic URL parser. With a state override it mutates u in place and the
// returned error only distinguishes "failure" from "return".

func isASCIIAlpha(c rune) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isASCIIDigit(c rune) bool { return c >= '0' && c <= '9' }
func asciiLower(c rune) rune {
	if c >= 'A' && c <= 'Z' {
		return c + 32
	}
	return c
}

func isWindowsDriveLetter(s string, normalized bool) bool {
	if len(s) != 2 || !isASCIIAlpha(rune(s[0])) {
		return false
	}
	return s[1] == ':' || (!normalized && s[1] == '|')
}

func startsWithWindowsDriveLetter(rs []rune) bool {
	if len(rs) < 2 || !isASCIIAlpha(rs[0]) || (rs[1] != ':' && rs[1] != '|') {
		return false
	}
	if len(rs) == 2 {
		return true
	}
	switch rs[2] {
	case '/', '\\', '?', '#':
		return true
	}
	return false
}

func isSingleDotSegment(s string) bool { return s == "." || strings.EqualFold(s, "%2e") }

func isDoubleDotSegment(s string) bool {
	switch strings.ToLower(s) {
	case "..", ".%2e", "%2e.", "%2e%2e":
		return true
	}
	return false
}

func (u *wURL) shortenPath() {
	if u.scheme == "file" && len(u.path) == 1 && isWindowsDriveLetter(u.path[0], true) {
		return
	}
	if len(u.path) > 0 {
		u.path = u.path[:len(u.path)-1]
	}
}

func (u *wURL) parse(in string, base *wURL, override int) error {
	if strings.ContainsAny(in, "\t\n\r") {
		in = strings.Map(func(r rune) rune {
			if r == '\t' || r == '\n' || r == '\r' {
				return -1
			}
			return r
		}, in)
	}
	input := []rune(in)
	n := len(input)
	state := override
	if state == 0 {
		state = stSchemeStart
	}
	var buf []rune
	atSign, insideBrackets, passwordSeen := false, false, false
	const eof = rune(-1)
	for p := 0; p <= n; p++ {
		c := eof
		if p >= 0 && p < n {
			c = input[p]
		}
		next := func(k int) rune {
			if p+k >= 0 && p+k < n {
				return input[p+k]
			}
			return eof
		}
		switch state {
		case stSchemeStart:
			if isASCIIAlpha(c) {
				buf = append(buf, asciiLower(c))
				state = stScheme
			} else if override == 0 {
				state = stNoScheme
				p--
			} else {
				return errInvalidURL
			}
		case stScheme:
			if isASCIIAlpha(c) || isASCIIDigit(c) || c == '+' || c == '-' || c == '.' {
				buf = append(buf, asciiLower(c))
			} else if c == ':' {
				s := string(buf)
				if override != 0 {
					_, bs := wSpecialSchemes[s]
					if u.special() != bs {
						return nil
					}
					if (u.credentials() || u.port >= 0) && s == "file" {
						return nil
					}
					if u.scheme == "file" && u.hasHost && u.host == "" {
						return nil
					}
				}
				u.scheme = s
				if override != 0 {
					if u.port >= 0 && u.port == wDefaultPort(u.scheme) {
						u.port = -1
					}
					return nil
				}
				buf = buf[:0]
				switch {
				case u.scheme == "file":
					state = stFile
				case u.special() && base != nil && base.scheme == u.scheme:
					state = stSpecialRelativeOrAuthority
				case u.special():
					state = stSpecialAuthoritySlashes
				case next(1) == '/':
					state = stPathOrAuthority
					p++
				default:
					u.opaque, u.opath = true, ""
					state = stOpaquePath
				}
			} else if override == 0 {
				buf = buf[:0]
				state = stNoScheme
				p = -1
			} else {
				return errInvalidURL
			}
		case stNoScheme:
			if base == nil || (base.opaque && c != '#') {
				return errInvalidURL
			}
			if base.opaque && c == '#' {
				u.scheme = base.scheme
				u.opaque, u.opath = true, base.opath
				u.query, u.hasQuery = base.query, base.hasQuery
				u.frag, u.hasFrag = "", true
				state = stFragment
			} else if base.scheme != "file" {
				state = stRelative
				p--
			} else {
				state = stFile
				p--
			}
		case stSpecialRelativeOrAuthority:
			if c == '/' && next(1) == '/' {
				state = stSpecialAuthorityIgnoreSlashes
				p++
			} else {
				state = stRelative
				p--
			}
		case stPathOrAuthority:
			if c == '/' {
				state = stAuthority
			} else {
				state = stPath
				p--
			}
		case stRelative:
			u.scheme = base.scheme
			if c == '/' || (u.special() && c == '\\') {
				state = stRelativeSlash
			} else {
				u.username, u.password = base.username, base.password
				u.host, u.hasHost, u.port = base.host, base.hasHost, base.port
				u.path = append([]string(nil), base.path...)
				u.query, u.hasQuery = base.query, base.hasQuery
				switch {
				case c == '?':
					u.query, u.hasQuery = "", true
					state = stQuery
				case c == '#':
					u.frag, u.hasFrag = "", true
					state = stFragment
				case c != eof:
					u.query, u.hasQuery = "", false
					u.shortenPath()
					state = stPath
					p--
				}
			}
		case stRelativeSlash:
			if u.special() && (c == '/' || c == '\\') {
				state = stSpecialAuthorityIgnoreSlashes
			} else if c == '/' {
				state = stAuthority
			} else {
				u.username, u.password = base.username, base.password
				u.host, u.hasHost, u.port = base.host, base.hasHost, base.port
				state = stPath
				p--
			}
		case stSpecialAuthoritySlashes:
			if c == '/' && next(1) == '/' {
				state = stSpecialAuthorityIgnoreSlashes
				p++
			} else {
				state = stSpecialAuthorityIgnoreSlashes
				p--
			}
		case stSpecialAuthorityIgnoreSlashes:
			if c != '/' && c != '\\' {
				state = stAuthority
				p--
			}
		case stAuthority:
			if c == '@' {
				if atSign {
					buf = append([]rune("%40"), buf...)
				}
				atSign = true
				var user, pass strings.Builder
				user.WriteString(u.username)
				pass.WriteString(u.password)
				for _, r := range buf {
					if r == ':' && !passwordSeen {
						passwordSeen = true
						continue
					}
					if passwordSeen {
						pctEncodeRune(&pass, r, inUserinfoSet)
					} else {
						pctEncodeRune(&user, r, inUserinfoSet)
					}
				}
				u.username, u.password = user.String(), pass.String()
				buf = buf[:0]
			} else if c == eof || c == '/' || c == '?' || c == '#' || (u.special() && c == '\\') {
				if atSign && len(buf) == 0 {
					return errInvalidURL
				}
				p -= len(buf) + 1
				buf = buf[:0]
				state = stHost
			} else {
				buf = append(buf, c)
			}
		case stHost, stHostname:
			if override != 0 && u.scheme == "file" {
				p--
				state = stFileHost
			} else if c == ':' && !insideBrackets {
				if len(buf) == 0 {
					return errInvalidURL
				}
				if override == stHostname {
					return errInvalidURL
				}
				h, err := parseHost(string(buf), !u.special())
				if err != nil {
					return err
				}
				u.host, u.hasHost = h, true
				buf = buf[:0]
				state = stPort
			} else if c == eof || c == '/' || c == '?' || c == '#' || (u.special() && c == '\\') {
				p--
				if u.special() && len(buf) == 0 {
					return errInvalidURL
				} else if override != 0 && len(buf) == 0 && (u.credentials() || u.port >= 0) {
					return errInvalidURL
				}
				h, err := parseHost(string(buf), !u.special())
				if err != nil {
					return err
				}
				u.host, u.hasHost = h, true
				buf = buf[:0]
				state = stPathStart
				if override != 0 {
					return nil
				}
			} else {
				if c == '[' {
					insideBrackets = true
				}
				if c == ']' {
					insideBrackets = false
				}
				buf = append(buf, c)
			}
		case stPort:
			if isASCIIDigit(c) {
				buf = append(buf, c)
			} else if c == eof || c == '/' || c == '?' || c == '#' || (u.special() && c == '\\') || override != 0 {
				if len(buf) != 0 {
					port := 0
					for _, d := range buf {
						port = port*10 + int(d-'0')
						if port > 65535 {
							return errInvalidURL
						}
					}
					if port == wDefaultPort(u.scheme) {
						u.port = -1
					} else {
						u.port = port
					}
					buf = buf[:0]
					if override != 0 {
						return nil
					}
				}
				if override != 0 {
					return errInvalidURL
				}
				state = stPathStart
				p--
			} else {
				return errInvalidURL
			}
		case stFile:
			u.scheme = "file"
			u.host, u.hasHost = "", true
			if c == '/' || c == '\\' {
				state = stFileSlash
			} else if base != nil && base.scheme == "file" {
				u.host, u.hasHost = base.host, base.hasHost
				u.path = append([]string(nil), base.path...)
				u.query, u.hasQuery = base.query, base.hasQuery
				switch {
				case c == '?':
					u.query, u.hasQuery = "", true
					state = stQuery
				case c == '#':
					u.frag, u.hasFrag = "", true
					state = stFragment
				case c != eof:
					u.query, u.hasQuery = "", false
					if !startsWithWindowsDriveLetter(input[p:]) {
						u.shortenPath()
					} else {
						u.path = nil
					}
					state = stPath
					p--
				}
			} else {
				state = stPath
				p--
			}
		case stFileSlash:
			if c == '/' || c == '\\' {
				state = stFileHost
			} else {
				if base != nil && base.scheme == "file" {
					u.host, u.hasHost = base.host, base.hasHost
					if !startsWithWindowsDriveLetter(input[min(p, n):]) && len(base.path) > 0 && isWindowsDriveLetter(base.path[0], true) {
						u.path = append(u.path, base.path[0])
					}
				}
				state = stPath
				p--
			}
		case stFileHost:
			if c == eof || c == '/' || c == '\\' || c == '?' || c == '#' {
				p--
				if override == 0 && isWindowsDriveLetter(string(buf), false) {
					state = stPath
				} else if len(buf) == 0 {
					u.host, u.hasHost = "", true
					if override != 0 {
						return nil
					}
					state = stPathStart
				} else {
					h, err := parseHost(string(buf), !u.special())
					if err != nil {
						return err
					}
					if h == "localhost" {
						h = ""
					}
					u.host, u.hasHost = h, true
					if override != 0 {
						return nil
					}
					buf = buf[:0]
					state = stPathStart
				}
			} else {
				buf = append(buf, c)
			}
		case stPathStart:
			if u.special() {
				state = stPath
				if c != '/' && c != '\\' {
					p--
				}
			} else if override == 0 && c == '?' {
				u.query, u.hasQuery = "", true
				state = stQuery
			} else if override == 0 && c == '#' {
				u.frag, u.hasFrag = "", true
				state = stFragment
			} else if c != eof {
				state = stPath
				if c != '/' {
					p--
				}
			} else if override != 0 && !u.hasHost {
				u.path = append(u.path, "")
			}
		case stPath:
			slash := c == '/' || (u.special() && c == '\\')
			if c == eof || slash || (override == 0 && (c == '?' || c == '#')) {
				seg := string(buf)
				if isDoubleDotSegment(seg) {
					u.shortenPath()
					if !slash {
						u.path = append(u.path, "")
					}
				} else if isSingleDotSegment(seg) {
					if !slash {
						u.path = append(u.path, "")
					}
				} else {
					if u.scheme == "file" && len(u.path) == 0 && isWindowsDriveLetter(seg, false) {
						seg = seg[:1] + ":"
					}
					u.path = append(u.path, seg)
				}
				buf = buf[:0]
				if c == '?' {
					u.query, u.hasQuery = "", true
					state = stQuery
				} else if c == '#' {
					u.frag, u.hasFrag = "", true
					state = stFragment
				}
			} else {
				var sb strings.Builder
				pctEncodeRune(&sb, c, inPathSet)
				buf = append(buf, []rune(sb.String())...)
			}
		case stOpaquePath:
			// the path up to ? or # at once: appending a character at a time
			// to the string is quadratic (megabytes of data: URLs)
			var sb strings.Builder
			sb.WriteString(u.opath)
			for ; p < n && input[p] != '?' && input[p] != '#'; p++ {
				if input[p] != ' ' {
					pctEncodeRune(&sb, input[p], inC0Set)
				} else if nx := next(1); nx == '?' || nx == '#' {
					sb.WriteString("%20")
				} else {
					sb.WriteByte(' ')
				}
			}
			u.opath = sb.String()
			switch {
			case p < n && input[p] == '?':
				u.query, u.hasQuery = "", true
				state = stQuery
			case p < n && input[p] == '#':
				u.frag, u.hasFrag = "", true
				state = stFragment
			}
		case stQuery:
			if (override == 0 && c == '#') || c == eof {
				set := inQuerySet
				if u.special() {
					set = inSpecialQuerySet
				}
				if u.qenc != "" && u.special() && u.scheme != "ws" && u.scheme != "wss" {
					u.query += encPctEncodeQuery(string(buf), u.qenc, set) // encoding.go
				} else {
					u.query += pctEncodeString(string(buf), set)
				}
				buf = buf[:0]
				if c == '#' {
					u.frag, u.hasFrag = "", true
					state = stFragment
				}
			} else {
				buf = append(buf, c)
			}
		case stFragment:
			// the rest at once (see stOpaquePath)
			var sb strings.Builder
			sb.WriteString(u.frag)
			for ; p < n; p++ {
				pctEncodeRune(&sb, input[p], inFragmentSet)
			}
			u.frag = sb.String()
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Hosts

var whatwgIDNA = idna.New(
	idna.MapForLookup(),
	idna.BidiRule(),
	idna.CheckJoiners(true),
	idna.Transitional(false),
	idna.CheckHyphens(false),
	idna.StrictDomainName(false),
	idna.VerifyDNSLength(false),
)

func isForbiddenHostCodePoint(r rune) bool {
	switch r {
	case 0, '\t', '\n', '\r', ' ', '#', '/', ':', '<', '>', '?', '@', '[', '\\', ']', '^', '|':
		return true
	}
	return false
}

func isForbiddenDomainCodePoint(r rune) bool {
	return isForbiddenHostCodePoint(r) || r <= 0x1f || r == '%' || r == 0x7f
}

// parseHost returns the serialized host.
func parseHost(input string, opaque bool) (string, error) {
	if strings.HasPrefix(input, "[") {
		if !strings.HasSuffix(input, "]") || len(input) < 2 {
			return "", errInvalidURL
		}
		a, ok := parseIPv6([]rune(input[1 : len(input)-1]))
		if !ok {
			return "", errInvalidURL
		}
		return "[" + serializeIPv6(a) + "]", nil
	}
	if opaque {
		for _, r := range input {
			if isForbiddenHostCodePoint(r) {
				return "", errInvalidURL
			}
		}
		return pctEncodeString(input, inC0Set), nil
	}
	domain := strings.ToValidUTF8(string(pctDecodeBytes(input)), "�")
	ascii, err := domainToASCII(domain)
	if err != nil {
		return "", err
	}
	if endsInNumber(ascii) {
		v, ok := parseIPv4(ascii)
		if !ok {
			return "", errInvalidURL
		}
		return strconv.Itoa(int(v>>24)) + "." + strconv.Itoa(int(v>>16&255)) + "." + strconv.Itoa(int(v>>8&255)) + "." + strconv.Itoa(int(v&255)), nil
	}
	return ascii, nil
}

func domainToASCII(d string) (string, error) {
	out := ""
	needIDNA := !isASCII(d)
	if !needIDNA {
		low := strings.ToLower(d)
		if strings.HasPrefix(low, "xn--") || strings.Contains(low, ".xn--") {
			needIDNA = true
		} else {
			out = low
		}
	}
	if needIDNA {
		a, err := whatwgIDNA.ToASCII(d)
		if err != nil {
			return "", errInvalidURL
		}
		out = a
	}
	if out == "" {
		return "", errInvalidURL
	}
	for _, r := range out {
		if isForbiddenDomainCodePoint(r) {
			return "", errInvalidURL
		}
	}
	return out, nil
}

func endsInNumber(s string) bool {
	parts := strings.Split(s, ".")
	if parts[len(parts)-1] == "" {
		if len(parts) == 1 {
			return false
		}
		parts = parts[:len(parts)-1]
	}
	last := parts[len(parts)-1]
	if last != "" {
		digits := true
		for i := 0; i < len(last); i++ {
			if last[i] < '0' || last[i] > '9' {
				digits = false
				break
			}
		}
		if digits {
			return true
		}
	}
	_, ok := parseIPv4Number(last)
	return ok
}

func parseIPv4Number(s string) (uint64, bool) {
	if s == "" {
		return 0, false
	}
	radix := uint64(10)
	if len(s) >= 2 && (s[:2] == "0x" || s[:2] == "0X") {
		s, radix = s[2:], 16
	} else if len(s) >= 2 && s[0] == '0' {
		s, radix = s[1:], 8
	}
	if s == "" {
		return 0, true
	}
	var v uint64
	for i := 0; i < len(s); i++ {
		ch := s[i]
		var d uint64
		switch {
		case ch >= '0' && ch <= '9':
			d = uint64(ch - '0')
		case radix == 16 && isHex(ch):
			d = uint64(hexVal(ch))
		default:
			return 0, false
		}
		if d >= radix {
			return 0, false
		}
		if v < 1<<40 {
			v = v*radix + d
		}
	}
	return v, true
}

func parseIPv4(s string) (uint32, bool) {
	parts := strings.Split(s, ".")
	if parts[len(parts)-1] == "" && len(parts) > 1 {
		parts = parts[:len(parts)-1]
	}
	if len(parts) > 4 {
		return 0, false
	}
	nums := make([]uint64, 0, 4)
	for _, p := range parts {
		v, ok := parseIPv4Number(p)
		if !ok {
			return 0, false
		}
		nums = append(nums, v)
	}
	for _, v := range nums[:len(nums)-1] {
		if v > 255 {
			return 0, false
		}
	}
	last := nums[len(nums)-1]
	if last >= uint64(1)<<(8*(5-len(nums))) {
		return 0, false
	}
	ip := last
	for i, v := range nums[:len(nums)-1] {
		ip += v << (8 * (3 - i))
	}
	return uint32(ip), true
}

func parseIPv6(in []rune) ([8]uint16, bool) {
	var addr [8]uint16
	pieceIndex, compress, p := 0, -1, 0
	n := len(in)
	at := func(i int) rune {
		if i < n {
			return in[i]
		}
		return -1
	}
	hexv := func(r rune) (uint16, bool) {
		if r >= 0 && r < 128 && isHex(byte(r)) {
			return uint16(hexVal(byte(r))), true
		}
		return 0, false
	}
	if at(p) == ':' {
		if at(p+1) != ':' {
			return addr, false
		}
		p += 2
		pieceIndex++
		compress = pieceIndex
	}
	for at(p) != -1 {
		if pieceIndex == 8 {
			return addr, false
		}
		if at(p) == ':' {
			if compress != -1 {
				return addr, false
			}
			p++
			pieceIndex++
			compress = pieceIndex
			continue
		}
		value, length := uint16(0), 0
		for length < 4 {
			h, ok := hexv(at(p))
			if !ok {
				break
			}
			value = value*16 + h
			p++
			length++
		}
		if at(p) == '.' {
			if length == 0 {
				return addr, false
			}
			p -= length
			if pieceIndex > 6 {
				return addr, false
			}
			numbersSeen := 0
			for at(p) != -1 {
				ipv4Piece := -1
				if numbersSeen > 0 {
					if at(p) == '.' && numbersSeen < 4 {
						p++
					} else {
						return addr, false
					}
				}
				if !isASCIIDigit(at(p)) {
					return addr, false
				}
				for isASCIIDigit(at(p)) {
					num := int(at(p) - '0')
					if ipv4Piece == -1 {
						ipv4Piece = num
					} else if ipv4Piece == 0 {
						return addr, false
					} else {
						ipv4Piece = ipv4Piece*10 + num
					}
					if ipv4Piece > 255 {
						return addr, false
					}
					p++
				}
				addr[pieceIndex] = addr[pieceIndex]*0x100 + uint16(ipv4Piece)
				numbersSeen++
				if numbersSeen == 2 || numbersSeen == 4 {
					pieceIndex++
				}
			}
			if numbersSeen != 4 {
				return addr, false
			}
			break
		} else if at(p) == ':' {
			p++
			if at(p) == -1 {
				return addr, false
			}
		} else if at(p) != -1 {
			return addr, false
		}
		addr[pieceIndex] = value
		pieceIndex++
	}
	if compress != -1 {
		swaps := pieceIndex - compress
		pieceIndex = 7
		for pieceIndex != 0 && swaps > 0 {
			addr[pieceIndex], addr[compress+swaps-1] = addr[compress+swaps-1], addr[pieceIndex]
			pieceIndex--
			swaps--
		}
	} else if pieceIndex != 8 {
		return addr, false
	}
	return addr, true
}

func serializeIPv6(a [8]uint16) string {
	// The first longest run of two or more zero pieces is compressed.
	compress, best := -1, 1
	for i := 0; i < 8; {
		if a[i] != 0 {
			i++
			continue
		}
		j := i
		for j < 8 && a[j] == 0 {
			j++
		}
		if j-i > best {
			compress, best = i, j-i
		}
		i = j
	}
	var sb strings.Builder
	ignore0 := false
	for i := 0; i < 8; i++ {
		if ignore0 && a[i] == 0 {
			continue
		}
		ignore0 = false
		if compress == i {
			if i == 0 {
				sb.WriteString("::")
			} else {
				sb.WriteString(":")
			}
			ignore0 = true
			continue
		}
		sb.WriteString(strconv.FormatUint(uint64(a[i]), 16))
		if i != 7 {
			sb.WriteByte(':')
		}
	}
	return sb.String()
}

// ---------------------------------------------------------------------------
// Serialization and components

func (u *wURL) pathString() string {
	if u.opaque {
		return u.opath
	}
	var sb strings.Builder
	for _, s := range u.path {
		sb.WriteByte('/')
		sb.WriteString(s)
	}
	return sb.String()
}

func (u *wURL) serialize(excludeFragment bool) string {
	var sb strings.Builder
	sb.WriteString(u.scheme)
	sb.WriteByte(':')
	if u.hasHost {
		sb.WriteString("//")
		if u.credentials() {
			sb.WriteString(u.username)
			if u.password != "" {
				sb.WriteByte(':')
				sb.WriteString(u.password)
			}
			sb.WriteByte('@')
		}
		sb.WriteString(u.host)
		if u.port >= 0 {
			sb.WriteByte(':')
			sb.WriteString(strconv.Itoa(u.port))
		}
	} else if !u.opaque && len(u.path) > 1 && u.path[0] == "" {
		sb.WriteString("/.")
	}
	sb.WriteString(u.pathString())
	if u.hasQuery {
		sb.WriteByte('?')
		sb.WriteString(u.query)
	}
	if !excludeFragment && u.hasFrag {
		sb.WriteByte('#')
		sb.WriteString(u.frag)
	}
	return sb.String()
}

func (u *wURL) String() string { return u.serialize(false) }

func (u *wURL) hostPort() string {
	if !u.hasHost {
		return ""
	}
	if u.port >= 0 {
		return u.host + ":" + strconv.Itoa(u.port)
	}
	return u.host
}

func (u *wURL) origin() string {
	switch u.scheme {
	case "blob":
		if pu, err := whatwgParse(u.pathString(), nil); err == nil && (pu.scheme == "http" || pu.scheme == "https") {
			return pu.origin()
		}
	case "ftp", "http", "https", "ws", "wss":
		return u.scheme + "://" + u.hostPort()
	}
	return "null"
}

// set implements the URL API setters (component names as in the API, plus
// "query" for the raw query update steps of URLSearchParams). It reports
// false only when an href is unparsable.
func (u *wURL) set(component, value string, null bool) bool {
	switch component {
	case "href":
		nu, err := whatwgParse(value, nil)
		if err != nil {
			return false
		}
		*u = *nu
	case "protocol":
		_ = u.parse(value+":", nil, stSchemeStart)
	case "username":
		if !u.cannotHaveCredentials() {
			u.username = pctEncodeString(value, inUserinfoSet)
		}
	case "password":
		if !u.cannotHaveCredentials() {
			u.password = pctEncodeString(value, inUserinfoSet)
		}
	case "host":
		if !u.opaque {
			_ = u.parse(value, nil, stHost)
		}
	case "hostname":
		if !u.opaque {
			_ = u.parse(value, nil, stHostname)
		}
	case "port":
		if !u.cannotHaveCredentials() {
			if value == "" {
				u.port = -1
			} else {
				_ = u.parse(value, nil, stPort)
			}
		}
	case "pathname":
		if !u.opaque {
			u.path = nil
			_ = u.parse(value, nil, stPathStart)
		}
	case "search":
		if value == "" {
			u.query, u.hasQuery = "", false
			return true
		}
		u.query, u.hasQuery = "", true
		_ = u.parse(strings.TrimPrefix(value, "?"), nil, stQuery)
	case "hash":
		if value == "" {
			u.frag, u.hasFrag = "", false
			return true
		}
		u.frag, u.hasFrag = "", true
		_ = u.parse(strings.TrimPrefix(value, "#"), nil, stFragment)
	case "query":
		u.query, u.hasQuery = value, !null
	}
	return true
}

// toNetURL converts the record to a net/url URL whose String() gives back
// the WHATWG serialization wherever net/url can represent it.
func (u *wURL) toNetURL() *url.URL {
	href := u.String()
	if nu, err := url.Parse(href); err == nil {
		return nu
	}
	if nu, err := url.Parse(escapeStrayPercents(href)); err == nil {
		return nu
	}
	nu := &url.URL{Scheme: u.scheme, Host: u.hostPort(), RawQuery: u.query, ForceQuery: u.hasQuery && u.query == "", Fragment: u.frag}
	if u.opaque {
		nu.Opaque = u.opath
	} else {
		nu.Path = u.pathString()
	}
	if u.credentials() {
		nu.User = url.UserPassword(u.username, u.password)
	}
	return nu
}

// record builds the object the JavaScript URL class reads its components from.
func (u *wURL) record(vm *js.Realm) *js.Object {
	o := vm.NewObject()
	_ = o.Set("href", js.Str(u.String()))
	_ = o.Set("origin", js.Str(u.origin()))
	_ = o.Set("protocol", js.Str(u.scheme+":"))
	_ = o.Set("scheme", js.Str(u.scheme))
	_ = o.Set("username", js.Str(u.username))
	_ = o.Set("password", js.Str(u.password))
	_ = o.Set("host", js.Str(u.hostPort()))
	hostname := ""
	if u.hasHost {
		hostname = u.host
	}
	_ = o.Set("hostname", js.Str(hostname))
	port := ""
	if u.port >= 0 {
		port = strconv.Itoa(u.port)
	}
	_ = o.Set("port", js.Str(port))
	_ = o.Set("pathname", js.Str(u.pathString()))
	_ = o.Set("opaque", js.Bool(u.opaque))
	search, hash := "", ""
	if u.hasQuery && u.query != "" {
		search = "?" + u.query
	}
	if u.hasFrag && u.frag != "" {
		hash = "#" + u.frag
	}
	_ = o.Set("search", js.Str(search))
	_ = o.Set("hash", js.Str(hash))
	if u.hasQuery {
		_ = o.Set("query", js.Str(u.query))
	} else {
		_ = o.Set("query", js.Null)
	}
	if u.hasFrag {
		_ = o.Set("fragment", js.Str(u.frag))
	} else {
		_ = o.Set("fragment", js.Null)
	}
	return o
}

// ---------------------------------------------------------------------------
// URLPattern canonicalization (the URL parser driven with state overrides).

func dummyURL() *wURL {
	return &wURL{scheme: "https", host: "dummy.invalid", hasHost: true, port: -1, path: []string{""}}
}

// urlCanonicalize returns the canonical form of a URLPattern component
// value, or false when the URL parser rejects it.
func urlCanonicalize(kind, value string, protocol *string) (string, bool) {
	if value == "" {
		return "", true
	}
	switch kind {
	case "protocol":
		u, err := whatwgParse(value+"://dummy.invalid/", nil)
		if err != nil {
			return "", false
		}
		return u.scheme, true
	case "username":
		return pctEncodeString(value, inUserinfoSet), true
	case "password":
		return pctEncodeString(value, inUserinfoSet), true
	case "hostname":
		u := dummyURL()
		if u.parse(value, nil, stHostname) != nil {
			return "", false
		}
		if !u.hasHost {
			return "", true
		}
		return u.host, true
	case "ipv6hostname":
		var sb strings.Builder
		for _, r := range value {
			if !(r < 128 && isHex(byte(r))) && r != '[' && r != ']' && r != ':' {
				return "", false
			}
			sb.WriteRune(asciiLower(r))
		}
		return sb.String(), true
	case "port":
		u := &wURL{port: -1, hasHost: true, host: "dummy.invalid"}
		if protocol != nil {
			u.scheme = *protocol
		}
		if u.parse(value, nil, stPort) != nil {
			return "", false
		}
		if u.port < 0 {
			return "", true
		}
		return strconv.Itoa(u.port), true
	case "pathname":
		leading := strings.HasPrefix(value, "/")
		mod := value
		if !leading {
			mod = "/-" + value
		}
		u := dummyURL()
		u.path = nil
		if u.parse(mod, nil, stPathStart) != nil {
			return "", false
		}
		res := u.pathString()
		if !leading {
			res = string([]rune(res)[min(2, utf8.RuneCountInString(res)):])
		}
		return res, true
	case "opaquepathname":
		u := &wURL{port: -1, opaque: true}
		if u.parse(value, nil, stOpaquePath) != nil {
			return "", false
		}
		return u.opath, true
	case "search":
		u := dummyURL()
		u.hasQuery = true
		_ = u.parse(value, nil, stQuery)
		return u.query, true
	case "hash":
		u := dummyURL()
		u.hasFrag = true
		_ = u.parse(value, nil, stFragment)
		return u.frag, true
	}
	return "", false
}

// isIdentCodePoint reports whether r may start (first) or continue a
// JavaScript identifier (ID_Start/ID_Continue plus $, _ and ZWNJ/ZWJ).
func isIdentCodePoint(r rune, first bool) bool {
	if r == '$' || r == '_' {
		return true
	}
	if !first && (r == 0x200c || r == 0x200d) {
		return true
	}
	if unicode.Is(unicode.Pattern_Syntax, r) || unicode.Is(unicode.Pattern_White_Space, r) {
		return false
	}
	if unicode.IsLetter(r) || unicode.Is(unicode.Nl, r) || unicode.Is(unicode.Other_ID_Start, r) {
		return true
	}
	if first {
		return false
	}
	return unicode.In(r, unicode.Mn, unicode.Mc, unicode.Nd, unicode.Pc, unicode.Other_ID_Continue)
}

// installURLNatives adds the URL helpers to the native object N.
func (c *Context) installURLNatives(n *js.Object) {
	vm := c.realm()
	_ = n.Set("parseURL", newFn(vm, "parseURL", func(call *js.Call) (js.Value, error) {
		ref := call.String(0)
		var base *wURL
		if b := call.Arg(1); !b.IsUndefined() {
			bu, err := whatwgParse(call.String(1), nil)
			if err != nil {
				return js.Null, nil
			}
			base = bu
		}
		u, err := whatwgParse(ref, base)
		if err != nil {
			return js.Null, nil
		}
		return u.record(vm).Value(), nil
	}))
	// urlSet(href, component, value) -> record of the updated URL, or null.
	_ = n.Set("urlSet", newFn(vm, "urlSet", func(call *js.Call) (js.Value, error) {
		u, err := whatwgParse(call.String(0), nil)
		if err != nil {
			return js.Null, nil
		}
		v := call.Arg(2)
		if !u.set(call.String(1), toStr(v), isNullish(v)) {
			return js.Null, nil
		}
		return u.record(vm).Value(), nil
	}))
	// urlCanon(kind, value[, protocol]) -> canonical string, or null.
	_ = n.Set("urlCanon", newFn(vm, "urlCanon", func(call *js.Call) (js.Value, error) {
		var proto *string
		if p := call.Arg(2); !isNullish(p) {
			s := toStr(p)
			proto = &s
		}
		s, ok := urlCanonicalize(call.String(0), call.String(1), proto)
		if !ok {
			return js.Null, nil
		}
		return js.Str(s), nil
	}))
	_ = n.Set("isIdentCodePoint", newFn(vm, "isIdentCodePoint", func(call *js.Call) (js.Value, error) {
		s := call.String(0)
		r, _ := utf8.DecodeRuneInString(s)
		return js.Bool(s != "" && isIdentCodePoint(r, call.Bool(1))), nil
	}))
}
