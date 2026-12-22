package browser

import "github.com/adrianliechti/scout/html"

// An img element whose source changes keeps showing its image until the
// new one has loaded, as Chrome's ImageLoader does ("this prevents
// flickering"): scripts see the new request at once (currentSrc,
// naturalWidth), but painting and layout keep the old image's pixels and
// size until the new image can be painted, or fails. Lazy loaders and
// responsive images that swap a placeholder or a smaller size for the
// image they want would otherwise blink out while it downloads.

type keptImage struct {
	url     string
	density float64
}

// keepImage notes that img n's source changes from st's to new: st's image
// is painted until new's has loaded, if it is loaded itself. When the
// source changes again before that, the image kept stays.
func (c *Context) keepImage(n *html.Node, st *imgState, new string) {
	ly, old := c.ly, st.url
	if ly == nil || old == new || old == "" || ly.paintable(old) == nil {
		return
	}
	if ly.kept == nil {
		ly.kept = map[*html.Node]keptImage{}
	}
	ly.kept[n] = keptImage{old, st.density}
}

// dropKeptImage stops painting the image n kept: its new request failed,
// and it shows as broken.
func (c *Context) dropKeptImage(n *html.Node) {
	if ly := c.ly; ly != nil && ly.kept[n].url != "" {
		delete(ly.kept, n)
		ly.imageRevision++
	}
}

// keptImage returns the URL of the image n paints in place of u, its own,
// while u's has not loaded ("" when there is none).
func (ly *lyState) keptImage(n *html.Node, u string) string {
	k := ly.kept[n].url
	if k == "" || ly.paintable(u) != nil || ly.paintable(k) == nil {
		return ""
	}
	return k
}

// settleKeptImages forgets the images kept for elements whose own image
// has loaded or failed (failed: the URLs painting could not load), or
// that left the document.
func (c *Context) settleKeptImages(failed map[string]bool) {
	ly := c.ly
	if ly == nil {
		return
	}
	for n := range ly.kept {
		u := c.replacedURL(n)
		switch {
		case ly.paintable(u) != nil, !c.isConnected(n):
			delete(ly.kept, n)
		case failed[u]:
			delete(ly.kept, n)
			ly.imageRevision++ // (it paints as broken now)
		}
	}
}
