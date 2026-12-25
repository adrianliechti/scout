package browser

import "strings"

// MediaType is a media type a browser plays: a container, and the codecs
// it plays in it.
type MediaType struct {
	// MIME is the container's type: "video/mp4", "audio/webm".
	MIME string
	// Codecs are RFC 6381 codecs parameters, or their prefixes: "avc1"
	// takes "avc1.64001f", "mp4a.40" takes "mp4a.40.2". A type that names
	// its codec (audio/mpeg) has none.
	Codecs []string
}

// VideoPlayer says what a browser's media elements play of video: the
// video types (video/*), with the codecs in each, audio ones included
// ("video/mp4" with "avc1" and "mp4a.40.2").
type VideoPlayer struct {
	Types []MediaType
}

// AudioPlayer says what they play of audio: the audio types (audio/*).
type AudioPlayer struct {
	Types []MediaType
}

// HLS uses the same AVC and AAC decoder capabilities as MP4. A playlist
// is a media element source, never a MediaSource byte stream.
func hlsType(mime string) bool {
	switch mime {
	case "application/vnd.apple.mpegurl", "application/x-mpegurl", "audio/mpegurl", "audio/x-mpegurl", "application/mpegurl":
		return true
	}
	return false
}

// ChromeVideo and ChromeAudio are the types Chrome plays: with them,
// canPlayType, MediaSource.isTypeSupported and navigator.mediaCapabilities
// answer as Chrome's do.
var (
	ChromeVideo = &VideoPlayer{Types: []MediaType{
		{"video/mp4", []string{"avc1", "hev1", "hvc1", "av01", "vp9", "vp09", "mp4a.40.2", "mp4a.40.5", "mp4a.40.29", "mp4a.67", "flac", "opus"}},
		{"video/webm", []string{"vp8", "vp8.0", "vp9", "vp9.0", "vp09", "av1", "av01", "opus", "vorbis"}},
		{"video/ogg", []string{"theora", "opus", "vorbis", "flac"}},
	}}
	ChromeAudio = &AudioPlayer{Types: []MediaType{
		{"audio/mp4", []string{"mp4a.40.2", "mp4a.40.5", "mp4a.40.29", "mp4a.67", "flac", "opus", "mp3"}},
		{"audio/webm", []string{"opus", "vorbis"}},
		{"audio/ogg", []string{"opus", "vorbis", "flac"}},
		{"audio/wav", []string{"1"}},
		{"audio/mpeg", nil}, {"audio/mp3", nil}, {"audio/aac", nil}, {"audio/flac", nil}, {"audio/x-flac", nil}, {"audio/x-m4a", nil},
	}}
)

// WithMedia returns the options with Chrome's players when media is true
// (ChromeVideo and ChromeAudio), as they are otherwise.
func (o Options) WithMedia(media bool) Options {
	if media {
		o.Video, o.Audio = ChromeVideo, ChromeAudio
	}
	return o
}

// impliedCodec maps the types that name their codec to it: "probably"
// without a codecs parameter, and none to take.
var impliedCodec = map[string]string{"audio/mpeg": "mp3", "audio/mp3": "mp3", "audio/aac": "mp4a", "audio/flac": "flac",
	"audio/x-flac": "flac", "audio/x-m4a": "mp4a"}

// playsMedia reports whether the browser plays media at all.
func (c *Context) playsMedia() bool {
	o := &c.page.b.opts
	return o.Video != nil || o.Audio != nil
}

// mediaType returns the browser's entry for a container's MIME type.
func (c *Context) mediaType(mime string) *MediaType {
	o := &c.page.b.opts
	var types []MediaType
	switch {
	case strings.HasPrefix(mime, "video/") && o.Video != nil:
		types = o.Video.Types
	case strings.HasPrefix(mime, "audio/") && o.Audio != nil:
		types = o.Audio.Types
	}
	for i := range types {
		if strings.EqualFold(types[i].MIME, mime) {
			return &types[i]
		}
	}
	return nil
}

// parseMediaType splits a type into its lower-case MIME type and the
// codecs of its codecs parameter (has: it has one).
func parseMediaType(t string) (mime string, codecs []string, has bool) {
	parts := strings.Split(t, ";")
	mime = strings.ToLower(strings.TrimSpace(parts[0]))
	for _, p := range parts[1:] {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "codecs") {
			continue
		}
		has = true
		for _, cd := range strings.Split(strings.Trim(strings.TrimSpace(v), `"`), ",") {
			if cd = strings.TrimSpace(cd); cd != "" {
				codecs = append(codecs, cd)
			}
		}
	}
	return mime, codecs, has
}

// canPlayType answers HTMLMediaElement.canPlayType from the browser's
// players.
func (c *Context) canPlayType(t string) string {
	mime, codecs, _ := parseMediaType(t)
	if hlsType(mime) {
		if !c.playsCodec("mp4", "avc1.42e01e") && !c.playsCodec("mp4", "mp4a.40.2") {
			return ""
		}
		for _, cd := range codecs {
			if !c.playsCodec("mp4", cd) {
				return ""
			}
		}
		if len(codecs) == 0 {
			return "maybe"
		}
		return "probably"
	}
	mt := c.mediaType(mime)
	if mt == nil {
		return ""
	}
	if impliedCodec[mime] != "" {
		if len(codecs) == 0 || mime == "audio/mpeg" && len(codecs) == 1 && codecs[0] == "mp3" {
			return "probably"
		}
		return ""
	}
	if len(codecs) == 0 {
		return "maybe"
	}
	result := "probably"
	for _, cd := range codecs {
		switch codecSupport(mt.Codecs, cd) {
		case "":
			return ""
		case "maybe":
			result = "maybe"
		}
	}
	return result
}

// profiled are the codecs whose codecs parameter names a profile: one
// without ("avc1") may or may not play.
var profiled = map[string]bool{"avc1": true, "avc3": true, "hev1": true, "hvc1": true, "av01": true, "vp09": true}

// codecSupport matches a codec against a type's codecs: "probably" for
// one they take, "maybe" for one less specific than one they take.
func codecSupport(list []string, cd string) string {
	for _, a := range list {
		switch {
		case cd == a && profiled[a]:
			return "maybe"
		case cd == a, strings.HasPrefix(cd, a+"."):
			return "probably"
		}
	}
	for _, a := range list {
		if strings.HasPrefix(a, cd+".") {
			return "maybe"
		}
	}
	return ""
}

// playsCodec reports whether the browser plays a track of a codec in a
// container ("mp4", "webm"): a type of the container takes it.
func (c *Context) playsCodec(container, codec string) bool {
	o := &c.page.b.opts
	var lists [][]MediaType
	if o.Video != nil {
		lists = append(lists, o.Video.Types)
	}
	if o.Audio != nil {
		lists = append(lists, o.Audio.Types)
	}
	for _, types := range lists {
		for _, mt := range types {
			_, sub, _ := strings.Cut(strings.ToLower(mt.MIME), "/")
			if containerOf(sub) != container {
				continue
			}
			if codecSupport(mt.Codecs, codec) == "probably" {
				return true
			}
			if implied := impliedCodec[strings.ToLower(mt.MIME)]; implied != "" && codecSupport([]string{implied}, codec) == "probably" {
				return true
			}
		}
	}
	return false
}

// containerOf names the container of a MIME subtype that scout reads.
func containerOf(sub string) string {
	switch sub {
	case "mp4", "quicktime", "x-m4a", "aac":
		return "mp4"
	case "webm":
		return "webm"
	case "mpeg", "mp3":
		return "mp3"
	}
	return sub
}
