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

	"github.com/adrianliechti/scout/browser"
)

type Settings struct {
	General General `json:"general"`
	Privacy Privacy `json:"privacy"`
}

type General struct {
	Homepage   string `json:"homepage"`
	NewWindows string `json:"new_windows"`
	NewTabs    string `json:"new_tabs"`
}

type Privacy struct {
	Ads           bool `json:"ads"`
	Trackers      bool `json:"trackers"`
	CookieBanners bool `json:"cookie_banners"`
	Social        bool `json:"social"`
	Annoyances    bool `json:"annoyances"`
}

func Default() Settings {
	return Settings{General: General{NewWindows: "start", NewTabs: "start"}}
}

// Validate also expands a bare host name to an HTTPS URL. The homepage
// can only be a web page, never a script or a file on the computer.
func (s *Settings) Validate() error {
	g := &s.General
	g.Homepage = strings.TrimSpace(g.Homepage)
	if g.Homepage != "" {
		if !strings.Contains(g.Homepage, "://") {
			g.Homepage = "https://" + g.Homepage
		}
		u, err := url.Parse(g.Homepage)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.HasSuffix(u.Host, ":") {
			return errors.New("enter a valid HTTP or HTTPS homepage")
		}
		if port := u.Port(); port != "" {
			if _, err := strconv.ParseUint(port, 10, 16); err != nil {
				return errors.New("enter a valid port for the homepage")
			}
		}
		g.Homepage = u.String()
	}
	for _, option := range []string{g.NewWindows, g.NewTabs} {
		switch option {
		case "start":
		case "homepage":
			if g.Homepage == "" {
				return errors.New("enter a homepage or choose Start Page for new windows and tabs")
			}
		default:
			return fmt.Errorf("expected start or homepage, got %q", option)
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
