package browser

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// HTTP Strict Transport Security (RFC 6797): the hosts that asked, over
// https, to be reached that way only.

// maxHSTSHosts bounds the hosts kept.
const maxHSTSHosts = 10000

type hstsStore struct {
	mu    sync.Mutex
	hosts map[string]hstsHost
	// version counts the changes, for the profile (profile.go)
	version int
}

type hstsHost struct {
	Until      time.Time `json:"until"`
	Subdomains bool      `json:"subdomains,omitempty"`
}

func hstsName(host string) string { return strings.TrimSuffix(strings.ToLower(host), ".") }

// note takes in the Strict-Transport-Security header of a response from u.
func (s *hstsStore) note(u *url.URL, h http.Header) {
	v := h.Get("Strict-Transport-Security") // (only the first counts)
	if v == "" || u.Scheme != "https" {
		return
	}
	host := hstsName(u.Hostname())
	if host == "" || net.ParseIP(host) != nil {
		return
	}
	age, e := int64(-1), hstsHost{}
	seen := map[string]bool{}
	for _, d := range strings.Split(v, ";") {
		name, val, _ := strings.Cut(d, "=")
		if name = strings.ToLower(strings.TrimSpace(name)); name == "" {
			continue
		}
		if seen[name] {
			return // (a directive must not appear twice)
		}
		seen[name] = true
		switch name {
		case "max-age":
			n, err := strconv.ParseInt(strings.Trim(strings.TrimSpace(val), `"`), 10, 64)
			if err != nil || n < 0 {
				return
			}
			age = min(n, 10*365*24*60*60)
		case "includesubdomains":
			e.Subdomains = true
		}
	}
	if age < 0 {
		return // (max-age is required)
	}
	now := time.Now()
	e.Until = now.Add(time.Duration(age) * time.Second)
	s.mu.Lock()
	defer s.mu.Unlock()
	old, had := s.hosts[host]
	if age == 0 {
		if had {
			delete(s.hosts, host)
			s.version++
		}
		return
	}
	if had && old.Subdomains == e.Subdomains && e.Until.Sub(old.Until).Abs() < time.Minute {
		return // (each response says it: no need to write it again)
	}
	if s.hosts == nil {
		s.hosts = map[string]hstsHost{}
	}
	if !had && len(s.hosts) >= maxHSTSHosts {
		s.drop(now)
	}
	s.hosts[host] = e
	s.version++
}

// drop removes the hosts that expired, or else the one that does first.
func (s *hstsStore) drop(now time.Time) {
	first := ""
	for h, e := range s.hosts {
		if e.Until.Before(now) {
			delete(s.hosts, h)
		} else if first == "" || e.Until.Before(s.hosts[first].Until) {
			first = h
		}
	}
	if len(s.hosts) >= maxHSTSHosts {
		delete(s.hosts, first)
	}
}

// secure reports whether host is to be reached over https only.
func (s *hstsStore) secure(host string) bool {
	host = hstsName(host)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.hosts) == 0 || net.ParseIP(host) != nil {
		return false
	}
	now := time.Now()
	for name, sub := host, false; name != ""; sub = true {
		if e, ok := s.hosts[name]; ok && now.Before(e.Until) && (!sub || e.Subdomains) {
			return true
		}
		_, name, _ = strings.Cut(name, ".")
	}
	return false
}

// upgrade returns u, or its https (wss) version for a host to be reached
// that way.
func (s *hstsStore) upgrade(u *url.URL) *url.URL {
	if u.Scheme != "http" && u.Scheme != "ws" || !s.secure(u.Hostname()) {
		return u
	}
	return secureURL(u)
}

// secureURL is u with https for http and wss for ws. An explicit port stays
// but for 80, which is the other scheme's 443.
func secureURL(u *url.URL) *url.URL {
	v := *u
	switch u.Scheme {
	case "http":
		v.Scheme = "https"
	case "ws":
		v.Scheme = "wss"
	}
	if h, ok := strings.CutSuffix(v.Host, ":80"); ok {
		v.Host = h
	}
	return &v
}

// encode and decode are for the profile. encode gives nothing but the
// version when that is still the one written.
func (s *hstsStore) encode(written int) (data []byte, empty bool, version int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.version == written {
		return nil, false, written
	}
	now := time.Now()
	keep := map[string]hstsHost{}
	for h, e := range s.hosts {
		if now.Before(e.Until) {
			keep[h] = e
		}
	}
	data, _ = json.Marshal(keep)
	return data, len(keep) == 0, s.version
}

func (s *hstsStore) decode(data []byte) {
	var hosts map[string]hstsHost
	if json.Unmarshal(data, &hosts) != nil || hosts == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hosts = hosts
}

// hstsTransport notes what the responses that arrive from the network ask.
type hstsTransport struct {
	next  http.RoundTripper
	store *hstsStore
}

func (t *hstsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}
	res, err := next.RoundTrip(req)
	if err == nil {
		t.store.note(req.URL, res.Header)
	}
	return res, err
}
