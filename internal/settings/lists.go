package settings

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/consent"
)

// ListsOnly excludes the built-in handler, which requires no downloads.
func (p Privacy) ListsOnly() Privacy {
	p.CookieConsent = false
	return p
}

func (p Privacy) subscriptions() []string {
	var urls []string
	// Fanboy's Annoyance List requires EasyList and already includes
	// the cookie and social lists.
	if p.Ads || p.Annoyances {
		urls = append(urls, "https://easylist.to/easylist/easylist.txt")
	}
	if p.Trackers {
		urls = append(urls, "https://easylist.to/easylist/easyprivacy.txt")
	}
	if p.Annoyances {
		urls = append(urls, "https://secure.fanboy.co.nz/fanboy-annoyance.txt")
	} else {
		if p.CookieBanners {
			urls = append(urls, "https://secure.fanboy.co.nz/fanboy-cookiemonster.txt")
		}
		if p.Social {
			urls = append(urls, "https://easylist.to/easylist/fanboy-social.txt")
		}
	}
	if p.CookieRules {
		urls = append(urls, consent.URL)
	}
	return urls
}

// Lists is one set of subscriptions, with their next refresh time.
type Lists struct {
	Text       []string
	Styles     *browser.ContentStyles
	Updated    map[string]time.Time
	NextUpdate time.Time // zero when no lists are selected
}

type UpdateMode int

const (
	IfExpired   UpdateMode = iota // use a stale copy if the publisher is unreachable
	PreferCache                   // at desktop startup, refresh stale lists in the background
	Force                         // Update Now always contacts the publisher
)

// Lists loads only the enabled subscriptions. Use a separate client with
// no page cookies or referrer, and cache the lists apart from page data.
func (p Privacy) Lists(ctx context.Context, mode UpdateMode) (Lists, error) {
	if p.ListsOnly() == (Privacy{}) {
		return Lists{}, nil
	}
	var cache browser.CacheFS
	dir := os.Getenv("SCOUT_CACHE")
	if dir == "" {
		if base, err := os.UserCacheDir(); err == nil {
			dir = filepath.Join(base, "Scout")
		}
	}
	if dir != "" && dir != "off" {
		if c, err := browser.DirCache(filepath.Join(dir, "filters")); err == nil {
			defer c.(io.Closer).Close()
			cache = c
		}
	}
	client := &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 || r.URL.Scheme != "https" {
			return errors.New("invalid filter list redirect")
		}
		return nil
	}}
	return p.load(ctx, client, cache, mode)
}

func (p Privacy) load(ctx context.Context, client *http.Client, cache browser.CacheFS, mode UpdateMode) (Lists, error) {
	urls := p.subscriptions()
	sources := make([]source, len(urls))
	errs := make([]error, len(urls))
	var wg sync.WaitGroup
	for i, url := range urls {
		wg.Go(func() { sources[i], errs[i] = loadList(ctx, client, cache, url, mode) })
	}
	wg.Wait()
	lists := Lists{Updated: make(map[string]time.Time)}
	for i, src := range sources {
		name := sourceName(urls[i])
		if errs[i] != nil {
			errs[i] = fmt.Errorf("could not load %s: %w", name, errs[i])
			continue
		}
		lists.Text = append(lists.Text, src.text)
		lists.Updated[name] = src.updated
		if src.styles != nil {
			lists.Styles = src.styles
		}
		if lists.NextUpdate.IsZero() || src.next.Before(lists.NextUpdate) {
			lists.NextUpdate = src.next
		}
	}
	return lists, errors.Join(errs...)
}

type source struct {
	text          string
	styles        *browser.ContentStyles
	updated, next time.Time
}

func sourceName(url string) string {
	if url == consent.URL {
		return "cookie-rules.zip"
	}
	return path.Base(url)
}

func parseSource(url string, data []byte, at time.Time) (source, error) {
	if url == consent.URL {
		r, err := consent.Parse(data)
		if err != nil {
			return source{}, err
		}
		return source{text: r.Filters, styles: &browser.ContentStyles{CSS: r.CSS, Match: r.Match}, updated: at, next: at.Add(24 * time.Hour)}, nil
	}
	if !validList(data) {
		return source{}, errors.New("invalid filter list")
	}
	return source{text: string(data), updated: at, next: at.Add(lifetime(data))}, nil
}

const maxListBytes = 8 << 20

func validList(data []byte) bool {
	if len(data) > maxListBytes || bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	header, body, ok := bytes.Cut(bytes.TrimPrefix(data, []byte("\ufeff")), []byte("\n"))
	if !ok || !bytes.HasPrefix(header, []byte("[Adblock Plus ")) || !bytes.HasSuffix(bytes.TrimSpace(header), []byte("]")) {
		return false
	}
	for line := range bytes.SplitSeq(body, []byte("\n")) {
		if line = bytes.TrimSpace(line); len(line) > 0 && line[0] != '!' {
			return line[0] != '<'
		}
	}
	return false
}

// lifetime follows the list's Expires header, bounded so a publisher
// cannot make the browser check continuously or stop checking.
func lifetime(data []byte) time.Duration {
	for line := range strings.SplitSeq(string(data[:min(len(data), 2048)]), "\n") {
		if rest, ok := strings.CutPrefix(line, "! Expires:"); ok {
			parts := strings.Fields(rest)
			if len(parts) >= 2 {
				n, err := strconv.Atoi(parts[0])
				if err == nil && n > 0 && n <= 720 {
					switch parts[1] {
					case "hour", "hours":
						return time.Duration(n) * time.Hour
					case "day", "days":
						return time.Duration(min(n, 30)) * 24 * time.Hour
					}
				}
			}
		}
	}
	return 4 * 24 * time.Hour
}

func loadList(ctx context.Context, client *http.Client, cache browser.CacheFS, url string, mode UpdateMode) (source, error) {
	name := sourceName(url)
	var old source
	if cache != nil && mode != Force {
		if stat, err := fs.Stat(cache, name); err == nil && stat.Size() <= maxListBytes {
			if data, err := fs.ReadFile(cache, name); err == nil {
				if saved, err := parseSource(url, data, stat.ModTime()); err == nil {
					if mode == PreferCache || time.Now().Before(saved.next) {
						return saved, nil
					}
					old = saved
				}
			}
		}
	}
	data, err := download(ctx, client, url)
	var result source
	if err == nil {
		result, err = parseSource(url, data, time.Now())
	}
	if err != nil {
		if old.text != "" && ctx.Err() == nil {
			old.next = time.Now().Add(time.Hour)
			return old, nil // offline: keep the last usable copy
		}
		return source{}, err
	}
	// Replace a cached subscription only after the entire new source has
	// validated, including the extension’s static rule tables.
	if cache != nil {
		_ = cache.WriteFile(name, data, 0o600)
	}
	return result, nil
}

func download(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxListBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxListBytes {
		return nil, errors.New("filter list too large")
	}
	return data, nil
}
