package main

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/adrianliechti/go-shell"
)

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
		a.mu.Lock()
		current := a.settingsCurrent
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.MarshalWrite(w, current)
	})
	mux.HandleFunc("POST /settings/ready", func(w http.ResponseWriter, r *http.Request) {
		settingsWindow("ready")
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /settings/size", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("compact") {
			settingsWindow("compact")
		} else {
			settingsWindow("expand")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /settings/close", func(w http.ResponseWriter, r *http.Request) {
		settingsWindow("close")
		w.WriteHeader(http.StatusNoContent)
	})
}

// Settings is an auxiliary web-only window. It never creates a browsing
// context, renderer, or history entry.
func (a *app) showSettings(current string) error {
	a.mu.Lock()
	a.settingsCurrent = current
	if a.settingsOpen {
		a.mu.Unlock()
		settingsWindow("focus")
		return nil
	}
	a.settingsOpen = true
	a.mu.Unlock()
	settingsWindow("opening")
	closed := func() {
		settingsWindow("closed")
		a.mu.Lock()
		a.settingsOpen = false
		a.settingsCurrent = ""
		a.mu.Unlock()
	}
	err := a.open(shell.WindowOptions{Params: map[string]string{"settings": "1"}, Auxiliary: true, OnClose: closed})
	if err != nil {
		closed()
	}
	return err
}
