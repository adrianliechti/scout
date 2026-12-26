package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/app/desktop/rtc"
	"github.com/adrianliechti/scout/browser"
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
	if err := json.Unmarshal([]byte(settingsRequest(t, h, "/settings", "", 200)), &s); err != nil || s.Validate() != nil || !reflect.DeepEqual(s.Settings, settings.Default()) || s.Temporary {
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

func TestDesktopMediaSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SCOUT_PROFILE", dir)
	t.Setenv("SCOUT_CACHE", "off")
	h, shutdown := application("", nil)
	defer shutdown()
	server := httptest.NewServer(h)
	defer server.Close()
	panel := h.browser.NewPage()
	private := h.newPrivate()
	defer private.Close()
	available := rtc.CaptureBackend() != nil
	check := func(want settings.Privacy) {
		t.Helper()
		var s settingsState
		if err := json.Unmarshal([]byte(settingsRequest(t, h, "/settings", "", 200)), &s); err != nil || s.Privacy != want {
			t.Fatalf("privacy = %+v, want %+v, err = %v", s.Privacy, want, err)
		}
		fresh := h.newPrivate()
		defer fresh.Close()
		for _, b := range []*browser.Browser{h.browser, private, fresh} {
			o := b.Options()
			if o.WebRTC != want.WebRTC || (o.MediaCapture != nil) != (want.MediaCapture && available) {
				t.Fatalf("WebRTC = %v, capture = %v, want %+v (backend available = %v)", o.WebRTC, o.MediaCapture != nil, want, available)
			}
		}
	}
	check(settings.Privacy{})
	// Reopen the real panel after every save. Switching just one option
	// must preserve the other one and leave Update Now disabled.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, step := range []struct {
		click string
		want  settings.Privacy
	}{
		{"webrtc", settings.Privacy{WebRTC: true}},
		{"media_capture", settings.Privacy{WebRTC: true, MediaCapture: true}},
		{"webrtc", settings.Privacy{MediaCapture: true}},
		{"media_capture", settings.Privacy{}},
	} {
		if err := panel.Navigate(ctx, server.URL+"/settings.html"); err != nil {
			t.Fatal(err)
		}
		if err := panel.WaitIdle(ctx, 20*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if err := panel.Do(func(c *browser.Context) {
			_, err := c.Evaluate(`document.getElementById('privacy').click();
				document.getElementById('` + step.click + `').click();
				if (!document.getElementById('update').disabled) throw Error('media setting enabled filter update');
				document.getElementById('save').click()`)
			if err != nil {
				t.Error(err)
			}
		}); err != nil {
			t.Fatal(err)
		}
		if err := panel.WaitIdle(ctx, 20*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		check(step.want)
		if s, err := settings.Read(filepath.Join(dir, "settings.json")); err != nil || s.Privacy != step.want {
			t.Fatalf("saved privacy = %+v, want %+v, err = %v", s.Privacy, step.want, err)
		}
	}
}

func TestDeveloperSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	for _, initial := range []bool{false, true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		p := openPreferences(ctx, dir)
		mux := http.NewServeMux()
		p.handle(mux)
		check := func(enabled bool) {
			t.Helper()
			if p.developer.AllowLocalFiles.Load() != enabled || p.developer.DisableCORS.Load() != enabled {
				t.Fatalf("both developer overrides should be %v", enabled)
			}
		}
		check(initial)
		body := `{"developer":{"disable_local_file_restrictions":true,"disable_cors":true},"privacy":{"cookie_consent":true}}`
		if initial {
			body = `{"developer":{"disable_local_file_restrictions":false,"disable_cors":false}}`
		}
		settingsRequest(t, mux, "/settings", body, 204)
		check(!initial)
		cancel()
		<-p.done
		s, err := settings.Read(path)
		if err != nil || s.Privacy.CookieConsent != !initial || s.Developer.DisableCORS != !initial || s.Developer.DisableLocalFileRestrictions != !initial {
			t.Fatalf("saved preferences: %+v, %v", s, err)
		}
		if s.General != settings.Default().General {
			t.Fatalf("unrelated defaults changed: %+v", s.General)
		}
	}
}

// A slow or offline publisher must not prevent the user from turning
// security checks back on or changing other unrelated settings.
func TestPendingFilterStartup(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SCOUT_CACHE", "off")
	s := settings.Default()
	s.Privacy.Ads = true
	s.Developer.DisableCORS = true
	if err := s.Write(filepath.Join(dir, "settings.json")); err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	http.DefaultTransport = listPublisher(func(r *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
				return nil, errors.New("offline")
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}
		data := "[Adblock Plus 2.0]\n##.notice"
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	p := openPreferences(ctx, dir)
	defer func() { cancel(); <-p.done }()
	mux := http.NewServeMux()
	p.handle(mux)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("startup download did not start")
	}
	blocked, stop := context.WithCancel(ctx)
	stop()
	if p.waitForFilters(blocked) {
		t.Fatal("first navigation passed incomplete filters")
	}
	if !p.developer.DisableCORS.Load() {
		t.Fatal("startup did not apply Developer settings immediately")
	}
	settingsRequest(t, mux, "/settings", `{"privacy":{"ads":true,"webrtc":true,"media_capture":true},"developer":{"disable_cors":false}}`, 204)
	if p.developer.DisableCORS.Load() {
		t.Fatal("failed to restore CORS during a download")
	}
	close(release)
	if !p.waitForFilters(ctx) || !strings.Contains(p.current.Load().Warning, "offline") || p.current.Load().Developer.DisableCORS ||
		!p.current.Load().Privacy.WebRTC || !p.current.Load().Privacy.MediaCapture {
		t.Fatalf("startup result overwrote preferences: %+v", p.current.Load())
	}
	settingsRequest(t, mux, "/settings", `{"revision":1,"privacy":{"ads":true},"general":{"history_days":7}}`, 204)
	if calls.Load() != 1 || p.current.Load().Warning == "" {
		t.Fatal("a General change retried a failed download or hid its error")
	}
	settingsRequest(t, mux, "/settings/update", `{"revision":2}`, 204)
	if calls.Load() != 2 || p.current.Load().Warning != "" || p.general().HistoryDays != 7 {
		t.Fatalf("manual retry: %+v", p.current.Load())
	}
}

type testSettingsWindow struct {
	bounds shell.Rect
	shows  int
	closed bool
}

func (w *testSettingsWindow) Show() error {
	if w.closed {
		return shell.ErrWindowClosed
	}
	w.shows++
	return nil
}

func (w *testSettingsWindow) Close() error                { w.closed = true; return nil }
func (w *testSettingsWindow) Bounds() (shell.Rect, error) { return w.bounds, nil }
func (w *testSettingsWindow) SetBounds(r shell.Rect) error {
	w.bounds = r
	return nil
}

func TestSettingsWindow(t *testing.T) {
	a := newApp(t.Context(), nil, nil, nil)
	a.private["2"] = true
	var opened []shell.WindowOptions
	var panel *testSettingsWindow
	a.open = func(o shell.WindowOptions) (appWindow, error) {
		opened = append(opened, o)
		panel = new(testSettingsWindow)
		return panel, nil
	}
	mux := http.NewServeMux()
	a.settingsRoutes(mux)
	current := func(id, page, want string) {
		t.Helper()
		settingsRequest(t, mux, "/settings/window?window="+id, page, 204)
		var u string
		if err := json.Unmarshal([]byte(settingsRequest(t, mux, "/settings/current", "", 200)), &u); err != nil || u != want {
			t.Fatalf("set to current page: %q, %v, want %q", u, err, want)
		}
	}
	current("1", "https://example.org/page", "https://example.org/page")
	current("2", "https://private.test/", "")
	current("1", "file:///tmp/index.html", "")
	current("1", "https://me:password@example.org/", "")
	if len(opened) != 1 || !opened[0].Auxiliary || opened[0].Path != "/settings.html" || panel.shows != 4 {
		t.Fatalf("expected a single auxiliary window, got %+v", opened)
	}
	if o := opened[0]; !o.Hidden || o.Width != 660 || o.Height != 486 || o.MinHeight > 236 || o.Renderer != nil || o.BackgroundColor != settingsBackground(shell.DarkMode()) {
		t.Fatalf("settings window options: %+v", o)
	}
	// A user can resize Settings before switching to the shorter Developer tab.
	full := shell.Rect{X: 100, Y: 50, Width: 720, Height: 650}
	panel.bounds = full
	settingsRequest(t, mux, "/settings/size?compact", "{}", 204)
	if got := panel.bounds; got.X != full.X || got.Y != full.Y || got.Width != full.Width ||
		(runtime.GOOS != "windows" && got.Height != 236) {
		t.Fatalf("compact bounds: %+v", got)
	}
	settingsRequest(t, mux, "/settings/size?compact", "{}", 204)
	settingsRequest(t, mux, "/settings/size", "{}", 204)
	if panel.bounds != full {
		t.Fatalf("expanded bounds: %+v, want %+v", panel.bounds, full)
	}

	// A delayed close notification must not discard a replacement window.
	panel.closed = true
	current("1", "https://other.test/", "https://other.test/")
	opened[0].OnClose()
	current("1", "https://other.test/", "https://other.test/")
	if len(opened) != 2 {
		t.Fatal("settings failed to reopen or lost the replacement window")
	}
	settingsRequest(t, mux, "/settings/close", "{}", 204)
	if !panel.closed || a.settings != nil {
		t.Fatal("settings did not close")
	}
	current("1", "https://reopen.test/", "https://reopen.test/")
	opened[2].OnClose()
	if a.settings != nil {
		t.Fatal("retained current page after Settings closed")
	}
}

// Choosing a password manager lists its vaults, and saving the choice turns
// the logins on in every window, without a restart.
func TestPasswordSettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell")
	}
	t.Setenv("SCOUT_PROFILE", t.TempDir())
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	tool := func(script string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, "pass-cli"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h, shutdown := application("", nil)
	defer shutdown()
	enabled := h.prefs.passwords.AutofillEnabled
	if enabled(browser.AutofillLogins) || enabled(browser.AutofillCards) || enabled(browser.AutofillAddresses) {
		t.Fatal("logins are on by default")
	}
	tool(`echo "Session is locked." >&2; exit 1`)
	if msg := settingsRequest(t, h, "/settings/vaults?provider=proton", "", 503); !strings.Contains(msg, "locked") {
		t.Errorf("locked: %q", msg)
	}
	tool(`[ "$1" = vault ] && echo '{"vaults":[{"name":"Personal","share_id":"s1"},{"name":"Work","share_id":"s2"}]}' || echo '{"items":[]}'`)
	if got, want := settingsRequest(t, h, "/settings/vaults?provider=proton", "", 200), `[{"id":"s1","name":"Personal"},{"id":"s2","name":"Work"}]`; got != want {
		t.Errorf("vaults: got %s, want %s", got, want)
	}
	settingsRequest(t, h, "/settings/vaults?provider=other", "", 400)
	settingsRequest(t, h, "/settings", `{"passwords":{"provider":"other"}}`, 400)
	settingsRequest(t, h, "/settings", `{"passwords":{"provider":"proton","vaults":["s2"],"cards":false}}`, 204)
	if !enabled(browser.AutofillLogins) || enabled(browser.AutofillCards) || !enabled(browser.AutofillAddresses) {
		t.Error("saving did not turn logins and addresses on, and nothing else")
	}
	settingsRequest(t, h, "/settings", `{"revision":1}`, 204)
	if enabled(browser.AutofillLogins) {
		t.Error("the logins are still on")
	}
}
