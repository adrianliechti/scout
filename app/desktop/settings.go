package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/settings"
)

// All windows, including private ones, share the user's preferences and
// the compiled filters. A download must not delay Home or opening a tab.
type preferences struct {
	path    string
	readErr error
	blocker browser.ContentBlocker
	current atomic.Pointer[settingsState]
	mu      sync.Mutex // serializes saves and refreshes
	next    time.Time
}

type settingsState struct {
	settings.Settings
	Revision  int    `json:"revision"`
	Warning   string `json:"warning,omitempty"`
	Temporary bool   `json:"temporary"`
}

func openPreferences(ctx context.Context, dir string) *preferences {
	p := new(preferences)
	s := &settingsState{Settings: settings.Default(), Temporary: dir == ""}
	if dir != "" {
		p.path = filepath.Join(dir, "settings.json")
		if file, err := settings.Read(p.path); err == nil {
			s.Settings = file
		} else if !errors.Is(err, os.ErrNotExist) {
			log.Printf("settings: %v", err)
			p.readErr = err // do not overwrite an unrecognized file
		}
	}
	p.current.Store(s)
	if s.Privacy != (settings.Privacy{}) {
		if err := p.refresh(ctx, settings.PreferCache); err != nil {
			log.Printf("content filters: %v", err)
			s.Warning = "Filters inactive. " + err.Error() + ". Save to retry."
		}
	}
	go p.checkUpdates(ctx)
	return p
}

func (p *preferences) general() settings.General { return p.current.Load().General }

// Check only the selected subscriptions, when their published lifetime
// expires. A failed download leaves the installed filters in use.
func (p *preferences) checkUpdates(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		p.mu.Lock()
		if !p.next.IsZero() && !time.Now().Before(p.next) {
			if err := p.refresh(ctx, settings.IfExpired); err != nil {
				log.Printf("content filters: %v", err)
			}
		}
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// refresh runs at startup or under mu.
func (p *preferences) refresh(ctx context.Context, mode settings.UpdateMode) error {
	s := *p.current.Load()
	lists, err := s.Privacy.Lists(ctx, mode)
	if err != nil {
		p.next = time.Now().Add(time.Hour)
		return err
	}
	p.install(lists)
	if s.Warning != "" {
		s.Warning = ""
		p.current.Store(&s)
	}
	return nil
}

func (p *preferences) install(lists settings.Lists) {
	p.blocker.SetLists(lists.Text...)
	p.next = lists.NextUpdate
}

func (p *preferences) handle(mux *http.ServeMux) {
	mux.HandleFunc("GET /settings", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if p.readErr != nil {
			http.Error(w, p.readErr.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, p.current.Load())
	})
	mux.HandleFunc("POST /settings", p.save)
	mux.HandleFunc("POST /settings/update", p.save)
}

func (p *preferences) save(w http.ResponseWriter, r *http.Request) {
	var req struct {
		settings.Settings
		Revision int `json:"revision"`
	}
	body := http.MaxBytesReader(w, r.Body, 64<<10)
	if !jsonRequest(r) || json.UnmarshalRead(body, &req, json.RejectUnknownMembers(true)) != nil {
		http.Error(w, "Invalid settings.", http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := *p.current.Load()
	if p.readErr != nil || req.Revision != s.Revision {
		http.Error(w, "Settings changed. Close and reopen Settings.", http.StatusConflict)
		return
	}
	if r.URL.Path == "/settings/update" {
		if err := p.refresh(r.Context(), settings.Force); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := req.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Get every requested list before replacing the file or the active
	// rules. Changing only the homepage needs no downloads.
	change := s.Warning != "" || req.Privacy != s.Privacy
	var lists settings.Lists
	if change {
		var err error
		lists, err = req.Privacy.Lists(r.Context(), settings.IfExpired)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
	}
	if p.path != "" {
		if err := req.Write(p.path); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if change {
		p.install(lists)
	}
	s.Settings, s.Warning = req.Settings, ""
	s.Revision++
	p.current.Store(&s)
	w.WriteHeader(http.StatusNoContent)
}
