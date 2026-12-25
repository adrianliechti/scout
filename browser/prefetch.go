package browser

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
)

// A prefetch has no consumer in the current document. It can only help
// by warming the ordinary partitioned HTTP cache. Keep these optional
// requests behind load, one at a time, and stop when navigation starts.
const (
	maxPrefetches    = 16
	maxPrefetchBytes = 2 << 20
	prefetchBudget   = 6 << 20 // shared by all the chunks of future routes
	prefetchTimeout  = 4 * time.Second
)

var errPrefetchSize = errors.New("prefetch response too large")

type prefetchQueue struct {
	jobs   []*prefetchJob
	next   int
	cancel context.CancelFunc
	used   int64
}

// The loader counts even partial bodies against the document's budget.
// It hands this back to the page only once the request has ended.
type prefetchTransfer struct {
	cancel      context.CancelFunc
	limit, read int64
}

type prefetchJob struct {
	u      *url.URL
	key    string
	ref    navigationReferrer
	cors   string
	header bool
	links  []prefetchLink
	event  string
}

type prefetchLink struct {
	n     *html.Node
	state *cssLinkState
}

// A removed or retargeted hint must not keep a detached tree alive
// while the page is hidden. Only refund slots for requests still waiting
// to start. An HTTP Link header is independent of the DOM.
func (q *prefetchQueue) forget(ls *cssLinkState) {
	if !strings.HasPrefix(ls.key, "prefetch\x00") {
		return
	}
	for i, job := range q.jobs {
		if job.key != ls.key {
			continue
		}
		job.links = slices.DeleteFunc(job.links, func(l prefetchLink) bool { return l.state == ls })
		if i >= q.next && len(job.links) == 0 && !job.header {
			q.jobs = slices.Delete(q.jobs, i, i+1)
		}
		return
	}
}

func (c *Context) prefetch(n *html.Node, u *url.URL, header bool) bool {
	p := c.page
	if p == nil || p.b.cache == nil || !c.isTopTraversable() || u.User != nil ||
		u.Scheme != "http" && u.Scheme != "https" || sameDocumentURL(c.url, u) ||
		hasAttr(n, "disabled") || !c.cssMediaTextMatches(attr(n, "media")) {
		return false
	}
	// Cache keys exclude fragments. Keep authored referrer and
	// credentials settings distinct even when two URLs compare equal.
	clean := *u
	clean.Fragment, clean.RawFragment = "", ""
	ref, cors := c.navigationReferrer(n), scriptCORS(n)
	if origin := c.origin(); urlOrigin(u) != origin {
		// Route chunks are often on a separate asset host. Only warm
		// explicitly anonymous HTTPS subresources across origins.
		if origin == "null" || c.url.Scheme != "https" || u.Scheme != "https" || cors != "anonymous" {
			return false
		}
		switch strings.ToLower(attr(n, "as")) {
		case "script", "style", "image", "font":
		default:
			return false
		}
	}
	key := "prefetch\x00" + scriptKey(&clean, cors) + "\x00" + ref.policy
	if c.prefetchQueue == nil {
		c.prefetchQueue = &prefetchQueue{}
	}
	if !header {
		if old := c.cssState().links[n]; old != nil {
			if old.key == key {
				return true
			}
			c.cssForgetLink(n)
		}
	}
	q := c.prefetchQueue
	var job *prefetchJob
	for _, j := range q.jobs {
		if j.key == key {
			job = j
			break
		}
	}
	if job == nil {
		if len(q.jobs) >= maxPrefetches {
			return false
		}
		job = &prefetchJob{u: &clean, key: key, ref: ref, cors: cors}
		q.jobs = append(q.jobs, job)
	}
	if header {
		job.header = true
	} else {
		st := c.cssState()
		ls := &cssLinkState{key: key, preload: true}
		st.links[n] = ls
		link := prefetchLink{n, ls}
		if job.event != "" {
			c.prefetchEvent(link, job)
			return true
		}
		job.links = append(job.links, link)
	}
	if c.readyState == "complete" && c.firingLoad == 0 {
		c.startPrefetch()
	}
	return true
}

func (c *Context) prefetchEvent(link prefetchLink, job *prefetchJob) {
	c.cssQueueEvent(link.n, job.event, func() bool { return c.css.links[link.n] == link.state && c.isConnected(link.n) })
}

func (c *Context) stopPrefetch() {
	if q := c.prefetchQueue; q != nil {
		c.prefetchQueue = nil
		if q.cancel != nil {
			q.cancel()
		}
	}
}

func (c *Context) startPrefetch() {
	q, p := c.prefetchQueue, c.page
	if q == nil || q.cancel != nil || c.disposed || p.ctx != c || !p.loaded || p.navigating() || p.hidden.Load() {
		return
	}
	for q.next < len(q.jobs) {
		job := q.jobs[q.next]
		q.next++
		active := job.header
		for _, link := range job.links {
			if c.css.links[link.n] == link.state && c.isConnected(link.n) {
				active = true
				break
			}
		}
		if active && q.used < prefetchBudget {
			c.runPrefetch(q, job)
			return
		}
		job.event = "error"
		if active {
			for _, link := range job.links {
				c.prefetchEvent(link, job)
			}
		}
		job.links = nil
	}
}

func (c *Context) runPrefetch(q *prefetchQueue, job *prefetchJob) {
	p, u := c.page, job.u
	req := resourceRequest{url: u, typ: "Prefetch", loaderID: c.loaderID, client: c,
		initiator: c.siteURL(), dest: "empty", mode: "no-cors", redirect: "error",
		referrer: referrerFor(job.ref.policy, job.ref.source, u),
		headers:  http.Header{"Sec-Purpose": {"prefetch"}, "Priority": {"u=7, i"}, "Accept": {p.profile().navigationAccept()}},
	}
	if job.cors != "" {
		c.corsRequest(&req, job.cors)
		c.elementCORS(&req)
	}
	ctx, cancel := context.WithTimeout(c.resourceContext(), prefetchTimeout)
	q.cancel = cancel
	req.prefetch = &prefetchTransfer{cancel: cancel, limit: min(maxPrefetchBytes, prefetchBudget-q.used)}
	requests := p.requestStarted()
	origin := c.origin()
	go func() {
		success := false
		defer cancel()
		defer c.post(func() {
			defer requests.finished()
			if c.disposed || c.prefetchQueue != q {
				return
			}
			q.cancel = nil
			q.used += req.prefetch.read
			job.event = "error"
			if success {
				job.event = "load"
			}
			for _, n := range job.links {
				c.prefetchEvent(n, job)
			}
			job.links = nil
			c.startPrefetch()
		})
		defer p.b.recoverLoad("prefetch", nil)
		res, err := p.doRequest(ctx, req)
		if err == nil && res.status != 0 {
			_, err = p.elementResponse(res, req.cors, origin)
			success = err == nil
		}
	}()
}
