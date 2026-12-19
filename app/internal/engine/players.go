package engine

import (
	"strings"

	"github.com/adrianliechti/scout/browser"
)

// ParseMediaTypes reads a list of media types, as the Scout app's
// scout_set_players gives them: "video/mp4:avc1,mp4a.40.2;video/webm:vp09,opus"
// (a type without codecs names its codec: "audio/mpeg").
func ParseMediaTypes(s string) []browser.MediaType {
	var out []browser.MediaType
	for _, t := range strings.Split(s, ";") {
		mime, codecs, _ := strings.Cut(strings.TrimSpace(t), ":")
		if mime = strings.TrimSpace(mime); mime == "" {
			continue
		}
		mt := browser.MediaType{MIME: mime}
		for _, c := range strings.Split(codecs, ",") {
			if c = strings.TrimSpace(c); c != "" {
				mt.Codecs = append(mt.Codecs, c)
			}
		}
		out = append(out, mt)
	}
	return out
}
