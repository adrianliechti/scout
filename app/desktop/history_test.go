package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestHistory records visits, lists them as the History page does (days,
// then a day's pages), removes them, and finds them again in the History
// file.
func TestHistory(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.Local)
	h := openHistory(dir)
	h.now = func() time.Time { return now }
	visit := func(url, title string, ago time.Duration) int64 {
		now = time.Date(2026, 12, 20, 15, 0, 0, 0, time.Local).Add(-ago)
		return h.Visit(url, title)
	}
	visit("https://old.example/", "Old", 100*24*time.Hour) // (past historyAge: dropped on reopening)
	visit("https://a.example/", "A", 26*time.Hour)         // yesterday
	visit("https://b.example/", "", 3*time.Hour)
	id := visit("https://a.example/", "", 2*time.Hour)
	h.Retitle(id, "A again")
	docs := visit("https://c.example/doc", "Docs about Go", time.Hour)
	visit("https://a.example/", "A", 0)

	days := func(h *history, q string) string {
		var out []string
		for _, d := range h.days(q) {
			out = append(out, fmt.Sprintf("%s %d", d.Day, d.Count))
		}
		return strings.Join(out, ", ")
	}
	pages := func(h *history, day, q string) string {
		list, ok := h.pages(day, q)
		if !ok {
			return "bad day"
		}
		var out []string
		for _, p := range list {
			s := strings.TrimPrefix(p.URL, "https://") + " " + p.Title
			if p.Icon != "" {
				s += " [" + p.Icon + "]"
			}
			out = append(out, s)
		}
		return strings.Join(out, ", ")
	}
	// the days, newest first, with the pages of each: a page's last visit
	if got := days(h, ""); got != "2026-12-20 3, 2026-12-19 1, 2026-09-11 1" {
		t.Errorf("days: %s", got)
	}
	if got := pages(h, "2026-12-20", ""); got != "a.example/ A, c.example/doc Docs about Go, b.example/ " {
		t.Errorf("today: %s", got)
	}
	if got := pages(h, "2026-12-19", ""); got != "a.example/ A" {
		t.Errorf("yesterday: %s", got)
	}
	if got := pages(h, "20 December", ""); got != "bad day" {
		t.Errorf("not a day: %s", got)
	}
	if got, list := days(h, "go DOCS"), pages(h, "2026-12-20", "go DOCS"); got != "2026-12-20 1" || list != "c.example/doc Docs about Go" {
		t.Errorf("search: %s | %s", got, list)
	}

	// a favicon, kept for the site of the visit's page
	red := image.NewRGBA(image.Rect(0, 0, 2, 2))
	red.Set(0, 0, color.RGBA{255, 0, 0, 255})
	h.Favicon(docs, red)
	h.Favicon(docs, red) // (the same: not written again)
	h.Favicon(12345, red)
	if got := pages(h, "2026-12-20", "docs"); got != "c.example/doc Docs about Go [https://c.example]" {
		t.Errorf("a page with an icon: %s", got)
	}
	icon := h.icon("https://c.example")
	if img, _, err := image.Decode(bytes.NewReader(icon)); err != nil || img.At(0, 0) != (color.NRGBA{255, 0, 0, 255}) {
		t.Errorf("the icon: %v", err)
	}

	// reopened: the old visit expired, the rest, the title and the icon stay
	h.close()
	h = openHistory(dir)
	if got := days(h, ""); got != "2026-12-20 3, 2026-12-19 1" {
		t.Errorf("reopened: %s", got)
	}
	if !bytes.Equal(h.icon("https://c.example"), icon) {
		t.Error("the icon was not kept")
	}
	// a search finds a visit by the title it had
	if got := pages(h, "2026-12-20", "again"); got != "a.example/ A again" {
		t.Errorf("search by an older title: %s", got)
	}
	// removing a page removes its visits that day only; a day, all of it
	h.remove([]pageDay{{"https://a.example/", "2026-12-20"}}, nil)
	if got, list := days(h, ""), pages(h, "2026-12-20", ""); got != "2026-12-20 2, 2026-12-19 1" || !strings.HasPrefix(list, "c.example") {
		t.Errorf("a page removed: %s | %s", got, list)
	}
	h.remove(nil, []string{"2026-12-19"})
	if got := days(h, ""); got != "2026-12-20 2" {
		t.Errorf("a day removed: %s", got)
	}
	h.close()
	h = openHistory(dir)
	if got := days(h, ""); got != "2026-12-20 2" {
		t.Errorf("removed, reopened: %s", got)
	}
	// rewritten, the History file keeps the icons of the sites visited only
	h.remove([]pageDay{{"https://c.example/doc", "2026-12-20"}}, nil)
	h.mu.Lock()
	h.rewrite()
	h.mu.Unlock()
	if h.icon("https://c.example") != nil {
		t.Error("the icon of a site no longer visited was kept")
	}

	h.clear()
	h.Visit("https://d.example/", "D")
	h.close()
	h = openHistory(dir)
	defer h.close()
	if got := days(h, ""); !strings.HasSuffix(got, " 1") || strings.Contains(got, ",") {
		t.Errorf("cleared: %s", got)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "History")); strings.Count(string(data), "\n") != 1 {
		t.Errorf("the History file was not rewritten:\n%s", data)
	}
}

// The History page's requests: days, pages and icons; removals and
// clearing only as the page's scripts send them.
func TestHistoryRequests(t *testing.T) {
	h := openHistory("")
	id := h.Visit("https://a.example/", "A <b>")
	day := dayOf(time.Now())
	mux := http.NewServeMux()
	h.handle(mux)
	do := func(method, path, typ, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if typ != "" {
			r.Header.Set("Content-Type", typ)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	if w := do("GET", "/history/days?q=a", "", ""); w.Code != 200 || w.Body.String() != `{"days":[{"day":"`+day+`","count":1}]}`+"\n" {
		t.Errorf("days: %d %s", w.Code, w.Body)
	}
	if w := do("GET", "/history/pages?day="+day, "", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"title":"A \u003cb\u003e"`) || strings.Contains(w.Body.String(), `"icon"`) {
		t.Errorf("pages: %d %s", w.Code, w.Body)
	}
	if w := do("GET", "/history/pages?day=today", "", ""); w.Code != http.StatusBadRequest {
		t.Errorf("pages of no day: %d", w.Code)
	}
	if w := do("GET", "/history/icon?site=https://a.example", "", ""); w.Code != http.StatusNotFound {
		t.Errorf("no icon: %d", w.Code)
	}
	h.Favicon(id, image.NewRGBA(image.Rect(0, 0, 1, 1)))
	if w := do("GET", "/history/pages?day="+day, "", ""); !strings.Contains(w.Body.String(), `"icon":"https://a.example"`) {
		t.Errorf("pages with an icon: %s", w.Body)
	}
	if w := do("GET", "/history/icon?site=https://a.example", "", ""); w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || !bytes.HasPrefix(w.Body.Bytes(), []byte("\x89PNG")) {
		t.Errorf("icon: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if w := do("POST", "/history/clear", "application/x-www-form-urlencoded", ""); w.Code != http.StatusBadRequest {
		t.Errorf("a form cleared the history: %d", w.Code)
	}
	if w := do("POST", "/history/remove", "text/plain", `{"days":["`+day+`"]}`); w.Code != http.StatusBadRequest {
		t.Errorf("a form removed visits: %d", w.Code)
	}
	body := `{"pages":[{"url":"https://a.example/","day":"` + day + `"}]}`
	if w := do("POST", "/history/remove", "application/json", body); w.Code != http.StatusNoContent {
		t.Errorf("remove: %d", w.Code)
	}
	if w := do("GET", "/history/days", "", ""); w.Body.String() != `{"days":[]}`+"\n" {
		t.Errorf("after removing: %s", w.Body)
	}
}

func TestHistorySuggestions(t *testing.T) {
	h := openHistory("")
	now := time.Now()
	h.now = func() time.Time { return now.Add(-historyAge - time.Hour) }
	h.Visit("https://example.org/expired", "Expired")
	h.now = func() time.Time { return now }
	h.Visit("https://example.org/doc", "Old")
	id := h.Visit("https://example.org/doc", "")
	h.Retitle(id, "Guide")
	h.Favicon(id, image.NewRGBA(image.Rect(0, 0, 1, 1)))
	if got := h.suggest(2, "example"); len(got.Pages) != 1 || got.Pages[0].Title != "Guide" ||
		got.Pages[0].Icon != "/history/icon?site=https%3A%2F%2Fexample.org" {
		t.Fatalf("suggestions: %+v", got)
	}
	h.remove([]pageDay{{"https://example.org/doc", dayOf(now)}}, nil)
	if got := h.suggest(3, ""); len(got.Pages) != 0 {
		t.Errorf("suggestions after removal: %+v", got)
	}
	h.Visit("https://example.org/new", "New")
	h.clear()
	if got := h.suggest(4, "new"); len(got.Pages) != 0 {
		t.Errorf("suggestions after clearing: %+v", got)
	}
}

func TestHistoryRetention(t *testing.T) {
	dir := t.TempDir()
	h := openHistoryWithAge(dir, 0)
	h.now = func() time.Time { return time.Now().Add(-400 * 24 * time.Hour) }
	h.Visit("https://old.example/", "old")
	h.now = time.Now
	h.Visit("https://recent.example/", "recent")
	h.close()
	h = openHistoryWithAge(dir, 0)
	if len(h.visits) != 2 {
		t.Fatalf("manual retention lost a visit: %v", h.visits)
	}
	h.setAge(24 * time.Hour)
	if len(h.visits) != 1 || h.visits[0].Title != "recent" {
		t.Errorf("new retention did not apply immediately: %v", h.visits)
	}
	h.close()
	h = openHistoryWithAge(dir, 0)
	defer h.close()
	if len(h.visits) != 1 || h.visits[0].Title != "recent" {
		t.Errorf("expired visit reappeared after restart: %v", h.visits)
	}
}
