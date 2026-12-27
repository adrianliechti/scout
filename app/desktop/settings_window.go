package main

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"runtime"

	"github.com/adrianliechti/go-shell"
)

type settingsWindow struct {
	appWindow
	current        string  // the page when Settings opened, never from a private window
	expandedHeight float64 // logical pixels, zero while expanded
}

func (a *app) settingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /settings/window", func(w http.ResponseWriter, r *http.Request) {
		var current string
		if !a.isPrivate(r.URL.Query().Get("window")) {
			b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
			if u, parseErr := url.Parse(string(b)); err == nil && parseErr == nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "http" || u.Scheme == "https") {
				current = u.String()
			}
		}
		if err := a.showSettings(current); err != nil {
			http.Error(w, fmt.Sprintf("Could not open Settings: %v", err), http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /settings/current", func(w http.ResponseWriter, r *http.Request) {
		a.settingsMu.Lock()
		var current string
		if a.settings != nil {
			current = a.settings.current
		}
		a.settingsMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.MarshalWrite(w, current)
	})
	mux.HandleFunc("POST /settings/size", func(w http.ResponseWriter, r *http.Request) {
		a.settingsMu.Lock()
		defer a.settingsMu.Unlock()
		if a.settings != nil {
			if err := a.settings.resize(r.URL.Query().Has("compact")); err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /settings/close", func(w http.ResponseWriter, r *http.Request) {
		a.settingsMu.Lock()
		defer a.settingsMu.Unlock()
		if a.settings != nil {
			if err := a.settings.Close(); err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
			a.settings = nil
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// Match --bg in settings.css while the web view starts.
func settingsBackground(dark bool) string {
	if dark {
		return "#1f1f1f"
	}
	return "#f6f6f6"
}

// Settings is an auxiliary web-only window. It never creates a browsing
// context, renderer, or history entry.
func (a *app) showSettings(current string) error {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	if s := a.settings; s != nil {
		s.current = current
		if err := s.Show(); !errors.Is(err, shell.ErrWindowClosed) {
			return err
		}
		// The native close can precede its OnClose callback.
		a.settings = nil
	}

	s := &settingsWindow{current: current}
	w, err := a.open(shell.WindowOptions{
		Path: "/settings.html", Auxiliary: true,
		BackgroundColor: settingsBackground(shell.DarkMode()),
		// Stay out of the browser's saved placement and window cascade.
		Hidden: true, Width: 660, Height: 486, MinWidth: 480, MinHeight: 224,
		OnClose: func() {
			a.settingsMu.Lock()
			defer a.settingsMu.Unlock()
			if a.settings == s {
				a.settings = nil
			}
		},
	})
	if err != nil {
		return err
	}
	if err := w.Show(); err != nil {
		_ = w.Close()
		return err
	}
	s.appWindow = w
	a.settings = s
	return nil
}

// The Developer tab is shorter. Leave the top edge in place and restore
// the user's height on the next tab, even after a change of display.
func (s *settingsWindow) resize(compact bool) error {
	if compact == (s.expandedHeight > 0) {
		return nil
	}
	r, err := s.Bounds()
	if err != nil {
		return err
	}
	scale := 1.0 // macOS bounds are already in points.
	if runtime.GOOS == "windows" {
		d, err := shell.DisplayAt(shell.Point{X: r.X + r.Width/2, Y: r.Y + r.Height/2})
		if err != nil {
			return err
		}
		scale = d.Scale
	}
	height, saved := s.expandedHeight, 0.0
	if compact {
		height, saved = 236, float64(r.Height)/scale
	}
	r.Height = int(math.Round(height * scale))
	if err := s.SetBounds(r); err != nil {
		return err
	}
	s.expandedHeight = saved
	return nil
}
