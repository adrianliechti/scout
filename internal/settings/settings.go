// Package settings reads Scout's desktop preferences and the optional
// configuration file of the command line.
package settings

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/providers/search"
)

type Settings struct {
	General   General   `json:"general"`
	Privacy   Privacy   `json:"privacy"`
	Passwords Passwords `json:"passwords"`
	Developer Developer `json:"developer"`
}

type General struct {
	Homepage    string `json:"homepage"`
	NewWindows  string `json:"new_windows"`
	NewTabs     string `json:"new_tabs"`
	HistoryDays int    `json:"history_days"`
	Downloads   string `json:"downloads"`
	Search      string `json:"search"` // the ID of the provider of web searches
}

// Passwords says where what forms offer to fill in comes from: logins, and
// cards and addresses too if they are on.
type Passwords struct {
	Provider  string   `json:"provider"` // "" for none, or proton
	Vaults    []string `json:"vaults"`   // the IDs of those to use, none for all
	Passkeys  bool     `json:"passkeys"`
	Cards     bool     `json:"cards"`
	Addresses bool     `json:"addresses"`
}

type Developer struct {
	DisableLocalFileRestrictions bool `json:"disable_local_file_restrictions"`
	DisableCORS                  bool `json:"disable_cors"`
}

type Privacy struct {
	Ads           bool `json:"ads"`
	Trackers      bool `json:"trackers"`
	CookieBanners bool `json:"cookie_banners"`
	Social        bool `json:"social"`
	Annoyances    bool `json:"annoyances"`
	CookieConsent bool `json:"cookie_consent"`
	WebRTC        bool `json:"webrtc"`
	MediaCapture  bool `json:"media_capture"`

	// Older profiles include this key even when the list was off.
	LegacyCookieRules bool `json:"cookie_rules,omitzero"`
}

func Default() Settings {
	return Settings{General: General{NewWindows: "start", NewTabs: "start", HistoryDays: 90, Downloads: "ask", Search: search.Default().ID},
		Passwords: Passwords{Passkeys: true, Cards: true, Addresses: true}}
}

// StartPage resolves a new window or tab preference. The empty string
// opens Scout's Start Page, distinct from a completely blank document.
func (g General) StartPage(choice string) string {
	switch choice {
	case "homepage":
		return g.Homepage
	case "empty":
		return "about:blank"
	}
	return ""
}

func (g General) HistoryAge() time.Duration {
	return time.Duration(g.HistoryDays) * 24 * time.Hour
}

// Validate also expands a bare host name to an HTTPS URL. The homepage
// can only be a web page, never a script or a file on the computer.
func (s *Settings) Validate() error {
	s.Privacy.LegacyCookieRules = false
	g := &s.General
	switch g.HistoryDays {
	case 0, 1, 7, 14, 30, 90, 365:
	default:
		return errors.New("choose a valid history period")
	}
	if g.Downloads != "ask" && g.Downloads != "downloads" {
		return errors.New("choose a valid download location")
	}
	if _, ok := search.Find(g.Search); !ok {
		return errors.New("choose a valid search provider")
	}
	g.Homepage = strings.TrimSpace(g.Homepage)
	if g.Homepage != "" {
		if !strings.Contains(g.Homepage, "://") {
			g.Homepage = "https://" + g.Homepage
		}
		u, err := url.Parse(g.Homepage)
		if err != nil || len(g.Homepage) > 8192 || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.HasSuffix(u.Host, ":") {
			return errors.New("enter a valid HTTP or HTTPS homepage")
		}
		if port := u.Port(); port != "" {
			if _, err := strconv.ParseUint(port, 10, 16); err != nil {
				return errors.New("enter a valid port for the homepage")
			}
		}
		g.Homepage = u.String()
	}
	if s.Passwords.Provider != "" && s.Passwords.Provider != "proton" {
		return errors.New("choose a valid password manager")
	}
	if len(s.Passwords.Vaults) == 0 {
		s.Passwords.Vaults = nil
	}
	for _, id := range s.Passwords.Vaults {
		if id == "" || len(id) > 1024 {
			return errors.New("choose valid vaults")
		}
	}
	for _, option := range []string{g.NewWindows, g.NewTabs} {
		switch option {
		case "start", "empty":
		case "homepage":
			if g.Homepage == "" {
				return errors.New("enter a homepage or choose Start Page for new windows and tabs")
			}
		default:
			return fmt.Errorf("expected start, empty or homepage, got %q", option)
		}
	}
	return nil
}

func Read(path string) (Settings, error) {
	s := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s, json.RejectUnknownMembers(true)); err != nil {
		return Default(), fmt.Errorf("%s: %w", path, err)
	}
	if err := s.Validate(); err != nil {
		return Default(), fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// Write replaces the settings atomically, using the same temporary file
// and rename as the browser's profile storage.
func (s Settings) Write(path string) error {
	data, err := json.Marshal(s, jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer root.Close()
	return browser.RootCache(root).WriteFile(filepath.Base(path), append(data, '\n'), 0o600)
}
