package browser

import (
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// mediaTrackMutation runs the <track> insertion steps: when a track element
// becomes a child of a media element, media.js (N.trackInserted) honors the
// automatic text track selection and starts the track processing model, in
// a task as the HTML Standard's "await a stable state" allows.
func (c *Context) mediaTrackMutation(rec *mutationRecord) {
	t := rec.target
	if t == nil || t.Type != html.ElementNode || t.Namespace != "" || (t.Data != "video" && t.Data != "audio") {
		return
	}
	for _, n := range rec.added {
		if n.Type != html.ElementNode || n.Namespace != "" || n.Data != "track" {
			continue
		}
		media, track := t, n
		c.queueTask(0, func() {
			if fn, ok := assertFunction(jsGet(c.native(), "trackInserted")); ok {
				if _, err := fn(js.Undefined, c.wrap(media), c.wrap(track)); err != nil {
					c.reportException(err)
				}
			}
		})
	}
}
