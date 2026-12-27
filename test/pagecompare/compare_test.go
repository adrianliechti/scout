package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWaitForFonts(t *testing.T) {
	calls := 0
	err := waitForFonts(t.Context(), time.Second, func(string) (string, error) {
		calls++
		if calls == 1 {
			return "loading", nil
		}
		return "loaded", nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("font status checked %d times, error %v", calls, err)
	}
	err = waitForFonts(t.Context(), 0, func(string) (string, error) { return "loading", nil })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("font timeout: %v", err)
	}
}

func TestGroupDifferences(t *testing.T) {
	a := elem{Path: "0", Tag: "main", View: true, Lines: 1, Rect: [4]float64{0, 20, 100, 50}}
	b := a
	b.Lines, b.Rect[1] = 2, 40
	child := func(y float64) elem {
		return elem{Path: "0/0", Tag: "input", View: true, Rect: [4]float64{0, y, 100, 20}}
	}
	// A parent's displacement alone shouldn't also count on its children.
	ds, mismatch, missing := diffBoxes([]elem{a, child(30)}, []elem{b, child(50)}, 2)
	if len(ds) != 1 || mismatch != 0 || missing != 0 {
		t.Fatalf("%v, %d, %d", ds, mismatch, missing)
	}
	r := pageResult{Page: "one"}
	r.classify(ds)
	if r.Visible != 1 || r.Wraps != 1 {
		t.Fatalf("summary: %+v", r)
	}
	h := pageResult{Page: "two"}
	a.Hidden, b.Hidden = true, true
	h.classify([]boxDiff{{e: a, c: b}})
	groups := rankedGroups([]pageResult{r, r, h})
	if len(groups) != 2 || groups[0].name != "Text wrapping" || len(groups[0].visible) != 1 ||
		groups[0].boxes != 2 || groups[1].name != "Hidden content" || h.Visible != 0 {
		t.Fatalf("incorrect ranking: %+v", groups)
	}
}

func TestReportAndResume(t *testing.T) {
	o := options{w: 1280, h: 850, snapshot: true, archive: "abc", jsonOut: filepath.Join(t.TempDir(), "runs")}
	before := o.result("one")
	before.Visible, before.Snapshot = 3, "original"
	after := before
	after.Visible = 1
	var buf bytes.Buffer
	reportDelta(&buf, []pageResult{after}, []pageResult{before})
	if !strings.Contains(buf.String(), "-2 in view") {
		t.Fatal(buf.String())
	}
	var saved bytes.Buffer
	enc := json.NewEncoder(&saved)
	if err := enc.Encode(before); err != nil {
		t.Fatal(err)
	}
	bad := o.result("failed")
	bad.Error = "navigation"
	if err := enc.Encode(bad); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(o.jsonOut, saved.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	pages := pageList([]string{"one", "failed"}, "")
	if got := skipDone(pages, o); len(got) != 1 || got[0].page != "failed" {
		t.Fatalf("resume: %+v", got)
	}
	for _, change := range []func(*options){
		func(o *options) { o.w = 390 },
		func(o *options) { o.archive = "def" },
		func(o *options) { o.delay.Font = time.Second },
		func(o *options) { o.systemFonts = true },
		func(o *options) { o.snapshot = false },
		nil,
	} {
		opt := o
		if change != nil {
			change(&opt)
			if got := skipDone(pages, opt); len(got) != 2 {
				t.Fatalf("skipped a different configuration: %+v", opt)
			}
		}
		after = opt.result("one")
		after.Snapshot = before.Snapshot
		if change == nil {
			after.Snapshot = "updated"
		}
		buf.Reset()
		reportDelta(&buf, []pageResult{after}, []pageResult{before})
		if !strings.Contains(buf.String(), "No matching input") {
			t.Fatal(buf.String())
		}
	}
}

func TestResumeChecksSavedHTML(t *testing.T) {
	dir := t.TempDir()
	o := options{w: 400, h: 300, snapshot: true, from: dir, freeze: true, jsonOut: filepath.Join(dir, "runs")}
	const html = "<html><head></head><body>One</body></html>"
	r := o.result("example")
	r.Name = "example"
	r.Snapshot = snapshotID(freezeHTML(html))
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(o.jsonOut, data, 0600); err != nil {
		t.Fatal(err)
	}
	pages := pageList([]string{r.Page}, "")
	for _, want := range []int{0, 1} {
		if err := os.WriteFile(filepath.Join(dir, "example-snapshot.html"), []byte(html+strings.Repeat(" ", want)), 0600); err != nil {
			t.Fatal(err)
		}
		if got := skipDone(pages, o); len(got) != want {
			t.Errorf("remaining pages = %d, want %d", len(got), want)
		}
	}
}

func TestSnapshotOriginAndDoctype(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		io.WriteString(w, `<!DOCTYPE html PUBLIC "-//W3C//DTD HTML 4.01 Transitional//EN" "http://www.w3.org/TR/html4/loose.dtd"><base href="/assets/"><body><img src="data:,"><script>document.body.id="ran"</script>`)
	}))
	defer srv.Close()
	s, err := snapshot(t.Context(), options{w: 400, h: 300, timeout: 5 * time.Second}, srv.URL+"/index")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"PUBLIC", "Transitional//EN", "loose.dtd", srv.URL + "/assets/", `id="ran"`} {
		if !strings.Contains(s.html, want) {
			t.Errorf("missing %s in %s", want, s.html)
		}
	}
	if strings.Contains(s.html, "<script") || freezeHTML(freezeHTML(s.html)) != freezeHTML(s.html) {
		t.Fatalf("non-static snapshot: %s", s.html)
	}
}

// Opt in with CHROME_BIN. The origin is shut down before both forms of
// replay, including the comparison with scripts enabled.
func TestRecordedComparison(t *testing.T) {
	if os.Getenv("CHROME_BIN") == "" {
		t.Skip("set CHROME_BIN for two-browser replay")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/style" {
			w.Header().Set("Content-Type", "text/css")
			io.WriteString(w, "body { margin:0 } h1{margin:0; height:42px; width:170px}")
			return
		}
		io.WriteString(w, `<!DOCTYPE html><link rel=stylesheet href=/style><h1>Page</h1><script>document.body.append(document.createElement('hr'))</script>`)
	}))
	defer srv.Close()
	pages := pageList([]string{srv.URL + "/?id=1"}, "")
	o := options{w: 400, h: 300, timeout: 15 * time.Second, wait: 300 * time.Millisecond, tol: 2, pixTol: 24,
		quiet: true, recording: t.TempDir(), snapshot: true, record: true, freeze: true}
	runOne := func() pageResult {
		t.Helper()
		o.out = t.TempDir()
		o.jsonOut = filepath.Join(o.out, "result")
		if err := run(t.Context(), o, pages); err != nil {
			t.Fatal(err)
		}
		result, err := readPages(o.jsonOut)
		if err != nil || len(result) != 1 {
			t.Fatalf("%v: %v", result, err)
		}
		r := result[0]
		if r.ScoutElems < 3 || r.Mismatched+r.Missing+r.Visible != 0 {
			t.Fatalf("bad comparison: %+v", r)
		}
		return r
	}
	first := runOne()
	srv.Close()
	o.record, o.from = false, o.out
	if second := runOne(); first.Snapshot == "" || second.Snapshot != first.Snapshot {
		t.Fatal("snapshot changed on replay")
	}
	o.from, o.snapshot, o.shifts = "", false, true
	load := runOne()
	if load.ScoutLoad == nil || load.ChromeLoad == nil || load.ScoutLoad.Pairs == 0 || load.ChromeLoad.Pairs == 0 {
		t.Fatal("missing loading samples")
	}
}

func TestDashboard(t *testing.T) {
	dir, base := t.TempDir(), t.TempDir()
	for _, d := range []string{dir, base} {
		for _, mode := range []string{"static", "load"} {
			r := pageResult{Page: "https://example.org/", Name: "example.org", Viewport: "400x300",
				Diffs: []diffJSON{{Sel: "</script><img src=x>"}}, ScoutErrors: []string{"do not embed this message"}}
			b, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(d, mode+".jsonl"), b, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	var out bytes.Buffer
	if err := dashboard(&out, dir, base); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, `"Before":{"Pixels":`) || strings.Count(html, "</script>") != 1 ||
		strings.Contains(html, "do not embed this message") || strings.Contains(html, "<img src=x>") {
		t.Fatal("dashboard missing the baseline or embedding unescaped page content")
	}
}

func TestFirstFrames(t *testing.T) {
	dir := t.TempDir()
	const size = "390x844"
	folder := filepath.Join(dir, size, "late-font", "load-123")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"01-00200ms.png", "readme.txt", "00-00100ms.png"} {
		if err := os.WriteFile(filepath.Join(folder, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(dir, size, "late-font.jsonl")
	if err := os.WriteFile(file, []byte(`{"url":"https://example.org","frames":"/old/location/load-123","misses":2,"shifts":[{"name":"load","pairs":8}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := firstFrames(dir, size, true)
	if err != nil || len(got) != 1 {
		t.Fatalf("late font sequence: %v, %v", got, err)
	}
	n := got[0]
	if !n.LateFont || n.Misses != 2 || len(n.Phases) != 1 || n.Phases[0].Pairs != 8 ||
		len(n.Shots) != 2 || n.Shots[0] != "390x844/late-font/load-123/00-00100ms.png" {
		t.Fatalf("unexpected sequence: %+v", n)
	}
	if normal, err := firstFrames(dir, size, false); err != nil || len(normal) != 0 {
		t.Fatalf("unexpected normal navigation: %v, %v", normal, err)
	}
}
