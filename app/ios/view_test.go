package main

import (
	"fmt"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/adrianliechti/scout/internal/engine"
)

type snapshot struct {
	size  image.Point
	pixel color.RGBA
}

type testScreen struct {
	frames    chan snapshot
	locations chan engine.Location
	fields    chan string
}

func (s *testScreen) draw(img *image.RGBA) {
	select {
	case s.frames <- snapshot{img.Rect.Size(), img.RGBAAt(img.Rect.Dx()-20, 4)}:
	default:
	}
}
func (s *testScreen) locate(l engine.Location) { s.locations <- l }
func (s *testScreen) keyboard(kind string)     { s.fields <- kind }

func waitFor[T any](t *testing.T, ch <-chan T, match func(T) bool) T {
	t.Helper()
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	var last T
	for {
		select {
		case last = <-ch:
			if match(last) {
				return last
			}
		case <-timeout.C:
			t.Fatalf("timed out, last update: %+v", last)
		}
	}
}

// Drive the same single tab and input path as the UIKit app without a
// simulator, an Apple account, or an external website.
func TestBrowse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, `<!doctype html><title>Fields</title>
			<style>body{margin:0;background:#123456} input,label,textarea{display:block;box-sizing:border-box;margin:0;height:50px;width:250px}</style>
			<form action="/submit"><input type="search" name="q" aria-label="Query"></form>
			<input id="pin" type="password">
			<input readonly>
			<textarea></textarea>
			<label for="pin">Focus password</label>
			<input inputmode="none">`)
		case "/submit":
			fmt.Fprintf(w, "<title>Submitted</title><h1>%s</h1>", r.URL.Query().Get("q"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s := &testScreen{make(chan snapshot, 64), make(chan engine.Location, 64), make(chan string, 8)}
	v := new(view)
	v.open(s, 390, 660, 2, false, false)
	defer v.close()
	loaded := func(title string) engine.Location {
		t.Helper()
		return waitFor(t, s.locations, func(l engine.Location) bool { return !l.Loading && l.Title == title })
	}
	if start := loaded("Scout"); start.URL != "" {
		t.Fatal("unexpected start URL")
	}
	waitFor(t, s.frames, func(f snapshot) bool { return f.size == image.Pt(780, 1320) })
	v.input("navigate", server.URL+"/")
	loaded("Fields")
	waitFor(t, s.frames, func(f snapshot) bool { return f.pixel == (color.RGBA{0x12, 0x34, 0x56, 255}) })
	for _, field := range []struct {
		y    float64
		want string
	}{
		{75, "password"}, {125, ""}, {175, "textarea"}, {225, "password"}, {275, ""}, {25, "search"},
	} {
		v.tab.Tap(30, field.y, v.keyboard)
		got := waitFor(t, s.fields, func(string) bool { return true })
		if got != field.want {
			t.Fatalf("tap at y=%v: field %q, want %q", field.y, got, field.want)
		}
	}
	v.input("insert", "scoutπx")
	v.input("delete", "")
	v.input("enter", "")
	if l := loaded("Submitted"); l.URL != server.URL+"/submit?q=scout%CF%80" || !l.CanGoBack {
		t.Fatalf("submission: %+v", l)
	}
	v.input("back", "")
	if l := loaded("Fields"); !l.CanGoForward {
		t.Error("forward unavailable after back")
	}
	v.input("forward", "")
	loaded("Submitted")
	v.resize(1024, 720, 1, true)
	waitFor(t, s.frames, func(f snapshot) bool { return f.size == image.Pt(1024, 720) })
	v.input("home", "")
	loaded("Scout")
}

func TestScrolling(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>Scroll</title><style>
			body{margin:0} div{height:600px;background:#123456} div+div{background:#abcdef}
			</style><div></div><div></div>`)
	}))
	defer server.Close()
	s := &testScreen{make(chan snapshot, 64), make(chan engine.Location, 64), make(chan string, 8)}
	v := new(view)
	v.open(s, 390, 480, 2, false, false)
	defer v.close()
	waitFor(t, s.locations, func(l engine.Location) bool { return !l.Loading && l.Title == "Scout" })
	v.input("navigate", server.URL+"/")
	top := func(f snapshot) bool { return f.pixel == (color.RGBA{0x12, 0x34, 0x56, 255}) }
	bottom := func(f snapshot) bool { return f.pixel == (color.RGBA{0xab, 0xcd, 0xef, 255}) }
	waitFor(t, s.frames, top)
	for range 20 {
		v.tab.Wheel(40, 80, 0, 32, true)
	}
	waitFor(t, s.frames, bottom)
	v.tab.Wheel(32, 100, 0, -650, true)
	waitFor(t, s.frames, top)
}
