package proxy

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout"
	"github.com/adrianliechti/scout/browser"
)

// profile is what the proxy keeps for one of the users' browsers: a Scout
// browser with its cookies and storage, and the tabs open in it. On disk, in
// profiles/ID, are the HTTP cache and what the sites stored, from which a
// browser comes back after a while or a restart of the proxy.
type profile struct {
	s       *Server
	id      string
	browser *browser.Browser
	files   []io.Closer

	// of Server.mu:
	users  int         // tabs, and those opening
	idle   *time.Timer // closes the browser
	closed chan struct{}
	ending bool

	mu     sync.Mutex
	tabs   map[string]*tab // by ID
	pages  map[string]*tab // by engine.Tab.PageID
	claims []*claim
	active *tab // the one that last had input
	// What the user copied last, in a page or, as the pages were told with a
	// paste, on their computer.
	copied browser.ClipboardItem
	pasted string
}

// A claim is a page that the next viewer at url shows: the browser is on its
// way there, to another site or in a new tab, for a tab of Scout's.
type claim struct {
	url   string
	until time.Time
	tab   *tab                     // its page is there already
	open  *browser.WindowOpenEvent // the page opens it, from opener
	from  *tab
}

const (
	claimTime = 30 * time.Second
	// (the time zones and languages of a browser are few)
	maxLanguages = 16
)

var errClosed = errors.New("the proxy is closing")

func (s *Server) profileDir(id string) string { return filepath.Join(s.opts.Dir, "profiles", id) }

// client is what a profile has of the user's browser, for pages to look and
// behave as they do there. Its first tab tells.
type client struct {
	userAgent, zone string
	languages       []string
}

// identity returns Scout's user agent for the computer of the one given: the
// keyboard shortcuts of a page depend on it.
func identity(userAgent string) string {
	for _, p := range [][2]string{{"Windows", "Windows NT 10.0"}, {"Mac OS X", "Macintosh"}, {"Linux", "X11; Linux x86_64"}, {"CrOS", "X11; Linux x86_64"}} {
		if strings.Contains(userAgent, p[0]) {
			return "Mozilla/5.0 (" + p[1] + ") " + scout.UserAgentProducts
		}
	}
	return scout.UserAgent
}

// acquire returns the profile, for a tab: release it when that closes.
func (s *Server) acquire(id string, c client) (*profile, error) {
	for {
		s.mu.Lock()
		p := s.profiles[id]
		if p != nil && p.ending {
			s.mu.Unlock()
			<-p.closed // (its files are still being written)
			continue
		}
		defer s.mu.Unlock()
		if s.closed {
			return nil, errClosed
		}
		if p == nil {
			var err error
			if p, err = s.openProfile(id, c); err != nil {
				return nil, err
			}
			s.profiles[id] = p
		}
		p.users++
		p.idle.Stop()
		return p, nil
	}
}

func (s *Server) openProfile(id string, c client) (*profile, error) {
	p := &profile{s: s, id: id, tabs: map[string]*tab{}, pages: map[string]*tab{}, closed: make(chan struct{})}
	dir := s.profileDir(id)
	open := func(name string) (browser.CacheFS, error) {
		files, err := browser.DirCache(filepath.Join(dir, name))
		if c, ok := files.(io.Closer); ok && err == nil {
			p.files = append(p.files, c)
		}
		return files, err
	}
	cache, err := open("cache")
	if err != nil {
		return nil, err
	}
	storage, err := open("storage")
	if err != nil {
		p.closeFiles()
		return nil, err
	}
	now := time.Now()
	_ = os.Chtimes(dir, now, now) // (expireProfiles)

	opts := s.opts.Browser
	opts.Cache, opts.Storage = cache, storage
	opts.LoadImages, opts.LoadFonts = true, true
	if opts.UserAgent == "" {
		opts.UserAgent = identity(c.userAgent)
	}
	if opts.TimeZone == "" && browser.CheckTimeZone(c.zone) == nil {
		opts.TimeZone = c.zone
	}
	if len(opts.Languages) == 0 {
		opts.Languages = c.languages[:min(len(c.languages), maxLanguages)]
	}
	p.limit(&opts)
	p.browser = browser.New(opts)
	p.idle = time.AfterFunc(s.opts.Idle, func() { p.end(false) })
	s.log.Debug("profile opened", "profile", id)
	return p, nil
}

// limit keeps what pages do off the user's computer, and off the proxy's.
func (p *profile) limit(opts *browser.Options) {
	if !p.s.opts.Local {
		opts.Hooks.Connect = func(addr netip.AddrPort) error {
			if localAddress(addr.Addr()) {
				return errors.New("pages can't connect to the proxy's own computer")
			}
			return nil
		}
	}
	opts.Hooks.Request = func(r browser.RequestInfo) error {
		if r.URL.Scheme == "file" {
			return errors.New("pages can't read the proxy's own files")
		}
		return nil
	}
	// The browser would ignore a download. Take it, to tell the user.
	refused := errors.New("downloads are turned off")
	opts.Download = func(context.Context, browser.Download) error { return refused }
	opts.Hooks.Download = func(d browser.DownloadInfo) error {
		p.tabOf(d.Source.PageID).notice("Downloads are turned off: “" + cut(d.Name, 80) + "” was not saved.")
		return refused
	}
	opts.FilePicker = func(context.Context, browser.FilePickerOptions) ([]browser.InputFile, error) {
		p.tabOf("").notice("Uploads are turned off: pages can’t get files of your computer.")
		return nil, nil
	}
}

// tabOf returns the tab with the page, or the one the user is at.
func (p *profile) tabOf(page string) *tab {
	p.mu.Lock()
	defer p.mu.Unlock()
	if t := p.pages[page]; t != nil {
		return t
	}
	return p.active
}

// release gives a tab's hold of the profile back.
func (p *profile) release() {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	if p.users--; p.users == 0 && !p.ending {
		p.idle.Reset(p.s.opts.Idle)
	}
}

// close closes the profile's tabs and its browser.
func (p *profile) close() {
	p.mu.Lock()
	var tabs []*tab
	for _, t := range p.tabs {
		tabs = append(tabs, t)
	}
	p.mu.Unlock()
	for _, t := range tabs {
		t.close()
	}
	p.end(true)
}

// end closes the browser, unless a tab opened meanwhile.
func (p *profile) end(always bool) {
	p.s.mu.Lock()
	if p.ending || p.users > 0 && !always {
		p.s.mu.Unlock()
		return
	}
	p.ending = true
	p.idle.Stop()
	p.s.mu.Unlock()
	p.browser.Close() // (writes what is stored)
	p.closeFiles()
	now := time.Now()
	_ = os.Chtimes(p.s.profileDir(p.id), now, now)
	p.s.mu.Lock()
	delete(p.s.profiles, p.id)
	p.s.mu.Unlock()
	close(p.closed)
	p.s.log.Debug("profile closed", "profile", p.id)
}

func (p *profile) closeFiles() {
	for _, f := range p.files {
		_ = f.Close()
	}
}

// expireProfiles removes the profiles of browsers that did not come back:
// private windows leave one behind each.
func (s *Server) expireProfiles() {
	dirs, _ := os.ReadDir(s.profileDir(""))
	for _, d := range dirs {
		info, err := d.Info()
		if err != nil || !validID(d.Name()) || time.Since(info.ModTime()) < s.opts.Expire {
			continue
		}
		s.mu.Lock()
		if s.profiles[d.Name()] == nil { // (holding the lock: it doesn't open meanwhile)
			if err := os.RemoveAll(s.profileDir(d.Name())); err != nil {
				s.log.Warn("cannot remove an expired profile", "err", err)
			}
		}
		s.mu.Unlock()
	}
}

// expect has the next viewer at c.url show what c says.
func (p *profile) expect(c *claim) {
	c.until = time.Now().Add(claimTime)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.claims = append(p.claims, c)
}

// claimed returns what a new viewer at u is to show, if anything.
func (p *profile) claimed(u string) *claim {
	p.mu.Lock()
	defer p.mu.Unlock()
	var found *claim
	rest := p.claims[:0]
	for _, c := range p.claims {
		switch {
		case time.Now().After(c.until):
		case found == nil && c.url == u:
			found = c
		default:
			rest = append(rest, c)
		}
	}
	clear(p.claims[len(rest):])
	p.claims = rest
	return found
}

// copy keeps what the user copied in a page.
func (p *profile) copy(item browser.ClipboardItem) {
	p.mu.Lock()
	p.copied = item
	p.mu.Unlock()
}

// paste returns what a paste gives a page. text is what is on the clipboard
// of the user's computer, if they may paste that: it counts if it is new
// there, else what they copied in a page since.
func (p *profile) paste(text string) browser.ClipboardItem {
	p.mu.Lock()
	defer p.mu.Unlock()
	if text != "" && text != p.pasted {
		p.pasted = text
		p.copied = browser.ClipboardItem{"text/plain": []byte(text)}
	}
	return p.copied
}

// has reports whether raw is an address of o's.
func (o origin) has(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && newOrigin(u.Scheme, u.Host) == o
}
