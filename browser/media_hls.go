package browser

// HTTP Live Streaming is a source of coded frames for the same track
// buffers as Media Source Extensions. The browser owns all requests, the
// playback clock and seeking. Hosts receive ordinary MediaSamples.

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/adrianliechti/scout/internal/codec/hls"
	"github.com/adrianliechti/scout/internal/codec/mp4"
)

const (
	hlsAhead      = 15.0
	hlsMaxSegment = 32 << 20
)

type hlsSource struct {
	res    *mediaResource
	ref    navigationReferrer
	tracks []*hlsRendition // one multiplexed playlist or video and audio
}

// A rendition has at most one read in flight. A seek replaces its reader,
// so an old response cannot append data or change the new parser's state.
type hlsRendition struct {
	sb     *sbObj
	reader *hlsReader
	first  hlsData
	cancel context.CancelFunc
	eof    bool
}

type hlsReader struct {
	url     string
	list    *hls.Playlist
	base    float64 // start of the current playlist on the element's clock
	next    int
	init    hls.Resource
	mp4     *mp4.SegmentParser
	ts      hls.Transport
	offset  float64
	started bool
}

type hlsData struct {
	inits  []*mp4.Init
	frames []mp4.Frame
	offset float64
}

// Open and check the first segment before committing to a <source>. An
// unsupported variant or corrupt playlist can still fall back to another.
func openHLS(res *mediaResource, ref navigationReferrer, plays func(string, string) bool) (*hlsSource, error) {
	u := res.req.url
	if res.size <= 0 || res.size > hls.MaxPlaylist || u.Scheme != "http" && u.Scheme != "https" {
		return nil, errMediaFetch
	}
	h := &hlsSource{res: res, ref: ref}
	b := res.whole
	if res.first != nil {
		b = res.first
		if int64(len(b)) < res.size || int64(len(b)) == mediaFirst {
			// Read a larger playlist in one response. A live playlist
			// may have changed between range requests.
			var err error
			b, u, err = h.fetch(res.ctx, hls.Resource{URL: u.String()}, hls.MaxPlaylist)
			if err != nil {
				return nil, err
			}
		}
	}
	list, err := hls.Parse(u, b)
	if err != nil {
		return nil, err
	}
	if len(list.Segments) != 0 {
		return h, h.add(u.String(), list, plays)
	}
	// Start with the highest bandwidth compatible rendition. Stay on
	// that rendition for the lifetime of this source.
	sort.SliceStable(list.Variants, func(i, j int) bool {
		return list.Variants[i].Bandwidth > list.Variants[j].Bandwidth
	})
	tried := 0
variants:
	for _, v := range list.Variants {
		for cd := range strings.SplitSeq(v.Codecs, ",") {
			if cd = strings.TrimSpace(cd); strings.Contains(cd, ".") && !plays("mp4", cd) {
				continue variants
			}
		}
		if tried >= 8 || res.ctx.Err() != nil {
			break
		}
		tried++
		h.tracks = nil
		if err := h.add(v.URL, nil, plays); err != nil {
			continue
		}
		if audio := list.Audio[v.Audio]; audio != "" && audio != v.URL {
			if err := h.add(audio, nil, plays); err != nil {
				continue
			}
		}
		return h, nil
	}
	return nil, errMediaFetch
}

func (h *hlsSource) add(raw string, list *hls.Playlist, plays func(string, string) bool) error {
	var err error
	if list == nil {
		list, err = h.playlist(h.res.ctx, raw)
		if err != nil {
			return err
		}
	}
	r := &hlsReader{url: raw, list: list}
	if !list.End && len(list.Segments) > 3 {
		r.next = len(list.Segments) - 3
		r.base = -list.Segments[r.next].Start
	}
	data, err := h.read(h.res.ctx, r)
	if err != nil {
		return err
	}
	for _, fr := range data.frames {
		if plays("mp4", fr.Track.Codec) {
			h.tracks = append(h.tracks, &hlsRendition{reader: r, first: data})
			return nil
		}
	}
	return mp4.ErrNoTracks
}

// Read a playlist, map or segment through the document's media request
// policy, including for redirects and cross-origin child playlists.
func (h *hlsSource) fetch(ctx context.Context, f hls.Resource, limit int64) ([]byte, *url.URL, error) {
	u, err := url.Parse(f.URL)
	if err != nil || f.Length > limit {
		return nil, nil, errMediaFetch
	}
	req := h.res.req
	req.url = u
	req.referrer = referrerFor(h.ref.policy, h.ref.source, u)
	req.headers = req.headers.Clone()
	for _, key := range []string{"Sec-Fetch-Mode", "Sec-Fetch-Site", "Sec-Fetch-Dest"} {
		req.headers.Del(key)
	}
	req.onRedirect = nil
	setFetchMetadata(&req, req.headers)
	if f.Length > 0 {
		req.headers.Set("Range", fmt.Sprintf("bytes=%d-%d", f.Offset, f.Offset+f.Length-1))
		limit = f.Length
	}
	ctx, cancel := context.WithTimeout(ctx, h.res.p.resourceTimeout())
	defer cancel()
	resp, err := h.res.p.streamRequest(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusPartialContent:
		start, _, ok := contentRange(resp.Header.Get("Content-Range"))
		if !ok || start != f.Offset {
			return nil, nil, errMediaFetch
		}
	case http.StatusOK:
		// Bound the work when a server ignores Range.
		if f.Offset > hlsMaxSegment {
			return nil, nil, errMediaFetch
		}
		if _, err := io.CopyN(io.Discard, resp.Body, f.Offset); err != nil {
			return nil, nil, err
		}
	default:
		return nil, nil, errMediaFetch
	}
	n := limit + 1
	if f.Length > 0 {
		n = f.Length
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, n))
	if err != nil || int64(len(b)) > limit || f.Length > 0 && int64(len(b)) != f.Length {
		return nil, nil, errMediaFetch
	}
	return b, resp.Request.URL, nil
}

func (h *hlsSource) playlist(ctx context.Context, raw string) (*hls.Playlist, error) {
	b, u, err := h.fetch(ctx, hls.Resource{URL: raw}, hls.MaxPlaylist)
	if err != nil {
		return nil, err
	}
	list, err := hls.Parse(u, b)
	if err != nil || len(list.Segments) == 0 {
		return nil, errMediaFetch
	}
	return list, nil
}

func (h *hlsSource) read(ctx context.Context, r *hlsReader) (out hlsData, err error) {
	if r.next == len(r.list.Segments) {
		return out, errMediaFetch
	}
	seg := r.list.Segments[r.next]
	if seg.Discontinuity || seg.Map != r.init {
		r.mp4, r.ts, r.started = nil, hls.Transport{}, false
	}
	if seg.Map.URL != "" && r.mp4 == nil {
		b, _, err := h.fetch(ctx, seg.Map, hlsMaxSegment)
		if err != nil {
			return out, err
		}
		r.mp4 = new(mp4.SegmentParser)
		out.inits, _, err = r.mp4.Append(b)
		if err != nil || len(out.inits) == 0 {
			return out, errMediaFetch
		}
		r.init = seg.Map
	}
	b, _, err := h.fetch(ctx, seg.Resource, hlsMaxSegment)
	if err != nil {
		return out, err
	}
	if r.mp4 != nil {
		var inits []*mp4.Init
		inits, out.frames, err = r.mp4.Append(b)
		out.inits = append(out.inits, inits...)
	} else {
		var in *mp4.Init
		in, out.frames, err = r.ts.Segment(b)
		if in != nil {
			out.inits = []*mp4.Init{in}
		}
	}
	if err != nil || len(out.frames) == 0 {
		return out, errMediaFetch
	}
	if !r.started {
		// Playlist times refer to presentation, not decode order. Apply
		// one offset per continuity sequence to preserve A/V sync.
		first := math.Inf(1)
		for _, fr := range out.frames {
			first = min(first, float64(fr.PTS)/float64(fr.Track.Timescale))
		}
		r.offset, r.started = r.base+seg.Start-first, true
	}
	out.offset = r.offset
	r.next++
	return out, nil
}

// refresh advances a live playlist by sequence number. Keep the same
// timeline as segments disappear from the beginning of the window.
func (h *hlsSource) refresh(ctx context.Context, r *hlsReader) error {
	old := r.list
	seq := old.Sequence + int64(r.next)
	wait := max(0.5, old.Target)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(wait * float64(time.Second))):
		}
		list, err := h.playlist(ctx, r.url)
		if err != nil {
			return err
		}
		next := max(0, seq-list.Sequence)
		if next < int64(len(list.Segments)) || list.End {
			end := r.base + old.Duration
			r.list, r.next = list, int(min(next, int64(len(list.Segments))))
			r.base = end - list.Duration
			if r.next < len(list.Segments) {
				r.base = end - list.Segments[r.next].Start
			}
			if list.Sequence > seq {
				r.started = false
			}
			return nil
		}
		wait = max(0.5, old.Target/2)
	}
}

func (c *Context) hlsStart(m *mediaState, h *hlsSource, src string) {
	ms := &msObj{c: c, el: m, readyState: "open", file: true, duration: math.NaN(), live: [2]float64{0, -1}}
	m.hls, m.ms, m.res, m.currentSrc = h, ms, h.res, src
	r := h.tracks[0].reader
	duration := r.list.Duration
	if !r.list.End {
		duration = math.Inf(1)
		ms.live = [2]float64{0, r.base + r.list.Duration}
	}
	c.msDurationChange(ms, duration)
	for i, tr := range h.tracks {
		typ := "video/mp4"
		if i > 0 {
			typ = "audio/mp4"
		}
		tr.sb = newSourceBuffer(ms, nil, typ)
		ms.buffers = append(ms.buffers, tr.sb)
		if err := c.hlsAppend(tr, tr.first); err != nil {
			c.hlsFail(m, "decode")
			return
		}
		tr.first = hlsData{}
	}
	c.msChanged(ms)
	if start := m.startAt; start > 0 {
		m.startAt = 0
		c.mediaSeek(m, start)
	}
	c.hlsPump(m)
}

func (c *Context) hlsAppend(tr *hlsRendition, data hlsData) error {
	s := tr.sb
	for _, in := range data.inits {
		if err := c.sbInit(s, in); err != nil {
			return err
		}
	}
	if !s.inited {
		return mp4.ErrNoTracks
	}
	s.offset = data.offset
	s.appends++
	c.sbProcess(s, data.frames)
	return nil
}

func (c *Context) hlsPump(m *mediaState) {
	h := m.hls
	if h == nil || m.ms.readyState != "open" {
		return
	}
	pos := m.position()
	for _, tr := range h.tracks {
		if tr.cancel != nil || tr.eof {
			continue
		}
		r := tr.reader
		if r.next == len(r.list.Segments) && r.list.End {
			tr.eof = true
			continue
		}
		s := tr.sb
		if s.highestEnd() > pos+hlsAhead {
			continue
		}
		if s.size > s.limit/2 {
			c.sbEvict(s, 0)
			if s.size >= s.limit && s.highestEnd() > pos+3 {
				continue
			}
		}
		ctx, cancel := context.WithCancel(h.res.ctx)
		tr.cancel = cancel
		next := *r
		go func() {
			defer cancel()
			var data hlsData
			var err error
			if next.next == len(next.list.Segments) {
				err = h.refresh(ctx, &next)
			}
			if err == nil && next.next < len(next.list.Segments) {
				data, err = h.read(ctx, &next)
			}
			c.post(func() {
				if c.disposed || m.hls != h || tr.reader != r {
					return
				}
				tr.cancel = nil
				if err != nil {
					c.hlsFail(m, "network")
					return
				}
				tr.reader = &next
				if tr == h.tracks[0] && !next.list.End {
					m.ms.live = [2]float64{max(0, next.base), next.base + next.list.Duration}
				}
				if len(data.frames) > 0 {
					if err := c.hlsAppend(tr, data); err != nil {
						c.hlsFail(m, "decode")
						return
					}
					c.msChanged(m.ms)
				}
				c.hlsPump(m)
			})
		}()
	}
	for _, tr := range h.tracks {
		if !tr.eof {
			return
		}
	}
	c.mediaUndelay(m)
	c.msEndOfStream(m.ms, "")
}

func (c *Context) hlsFail(m *mediaState, reason string) {
	m.hls = nil
	m.res.close()
	c.mediaUndelay(m)
	c.msEndOfStream(m.ms, reason)
}

func (c *Context) hlsSeek(m *mediaState, pos float64) {
	ms := m.ms
	ranges := c.msBuffered(ms)
	for i := 0; i+1 < len(ranges); i += 2 {
		if pos >= ranges[i] && pos <= ranges[i+1] {
			return
		}
	}
	c.msReopen(ms)
	for _, tr := range m.hls.tracks {
		if tr.cancel != nil {
			tr.cancel()
			tr.cancel = nil
		}
		old := tr.reader
		segs := old.list.Segments
		// Include the preceding segment for decode preroll and audio
		// packets straddling a video segment boundary.
		i := sort.Search(len(segs), func(i int) bool { return old.base+segs[i].Start > pos })
		tr.reader = &hlsReader{url: old.url, list: old.list, base: old.base, next: max(0, i-2)}
		tr.eof = false
		s := tr.sb
		ms.mu.Lock()
		for _, tb := range s.tracks() {
			// kind and timescale are immutable. The feed reads them even
			// while a seek replaces the buffered frames.
			tb.frames, tb.cache = nil, nil
			tb.maxEnd, tb.maxDur = 0, 0
			tb.lastSet, tb.highestSet = false, false
			tb.dirty, tb.needRAP = true, true
		}
		clear(s.formats)
		s.size, s.groupEnd = 0, 0
		ms.mu.Unlock()
	}
}
