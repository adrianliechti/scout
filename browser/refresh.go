package browser

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/scout/js"
	"golang.org/x/net/html"
)

// HTTP Refresh and <meta http-equiv=refresh> share one redirect per
// document. Resolve it at insertion, but count the delay from load.
type documentRefresh struct {
	url   *url.URL
	delay time.Duration
	timer int
}

func (c *Context) metaConnected(n *html.Node) {
	if n.Namespace != "" || !strings.EqualFold(attr(n, "http-equiv"), "refresh") {
		return
	}
	for f := c.bctx(); f != nil; f = f.parent {
		if f.element != nil {
			if v, ok := getAttr(f.element, "sandbox"); ok && !hasToken(v, "allow-scripts") {
				return // sandboxed automatic features
			}
		}
	}
	c.setRefresh(attr(n, "content"))
}

func (c *Context) setRefresh(value string) {
	if value == "" || c.refresh != nil || !c.fullyActive() {
		return
	}
	delay, target, ok := parseRefresh(value)
	if !ok {
		return
	}
	u := c.url
	if target != "" {
		w := c.parseURLW(target)
		if w == nil {
			return
		}
		u = w.toNetURL()
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return
	}
	c.refresh = &documentRefresh{url: u, delay: delay}
	if c.readyState == "complete" {
		c.startRefresh()
	}
}

// Use the document's timer queue even for zero delay, so the load task
// finishes first and replacing the document cancels the redirect.
func (c *Context) startRefresh() {
	r := c.refresh
	if r == nil || r.timer != 0 || !c.fullyActive() {
		return
	}
	r.timer = c.addTimer(newFn(c.realm, "", func(*js.Call) (js.Value, error) {
		if c.fullyActive() {
			c.requestNavigation(&navRequest{url: r.url, replace: true, histIndex: -1,
				initiator: c, referrer: c.navigationReferrer(nil)})
		}
		return js.Undefined, nil
	}), r.delay, false, nil)
}

// parseRefresh implements HTML's shared declarative refresh syntax. A
// delay alone reloads the document. Fractions are ignored.
func parseRefresh(s string) (time.Duration, string, bool) {
	const space = " \t\n\r\f"
	s = strings.TrimLeft(s, space)
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 && !strings.HasPrefix(s, ".") {
		return 0, "", false
	}
	seconds, err := strconv.ParseUint("0"+s[:i], 10, 32)
	if err != nil {
		return 0, "", false
	}
	s = strings.TrimLeft(s[i:], ".0123456789")
	if s != "" && !strings.ContainsRune(space+";,", rune(s[0])) {
		return 0, "", false
	}
	s = strings.TrimLeft(s, space)
	if len(s) > 0 && (s[0] == ';' || s[0] == ',') {
		s = strings.TrimLeft(s[1:], space)
	}
	if k, v, found := strings.Cut(s, "="); found && strings.EqualFold(strings.TrimRight(k, space), "url") {
		s = strings.TrimLeft(v, space)
	}
	if len(s) > 0 && (s[0] == '"' || s[0] == '\'') {
		s, _, _ = strings.Cut(s[1:], s[:1])
	}
	return time.Duration(seconds) * time.Second, s, true
}
