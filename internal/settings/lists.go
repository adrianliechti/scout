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
)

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
	return urls
}

// Lists is one set of subscriptions, with their next refresh time.
type Lists struct {
	Text       []string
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
	if p == (Privacy{}) {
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
	lists := Lists{Text: make([]string, len(urls))}
	expires := make([]time.Time, len(urls))
	errs := make([]error, len(urls))
	var wg sync.WaitGroup
	for i, url := range urls {
		wg.Go(func() { lists.Text[i], expires[i], errs[i] = loadList(ctx, client, cache, url, mode) })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return Lists{}, fmt.Errorf("could not load %s: %w", path.Base(urls[i]), err)
		}
		if lists.NextUpdate.IsZero() || expires[i].Before(lists.NextUpdate) {
			lists.NextUpdate = expires[i]
		}
	}
	return lists, nil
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

func loadList(ctx context.Context, client *http.Client, cache browser.CacheFS, url string, mode UpdateMode) (string, time.Time, error) {
	name := path.Base(url)
	var old []byte
	if cache != nil && mode != Force {
		if stat, err := fs.Stat(cache, name); err == nil && stat.Size() <= maxListBytes {
			if data, err := fs.ReadFile(cache, name); err == nil && validList(data) {
				until := stat.ModTime().Add(lifetime(data))
				if mode == PreferCache || time.Now().Before(until) {
					return string(data), until, nil
				}
				old = data
			}
		}
	}
	data, err := download(ctx, client, url)
	if err != nil {
		if old != nil && ctx.Err() == nil {
			return string(old), time.Now().Add(time.Hour), nil // offline: keep the last usable copy
		}
		return "", time.Time{}, err
	}
	if cache != nil {
		_ = cache.WriteFile(name, data, 0o600)
	}
	return string(data), time.Now().Add(lifetime(data)), nil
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
	if !validList(data) {
		return nil, errors.New("invalid filter list")
	}
	return data, nil
}
