package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/adrianliechti/scout/internal/settings"
)

func settingsRequest(t *testing.T, h http.Handler, path, body string, want int) string {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "POST"
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, want, w.Body.String())
	}
	return w.Body.String()
}

// Exercise the routes through the window's real mux, with a stand-in for
// the list publisher. Update Now must reach it even with a fresh cache.
func TestUpdateFilterLists(t *testing.T) {
	t.Setenv("SCOUT_PROFILE", t.TempDir())
	cache := t.TempDir()
	t.Setenv("SCOUT_CACHE", cache)
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	var calls int
	http.DefaultTransport = listPublisher(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/fanboy-cookiemonster.txt" {
			t.Errorf("unexpected download %s", r.URL)
		}
		data := "[Adblock Plus 2.0]\n###cookies"
		switch calls {
		case 2:
			data += "\n##.notice"
		case 3:
			return nil, errors.New("offline")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})
	h, shutdown := application("", nil)
	defer shutdown()
	if calls != 0 {
		t.Fatal("downloaded a list before enabling any filters")
	}
	settingsRequest(t, h, "/settings", `{"general":{"new_windows":"start","new_tabs":"start"},"privacy":{"cookie_banners":true}}`, 204)
	settingsRequest(t, h, "/settings/update", `{"revision":0}`, 409)
	settingsRequest(t, h, "/settings/update", `{"revision":1}`, 204)
	if calls != 2 {
		t.Fatalf("expected the initial download and a refresh, got %d", calls)
	}
	msg := settingsRequest(t, h, "/settings/update", `{"revision":1}`, 502)
	if !strings.Contains(msg, "offline") {
		t.Fatalf("expected a download error, got %q", msg)
	}
	data, err := os.ReadFile(filepath.Join(cache, "filters", "fanboy-cookiemonster.txt"))
	if err != nil || !strings.Contains(string(data), "##.notice") {
		t.Fatalf("lost the last successful download: %q, %v", data, err)
	}
	// Changing only General needs no network, even after an unsuccessful update.
	settingsRequest(t, h, "/settings", `{"revision":1,"general":{"homepage":"example.org","new_windows":"homepage","new_tabs":"start"},"privacy":{"cookie_banners":true}}`, 204)
	if calls != 3 {
		t.Fatalf("unexpected downloads: %d", calls)
	}
}

type listPublisher func(*http.Request) (*http.Response, error)

func (f listPublisher) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAutomaticFilterUpdates(t *testing.T) {
	t.Setenv("SCOUT_CACHE", "off")
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		http.DefaultTransport = listPublisher(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			data := "[Adblock Plus 2.0]\n! Expires: 2 hours\n##.notice"
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
		})
		p := openPreferences(t.Context(), "")
		mux := http.NewServeMux()
		p.handle(mux)
		if !p.current.Load().Temporary {
			t.Fatal("expected temporary preferences without a profile")
		}
		settingsRequest(t, mux, "/settings", `{"general":{"new_windows":"start","new_tabs":"start"},"privacy":{"ads":true}}`, 204)
		for hour, want := range []int32{1, 1, 2, 2, 3} {
			if hour != 0 {
				time.Sleep(time.Hour)
			}
			synctest.Wait()
			if got := calls.Load(); got != want {
				t.Fatalf("after %dh: got %d downloads, want %d", hour, got, want)
			}
		}
		settingsRequest(t, mux, "/settings", `{"revision":1,"general":{"new_windows":"start","new_tabs":"start"},"privacy":{}}`, 204)
		time.Sleep(8 * time.Hour)
		synctest.Wait()
		if calls.Load() != 3 {
			t.Error("continued to refresh a disabled list")
		}
	})
}

func TestDesktopSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SCOUT_PROFILE", dir)
	h, shutdown := application("", nil)
	defer shutdown()
	var s settingsState
	if err := json.Unmarshal([]byte(settingsRequest(t, h, "/settings", "", 200)), &s); err != nil || s.Settings != settings.Default() || s.Temporary {
		t.Fatalf("initial settings: %+v, %v", s, err)
	}
	settingsRequest(t, h, "/settings", `{"general":{"new_windows":"homepage","new_tabs":"start"}}`, 400)
	settingsRequest(t, h, "/settings", `{"general":{"new_windows":"start","new_tabs":"start"},"privacy":{"ad":true}}`, 400)
	settingsRequest(t, h, "/settings", `{"general":{"homepage":"example.org","new_windows":"homepage","new_tabs":"start"}}`, 204)
	// Another window with an old draft must not undo this change.
	settingsRequest(t, h, "/settings", `{"revision":0,"general":{"new_windows":"start","new_tabs":"start"}}`, 409)
	for path, want := range map[string]string{
		"/": "https://example.org", "/?window=2": "https://example.org", "/?window=3&open=go.dev": "go.dev",
	} {
		if !strings.Contains(settingsRequest(t, h, path, "", 200), `data-start="`+want+`"`) {
			t.Errorf("%s: expected start page %q", path, want)
		}
	}
	if g := openPreferences(t.Context(), dir).general(); g.Homepage != "https://example.org" || g.NewTabs != "start" || g.NewWindows != "homepage" {
		t.Errorf("settings after restart: %+v", g)
	}
}

func TestSettingsFileError(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SCOUT_PROFILE", dir)
	file := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, shutdown := application("", nil)
	defer shutdown()
	settingsRequest(t, h, "/settings", "", 500)
	settingsRequest(t, h, "/settings", `{"general":{"new_windows":"start","new_tabs":"start"}}`, 409)
	if data, err := os.ReadFile(file); err != nil || string(data) != "{" {
		t.Fatalf("overwrote the original settings: %s, %v", data, err)
	}
}
