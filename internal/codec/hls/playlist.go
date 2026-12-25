// Package hls reads unencrypted HTTP Live Streaming playlists (RFC 8216).
// The browser fetches the resources and chooses a playable variant.
package hls

import (
	"bytes"
	"errors"
	"math"
	"net/url"
	"strconv"
	"strings"
)

// A Resource is a whole file, or Length bytes of it starting at Offset.
type Resource struct {
	URL            string
	Offset, Length int64
}

type Segment struct {
	Resource
	Map           Resource // initialization segment, if any
	Start         float64  // seconds from the beginning of this playlist
	Duration      float64
	Discontinuity bool
}

type Variant struct {
	URL, Audio, Codecs string // Audio is the group ID of a separate rendition
	Bandwidth          int
}

type Playlist struct {
	Variants []Variant
	Audio    map[string]string // audio group ID to preferred rendition URL

	Segments []Segment
	Sequence int64 // number of the first segment
	Target   float64
	Duration float64
	End      bool
}

const MaxPlaylist = 2 << 20

var (
	errInvalid   = errors.New("hls: invalid playlist")
	errEncrypted = errors.New("hls: encrypted streams are unsupported")
)

// Sniff distinguishes HLS from a plain M3U list of media files.
func Sniff(b []byte) bool {
	b = bytes.TrimSpace(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")))
	first, _, _ := bytes.Cut(b, []byte("\n"))
	return bytes.Equal(bytes.TrimSpace(first), []byte("#EXTM3U")) && bytes.Contains(b, []byte("\n#EXT-X-"))
}

// Parse resolves references against the URL after any redirects. HLS may
// reference another origin, but cannot grant access to local files.
func Parse(base *url.URL, data []byte) (*Playlist, error) {
	if base == nil || len(data) > MaxPlaylist || !Sniff(data) {
		return nil, errInvalid
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	budget := 8 * MaxPlaylist
	resolve := func(s string) string {
		if s == "" || budget < 0 {
			return ""
		}
		u, err := base.Parse(s)
		if err != nil || u.Host == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
			return ""
		}
		result := u.String()
		budget -= len(result)
		return result
	}
	p := &Playlist{Audio: map[string]string{}}
	var variant *Variant
	var init Resource
	var segment Segment
	var span string
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		tag, value, _ := strings.Cut(line, ":")
		switch tag {
		case "#EXT-X-STREAM-INF":
			a := attributes(value)
			rate, _ := strconv.Atoi(a["BANDWIDTH"])
			variant = &Variant{Bandwidth: rate, Codecs: a["CODECS"], Audio: a["AUDIO"]}
		case "#EXT-X-MEDIA":
			a := attributes(value)
			id := a["GROUP-ID"]
			if a["TYPE"] == "AUDIO" && id != "" && (p.Audio[id] == "" || a["DEFAULT"] == "YES") {
				p.Audio[id] = resolve(a["URI"])
			}
		case "#EXT-X-KEY", "#EXT-X-SESSION-KEY":
			if attributes(value)["METHOD"] != "NONE" {
				return nil, errEncrypted
			}
		case "#EXT-X-MEDIA-SEQUENCE":
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 0 || n > math.MaxInt64-MaxPlaylist {
				return nil, errInvalid
			}
			p.Sequence = n
		case "#EXT-X-TARGETDURATION":
			p.Target, _ = strconv.ParseFloat(value, 64)
			if !(p.Target > 0 && p.Target <= 86400) {
				return nil, errInvalid
			}
		case "#EXT-X-MAP":
			a := attributes(value)
			init = Resource{URL: resolve(a["URI"])}
			if init.URL == "" || !init.byteRange(a["BYTERANGE"], nil) {
				return nil, errInvalid
			}
		case "#EXT-X-BYTERANGE":
			span = value
		case "#EXT-X-DISCONTINUITY":
			segment.Discontinuity = true
		case "#EXT-X-ENDLIST":
			p.End = true
		case "#EXTINF":
			d, _, _ := strings.Cut(value, ",")
			segment.Duration, _ = strconv.ParseFloat(strings.TrimSpace(d), 64)
		default:
			if line[0] == '#' {
				continue
			}
			u := resolve(line)
			if u == "" {
				return nil, errInvalid
			}
			if variant != nil {
				variant.URL = u
				p.Variants = append(p.Variants, *variant)
				variant = nil
				continue
			}
			segment.URL, segment.Start, segment.Map = u, p.Duration, init
			if !(segment.Duration > 0 && segment.Duration <= 86400) || !segment.byteRange(span, p.Segments) {
				return nil, errInvalid
			}
			p.Segments = append(p.Segments, segment)
			p.Duration += segment.Duration
			segment, span = Segment{}, ""
		}
	}
	if (len(p.Variants) == 0) == (len(p.Segments) == 0) || variant != nil || segment.Duration != 0 {
		return nil, errInvalid
	}
	return p, nil
}

func (r *Resource) byteRange(s string, prev []Segment) bool {
	if s == "" {
		return true
	}
	n, off, explicit := strings.Cut(s, "@")
	var err error
	if r.Length, err = strconv.ParseInt(n, 10, 64); err != nil || r.Length <= 0 {
		return false
	}
	if explicit {
		r.Offset, err = strconv.ParseInt(off, 10, 64)
	} else {
		if len(prev) == 0 {
			return false
		}
		last := prev[len(prev)-1]
		if last.URL != r.URL || last.Length == 0 {
			return false
		}
		r.Offset = last.Offset + last.Length
	}
	return err == nil && r.Offset >= 0 && r.Offset <= math.MaxInt64-r.Length
}

// Commas inside quoted strings (in particular CODECS and URI) are data.
func attributes(s string) map[string]string {
	a := make(map[string]string)
	for s != "" {
		key, rest, ok := strings.Cut(s, "=")
		if !ok {
			break
		}
		var value string
		if strings.HasPrefix(rest, "\"") {
			value, s, ok = strings.Cut(rest[1:], "\"")
			if !ok {
				break
			}
			s = strings.TrimPrefix(s, ",")
		} else {
			value, s, _ = strings.Cut(rest, ",")
		}
		a[strings.TrimSpace(key)] = value
	}
	return a
}
