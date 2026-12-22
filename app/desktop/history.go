package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/internal/engine"
)

// history is the browsing history: the pages the tabs of the profile's
// windows visited (private windows' are not recorded), as Chrome keeps
// it. Each committed top-level navigation to a web page or a file is a
// visit, whose title is its document's (see engine.Recorder). Visits are
// kept for the selected period. History keeps the favicons of the sites visited
// too, as Safari does, to show them beside the pages.
//
// The History file of the profile keeps them, one JSON record a line,
// appended as they happen: a visit, a visit's new title, a site's
// favicon, visits removed, or all cleared. It is rewritten with just the
// visits and the icons of their sites when it opens and holds far more
// lines than those. Without a profile, the history lasts as long as the
// app.
type history struct {
	path string // "" without a profile

	mu     sync.Mutex
	visits []visit // by ID, which grows with time
	next   int64
	icons  map[string][]byte // PNG favicons by site (siteOf)
	file   *os.File          // appended to (nil: none, or after an error)
	lines  int               // in the file
	now    func() time.Time
	age    time.Duration // zero keeps visits until manually cleared
}

// visit is a visit to a page.
type visit struct {
	ID    int64     `json:"id"`
	URL   string    `json:"url"`
	Title string    `json:"title,omitempty"`
	Time  time.Time `json:"time"`
}

// historyRecord is a line of the History file: a visit (URL set), a
// visit's title (ID and Title), a site's favicon (Site and Icon), visits
// removed (Remove) or all cleared.
type historyRecord struct {
	ID     int64     `json:"id,omitempty"`
	URL    string    `json:"url,omitempty"`
	Title  string    `json:"title,omitempty"`
	Time   time.Time `json:"time,omitzero"`
	Site   string    `json:"site,omitempty"`
	Icon   []byte    `json:"icon,omitempty"`
	Remove []int64   `json:"remove,omitempty"`
	Clear  bool      `json:"clear,omitempty"`
}

// historyAge is how long visits are kept, as in Chrome.
const historyAge = 90 * 24 * time.Hour

// maxFavicon is the most bytes of PNG History keeps for a favicon: a
// 32x32 icon takes a few KB.
const maxFavicon = 16 << 10

// openHistory reads the History file of the profile in dir ("": none).
func openHistory(dir string) *history {
	return openHistoryWithAge(dir, historyAge)
}

func openHistoryWithAge(dir string, age time.Duration) *history {
	h := &history{now: time.Now, icons: map[string][]byte{}, age: age}
	if dir == "" {
		return h
	}
	h.path = filepath.Join(dir, "History")
	h.load()
	return h
}

// load replays the History file, then rewrites it if most of its lines
// are of no use any more, and opens it to append to.
func (h *history) load() {
	f, err := os.Open(h.path)
	if err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var r historyRecord
			if json.Unmarshal(sc.Bytes(), &r) == nil {
				h.apply(r)
			}
			h.lines++
		}
		f.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		log.Printf("history: %v", err)
		return // (rather than replace what it could not read)
	}
	n := len(h.visits)
	h.expire()
	if n != len(h.visits) || h.lines > 2*(len(h.visits)+len(h.icons))+1000 || h.lines > 0 && len(h.visits) == 0 {
		h.rewrite()
	}
	if h.file == nil {
		h.file, err = os.OpenFile(h.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err != nil {
			log.Printf("history: %v", err)
		}
	}
}

// apply applies a record of the History file.
func (h *history) apply(r historyRecord) {
	switch {
	case r.Clear:
		h.visits = nil
		clear(h.icons)
	case r.Site != "":
		h.icons[r.Site] = r.Icon
	case len(r.Remove) > 0:
		h.drop(func(v visit) bool { return slices.Contains(r.Remove, v.ID) })
	case r.URL != "":
		if r.ID <= h.next {
			return // (out of order: damaged)
		}
		h.visits = append(h.visits, visit{ID: r.ID, URL: r.URL, Title: r.Title, Time: r.Time})
		h.next = r.ID
	case r.ID != 0:
		if i := h.index(r.ID); i >= 0 {
			h.visits[i].Title = r.Title
		}
	}
}

func (h *history) setAge(age time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.age = age
	n := len(h.visits)
	h.expire()
	if len(h.visits) != n && h.file != nil {
		h.rewrite()
	}
}

// expire drops visits older than the selected period.
func (h *history) expire() {
	if h.age == 0 {
		return
	}
	old := h.now().Add(-h.age)
	i, _ := slices.BinarySearchFunc(h.visits, old, func(v visit, t time.Time) int { return v.Time.Compare(t) })
	if i > 0 {
		h.visits = slices.Delete(h.visits, 0, i)
	}
}

// rewrite replaces the History file with one that holds just the visits,
// and the favicons of their sites (the others are dropped).
func (h *history) rewrite() {
	if h.file != nil {
		h.file.Close()
		h.file = nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(h.path), ".History-*")
	if err != nil {
		log.Printf("history: %v", err)
		return
	}
	w := bufio.NewWriter(tmp)
	enc := json.NewEncoder(w)
	sites := map[string]bool{}
	for _, v := range h.visits {
		_ = enc.Encode(historyRecord{ID: v.ID, URL: v.URL, Title: v.Title, Time: v.Time})
		sites[siteOf(v.URL)] = true
	}
	for _, site := range slices.Sorted(maps.Keys(h.icons)) {
		if !sites[site] {
			delete(h.icons, site)
			continue
		}
		_ = enc.Encode(historyRecord{Site: site, Icon: h.icons[site]})
	}
	err = w.Flush()
	if err == nil {
		err = tmp.Close()
	} else {
		tmp.Close()
	}
	if err == nil {
		err = os.Rename(tmp.Name(), h.path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		log.Printf("history: %v", err)
		return
	}
	h.lines = len(h.visits) + len(h.icons)
	h.file, err = os.OpenFile(h.path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		log.Printf("history: %v", err)
	}
}

// write appends a record to the History file.
func (h *history) write(r historyRecord) {
	if h.file == nil {
		return
	}
	line, _ := json.Marshal(r)
	if _, err := h.file.Write(append(line, '\n')); err != nil {
		log.Printf("history: %v", err)
		h.file.Close()
		h.file = nil
		return
	}
	h.lines++
}

func (h *history) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.file != nil {
		h.file.Close()
		h.file = nil
	}
}

func (h *history) index(id int64) int {
	i, ok := slices.BinarySearchFunc(h.visits, id, func(v visit, id int64) int { return int(v.ID - id) })
	if !ok {
		return -1
	}
	return i
}

func (h *history) drop(gone func(visit) bool) []int64 {
	var ids []int64
	h.visits = slices.DeleteFunc(h.visits, func(v visit) bool {
		if gone(v) {
			ids = append(ids, v.ID)
			return true
		}
		return false
	})
	return ids
}

// Visit records a visit to url (engine.Recorder).
func (h *history) Visit(url, title string) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.next++
	v := visit{ID: h.next, URL: url, Title: title, Time: h.now()}
	h.visits = append(h.visits, v)
	h.write(historyRecord{ID: v.ID, URL: v.URL, Title: v.Title, Time: v.Time})
	return v.ID
}

// Retitle gives a visit its document's new title (engine.Recorder).
func (h *history) Retitle(id int64, title string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if i := h.index(id); i >= 0 && h.visits[i].Title != title {
		h.visits[i].Title = title
		h.write(historyRecord{ID: id, Title: title})
	}
}

// Favicon keeps the favicon of a visit's page as its site's
// (engine.Recorder).
func (h *history) Favicon(id int64, icon *image.RGBA) {
	var buf bytes.Buffer
	if png.Encode(&buf, icon) != nil || buf.Len() > maxFavicon {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	i := h.index(id)
	if i < 0 {
		return
	}
	site := siteOf(h.visits[i].URL)
	if site == "" || bytes.Equal(h.icons[site], buf.Bytes()) {
		return
	}
	h.icons[site] = buf.Bytes()
	h.write(historyRecord{Site: site, Icon: buf.Bytes()})
}

// icon is the favicon of a site as PNG (nil: none).
func (h *history) icon(site string) []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.icons[site]
}

// siteOf is the site whose favicon History shows for a page: its origin,
// or "" for a page without a host (a file).
func siteOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + strings.ToLower(u.Host)
}

// historyDay is a day the History page lists: its date in local time, and
// how many pages it lists for it (see pages).
type historyDay struct {
	Day   string `json:"day"` // YYYY-MM-DD
	Count int    `json:"count"`
}

// historyPage is a page the History page lists: its last visit of a day,
// and the site of its favicon ("": History has none).
type historyPage struct {
	URL   string    `json:"url"`
	Title string    `json:"title,omitempty"`
	Time  time.Time `json:"time"`
	Icon  string    `json:"icon,omitempty"`
}

func dayOf(t time.Time) string { return t.Local().Format(time.DateOnly) }

// suggest consults the same visits as the History page, including edits
// made in other windows. Only the returned pages need favicon lookups.
func (h *history) suggest(seq uint64, text string) engine.Suggestions {
	h.mu.Lock()
	defer h.mu.Unlock()
	old := h.now().Add(-h.age)
	out := engine.Suggest(seq, text, func(yield func(engine.Suggestion) bool) {
		for _, v := range slices.Backward(h.visits) {
			if (h.age == 0 || !v.Time.Before(old)) && !yield(engine.Suggestion{URL: v.URL, Title: v.Title}) {
				break
			}
		}
	})
	for i, p := range out.Pages {
		if site := siteOf(p.URL); h.icons[site] != nil {
			out.Pages[i].Icon = "/history/icon?site=" + url.QueryEscape(site)
		}
	}
	return out
}

// days lists the days with visits that match q (see matches), newest
// first, with how many pages each lists.
func (h *history) days(q string) []historyDay {
	words := strings.Fields(strings.ToLower(q))
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []historyDay
	index := map[string]int{}
	seen := map[[2]string]bool{}
	for i := len(h.visits) - 1; i >= 0; i-- {
		v := h.visits[i]
		day := dayOf(v.Time)
		k := [2]string{day, v.URL}
		if seen[k] || !matches(v, words) {
			continue
		}
		seen[k] = true
		j, ok := index[day]
		if !ok {
			j = len(out)
			index[day] = j
			out = append(out, historyDay{Day: day})
		}
		out[j].Count++
	}
	// (in the order of the visits, unless the clock went back)
	slices.SortStableFunc(out, func(a, b historyDay) int { return strings.Compare(b.Day, a.Day) })
	return out
}

// pages lists the pages visited on day (YYYY-MM-DD, local time) that
// match q, each by its last such visit that day, newest first, as Safari
// and Chrome list them. ok is false if day is no date.
func (h *history) pages(day, q string) (out []historyPage, ok bool) {
	start, err := time.ParseInLocation(time.DateOnly, day, time.Local)
	if err != nil {
		return nil, false
	}
	end := start.AddDate(0, 0, 1)
	words := strings.Fields(strings.ToLower(q))
	h.mu.Lock()
	defer h.mu.Unlock()
	out = []historyPage{}
	seen := map[string]bool{}
	for i := len(h.visits) - 1; i >= 0; i-- {
		v := h.visits[i]
		if v.Time.Before(start) || !v.Time.Before(end) || seen[v.URL] || !matches(v, words) {
			continue
		}
		seen[v.URL] = true
		p := historyPage{URL: v.URL, Title: v.Title, Time: v.Time}
		if site := siteOf(v.URL); h.icons[site] != nil {
			p.Icon = site
		}
		out = append(out, p)
	}
	return out, true
}

// matches reports whether the title or URL of v holds every word (case
// ignored).
func matches(v visit, words []string) bool {
	if len(words) == 0 {
		return true
	}
	text := strings.ToLower(v.Title + "\n" + v.URL)
	for _, w := range words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

// pageDay is a page on a day (YYYY-MM-DD, local time).
type pageDay struct {
	URL string `json:"url"`
	Day string `json:"day"`
}

// remove removes the visits to the pages on their days, as Safari's and
// Chrome's History do, and every visit on the days.
func (h *history) remove(pages []pageDay, days []string) {
	gone := map[pageDay]bool{}
	for _, p := range pages {
		gone[p] = true
	}
	whole := map[string]bool{}
	for _, d := range days {
		whole[d] = true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := h.drop(func(v visit) bool {
		day := dayOf(v.Time)
		return whole[day] || gone[pageDay{v.URL, day}]
	})
	if len(ids) > 0 {
		h.write(historyRecord{Remove: ids})
	}
}

// clear removes every visit, and the favicons.
func (h *history) clear() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.visits = nil
	clear(h.icons)
	if h.path != "" {
		h.rewrite()
	}
}

// handle serves the History page's requests, on the web view's
// authenticated listener:
//
//	GET /history/days?q=words             the days with pages, newest first
//	GET /history/pages?day=date&q=words   the pages of a day, newest first
//	GET /history/icon?site=origin         a site's favicon
//	POST /history/remove                  removes {"pages": [{"url", "day"}], "days": [date]}
//	POST /history/clear                   removes them all
func (h *history) handle(mux *http.ServeMux) {
	reply := func(w http.ResponseWriter, v any) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /history/days", func(w http.ResponseWriter, r *http.Request) {
		days := h.days(r.URL.Query().Get("q"))
		if days == nil {
			days = []historyDay{}
		}
		reply(w, struct {
			Days []historyDay `json:"days"`
		}{days})
	})
	mux.HandleFunc("GET /history/pages", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		pages, ok := h.pages(q.Get("day"), q.Get("q"))
		if !ok {
			http.Error(w, "bad day", http.StatusBadRequest)
			return
		}
		reply(w, struct {
			Pages []historyPage `json:"pages"`
		}{pages})
	})
	mux.HandleFunc("GET /history/icon", func(w http.ResponseWriter, r *http.Request) {
		icon := h.icon(r.URL.Query().Get("site"))
		if icon == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "private, max-age=300")
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(icon)
	})
	mux.HandleFunc("POST /history/remove", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Pages []pageDay `json:"pages"`
			Days  []string  `json:"days"`
		}
		if !jsonRequest(r) || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req) != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		h.remove(req.Pages, req.Days)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /history/clear", func(w http.ResponseWriter, r *http.Request) {
		if !jsonRequest(r) {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		h.clear()
		w.WriteHeader(http.StatusNoContent)
	})
}

// jsonRequest reports whether r is a request of the History page's
// scripts, which a form cannot send.
func jsonRequest(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")
}
