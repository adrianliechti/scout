package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/passwords"
	"github.com/adrianliechti/scout/internal/providers/search"
	"github.com/adrianliechti/scout/internal/settings"
)

const canUsePasskeys = runtime.GOOS == "darwin"

// All windows, including private ones, share the user's preferences and
// the compiled filters. A download must not delay Home or opening a tab.
type preferences struct {
	history   *history
	path      string
	readErr   error
	blocker   browser.ContentBlocker
	media     browser.MediaSettings
	developer browser.DeveloperSettings
	passwords *passwords.Manager
	current   atomic.Pointer[settingsState]
	mu        sync.Mutex    // serializes edits to current
	updates   sync.Mutex    // only list changes and updates wait for downloads
	next      time.Time     // protected by updates
	changed   func()        // tells the windows of an edit (nil: there are none)
	ready     chan struct{} // first enabled list snapshot is installed
	done      chan struct{}
}

type settingsState struct {
	settings.Settings
	Revision  int                  `json:"revision"`
	Warning   string               `json:"warning,omitempty"`
	Temporary bool                 `json:"temporary"`
	Updated   map[string]time.Time `json:"updated,omitempty"`
}

func openPreferences(ctx context.Context, dir string) *preferences {
	p := &preferences{passwords: passwords.NewManager(ctx), ready: make(chan struct{}), done: make(chan struct{})}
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
	p.apply(s.Settings)
	go p.checkUpdates(ctx, s.Privacy.ListsOnly() != (settings.Privacy{}))
	return p
}

func (p *preferences) apply(s settings.Settings) {
	p.blocker.SetCookieConsent(s.Privacy.CookieConsent)
	p.media.Set(s.Privacy.WebRTC, s.Privacy.MediaCapture)
	p.developer.AllowLocalFiles.Store(s.Developer.DisableLocalFileRestrictions)
	p.developer.DisableCORS.Store(s.Developer.DisableCORS)
	p.passwords.Use(passwords.Settings{Provider: s.Passwords.Provider, Vaults: s.Passwords.Vaults,
		Passkeys: canUsePasskeys && s.Passwords.Passkeys, Cards: s.Passwords.Cards, Addresses: s.Passwords.Addresses})
}

func (p *preferences) general() settings.General { return p.current.Load().General }

// search is the provider of the user's web searches.
func (p *preferences) search() search.Provider {
	if p != nil {
		if provider, ok := search.Find(p.general().Search); ok {
			return provider
		}
	}
	return search.Default()
}

// Check only the selected subscriptions, when their published lifetime
// expires. A failed download leaves the installed filters in use.
func (p *preferences) checkUpdates(ctx context.Context, enabled bool) {
	defer close(p.done)
	if enabled {
		p.updates.Lock()
		if p.next.IsZero() {
			if err := p.refresh(ctx, settings.PreferCache); err != nil && ctx.Err() == nil {
				log.Printf("content filters: %v", err)
			}
		}
		p.updates.Unlock()
	}
	close(p.ready)
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		p.updates.Lock()
		if !p.next.IsZero() && !time.Now().Before(p.next) {
			if err := p.refresh(ctx, settings.IfExpired); err != nil {
				log.Printf("content filters: %v", err)
			}
		}
		p.updates.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// A new window and its Start Page can open immediately. Only the first
// navigation waits on its tab's goroutine, keeping the first page covered
// even when the initial filters are still being prepared.
func (p *preferences) waitForFilters(ctx context.Context) bool {
	if p == nil {
		return true
	}
	select {
	case <-p.ready:
		return true
	case <-ctx.Done():
		return false
	}
}

// refresh runs under updates. General and Developer changes can still
// save during a slow download, so merge the result into the latest state.
func (p *preferences) refresh(ctx context.Context, mode settings.UpdateMode) error {
	lists, err := p.current.Load().Privacy.Lists(ctx, mode)
	p.mu.Lock()
	defer p.mu.Unlock()
	s := *p.current.Load()
	if err != nil {
		// At startup one missing source must not disable other usable lists.
		// Later failures leave the complete installed set in use.
		if mode == settings.PreferCache {
			p.install(&s, lists)
			s.Warning = err.Error() + ". Choose Update Now to retry."
			p.current.Store(&s)
		}
		p.next = time.Now().Add(time.Hour)
		return err
	}
	p.install(&s, lists)
	p.current.Store(&s)
	return nil
}

func (p *preferences) install(s *settingsState, lists settings.Lists) {
	p.blocker.SetLists(lists.Text...)
	p.next = lists.NextUpdate
	s.Updated = lists.Updated
	s.Warning = ""
}

func (p *preferences) handle(mux *http.ServeMux) {
	mux.HandleFunc("GET /settings", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if p.readErr != nil {
			http.Error(w, p.readErr.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// (the page marks what differs from the defaults)
		_ = json.MarshalWrite(w, struct {
			settingsState
			Defaults       settings.Settings `json:"defaults"`
			Path           string            `json:"path,omitempty"`
			Searches       []search.Provider `json:"searches"` // to choose from
			CanUsePasskeys bool              `json:"can_use_passkeys"`
		}{*p.current.Load(), settings.Default(), p.path, search.All, canUsePasskeys})
	})
	mux.HandleFunc("GET /settings/vaults", serveVaults)
	mux.HandleFunc("POST /settings", p.save)
	mux.HandleFunc("POST /settings/update", p.save)
}

// serveVaults lists the vaults of a password manager to choose from.
func serveVaults(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	provider, err := passwords.Open(r.URL.Query().Get("provider"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	vaults, err := provider.Vaults(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.MarshalWrite(w, vaults)
}

func (p *preferences) save(w http.ResponseWriter, r *http.Request) {
	var req struct {
		settings.Settings
		Revision int `json:"revision"`
	}
	req.Settings = settings.Default()
	body := http.MaxBytesReader(w, r.Body, 64<<10)
	if !jsonRequest(r) || json.UnmarshalRead(body, &req, json.RejectUnknownMembers(true)) != nil {
		http.Error(w, "Invalid settings.", http.StatusBadRequest)
		return
	}
	initial := p.current.Load()
	if p.readErr != nil || req.Revision != initial.Revision {
		http.Error(w, "The settings changed meanwhile. Try again.", http.StatusConflict)
		return
	}
	update := r.URL.Path == "/settings/update"
	change := req.Privacy.ListsOnly() != initial.Privacy.ListsOnly()
	if update || change {
		p.updates.Lock()
		defer p.updates.Unlock()
	}
	if update {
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
	var lists settings.Lists
	if change {
		var err error
		lists, err = req.Privacy.Lists(r.Context(), settings.IfExpired)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := *p.current.Load()
	if req.Revision != s.Revision {
		http.Error(w, "The settings changed meanwhile. Try again.", http.StatusConflict)
		return
	}
	if p.path != "" {
		if err := req.Write(p.path); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	p.apply(req.Settings)
	if change {
		p.install(&s, lists)
	}
	if p.history != nil && req.General.HistoryDays != s.General.HistoryDays {
		p.history.setAge(req.General.HistoryAge())
	}
	s.Settings = req.Settings
	s.Revision++
	p.current.Store(&s)
	if p.changed != nil {
		p.changed()
	}
	w.WriteHeader(http.StatusNoContent)
}
