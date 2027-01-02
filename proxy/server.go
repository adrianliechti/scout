// Package proxy isolates a person's browser from the web. The browser is
// set up with it as its HTTP proxy and trusts its CA, but the proxy forwards
// nothing: a Scout tab on the proxy's side loads, runs and lays out the page.
// What the browser gets in place of the site's response is a page of the
// proxy's own, the viewer (web/viewer.html), which shows the pixels the tab
// paints and sends the user's input back, over a WebSocket.
//
// So no byte of a site reaches the browser but as pixels, and as the text of
// titles, addresses and dialogs: no HTML, script, font, picture or video for
// it to parse. Requests other than for pages are refused. The devices of the
// user's computer don't exist for pages, and its clipboard only as far as
// Options let it.
//
// The user browses as always. The viewer is at the site's own address, which
// the tab's navigations move on in the browser's history, and every tab of
// the browser is one of Scout's (tab.go). A browser has a profile on the
// proxy, with the sites' cookies and storage (profile.go), which a cookie of
// the proxy's ties it to (session.go).
package proxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// Options configures a Server.
type Options struct {
	// Dir keeps the CA and its private key, the key that signs session
	// tokens, and the profiles. Who reads it can impersonate any site to
	// the browsers that trust the CA, and any user to the sites.
	Dir string
	// Browser are the options of the profiles' browsers. The proxy sets
	// what makes them a user's: Cache, Storage, TimeZone and Languages;
	// and Hooks, Download and FilePicker for its limits.
	Browser browser.Options
	// Copy lets what the user copies in a page reach the clipboard of their
	// computer, as text. Without it they can paste it into pages of their
	// profile only.
	Copy bool
	// Paste lets the user paste the text on their computer's clipboard into
	// pages. Pages never read it by themselves.
	Paste bool
	// Local lets pages connect to the proxy's own computer and its link:
	// loopback addresses and 169.254.0.0/16, where clouds serve the
	// computer's credentials. Other private networks are always open to
	// them, as in any browser.
	Local bool
	// Idle is how long a profile's browser goes on without a tab, which is
	// how long session cookies last (default 24 hours).
	Idle time.Duration
	// Expire is how long the profile of a browser that does not come back
	// is kept (default 30 days).
	Expire time.Duration
	Logger *slog.Logger
}

// Server is an isolating proxy.
type Server struct {
	opts    Options
	log     *slog.Logger
	ca      *authority
	signer  signer
	tunnels *tunnels

	untrusted sync.Once // a browser refused the CA

	mu       sync.Mutex
	profiles map[string]*profile // those with a browser, by ID
	closed   bool
}

// New opens a proxy, with the CA and the profiles in opts.Dir.
func New(opts Options) (*Server, error) {
	if opts.Idle == 0 {
		opts.Idle = 24 * time.Hour
	}
	if opts.Expire == 0 {
		opts.Expire = 30 * 24 * time.Hour
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if err := os.MkdirAll(opts.Dir, 0o700); err != nil {
		return nil, err
	}
	ca, err := openAuthority(opts.Dir)
	if err != nil {
		return nil, err
	}
	key, err := openSigner(opts.Dir)
	if err != nil {
		return nil, err
	}
	s := &Server{opts: opts, log: opts.Logger, ca: ca, signer: key, tunnels: newTunnels(), profiles: map[string]*profile{}}
	s.expireProfiles()
	return s, nil
}

// CertificatePEM is the certificate of the CA that browsers have to trust.
func (s *Server) CertificatePEM() []byte { return s.ca.pem() }

// Fingerprint is the SHA-256 fingerprint of that certificate.
func (s *Server) Fingerprint() string { return s.ca.fingerprint() }

type connKey struct{}

// Serve serves browsers on ln until ctx is done. They may speak HTTP to the
// proxy, or HTTPS, with a certificate of its CA for the name they know it by.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	inContext := func(ctx context.Context, c net.Conn) context.Context { return context.WithValue(ctx, connKey{}, c) }
	quiet := slog.NewLogLogger(s.log.Handler(), slog.LevelDebug)
	outer := &http.Server{Handler: http.HandlerFunc(s.serveProxy), ConnContext: inContext, ReadHeaderTimeout: 10 * time.Second, ErrorLog: quiet}
	inner := &http.Server{Handler: http.HandlerFunc(s.serveTunnel), ConnContext: inContext, ReadHeaderTimeout: 30 * time.Second, ErrorLog: quiet}
	stop := context.AfterFunc(ctx, func() {
		_ = outer.Close()
		_ = inner.Close()
	})
	defer stop()
	expire := time.NewTicker(time.Hour)
	defer expire.Stop()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-expire.C:
				s.expireProfiles()
			}
		}
	}()
	go func() { _ = inner.Serve(s.tunnels) }()
	err := outer.Serve(sniffListener{ln, func(c net.Conn) net.Conn {
		return &sniffConn{Conn: c, r: bufio.NewReader(c), ca: s.ca, failed: s.refusedCA}
	}})
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

// Close closes all tabs and writes the profiles. Call it once Serve has
// returned.
func (s *Server) Close() {
	_ = s.tunnels.Close()
	s.mu.Lock()
	s.closed = true
	var open []*profile
	for _, p := range s.profiles {
		open = append(open, p)
	}
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, p := range open {
		wg.Go(p.close)
	}
	wg.Wait()
}

func (s *Server) closing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// refusedCA tells, once, that a browser does not trust the CA, which shows
// in the browser as an error of every site.
func (s *Server) refusedCA(err error) {
	s.log.Debug("TLS handshake failed", "err", err)
	if text := err.Error(); strings.Contains(text, "unknown certificate") || strings.Contains(text, "bad certificate") {
		s.untrusted.Do(func() {
			s.log.Warn("a browser does not trust the proxy's CA: import it there", "fingerprint", s.Fingerprint())
		})
	}
}

// serveProxy serves the requests to the proxy itself.
func (s *Server) serveProxy(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodConnect:
		s.connect(w, r)
	case r.URL.Scheme == "http":
		s.serveSite(w, r, newOrigin("http", r.URL.Host))
	case r.URL.IsAbs():
		http.Error(w, "unsupported scheme", http.StatusBadRequest)
	default:
		s.serveHome(w, r)
	}
}

// connect answers CONNECT: what the browser takes for a tunnel to the site
// ends here.
func (s *Server) connect(w http.ResponseWriter, r *http.Request) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || host == "" || port == "" {
		http.Error(w, "bad host", http.StatusBadRequest)
		return
	}
	conn, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		conn.Close()
		return
	}
	s.tunnels.add(&sniffConn{Conn: conn, r: buf.Reader, target: net.JoinHostPort(strings.ToLower(host), port), ca: s.ca, failed: s.refusedCA})
}

// serveTunnel serves the requests inside a tunnel.
func (s *Server) serveTunnel(w http.ResponseWriter, r *http.Request) {
	conn := r.Context().Value(connKey{}).(*sniffConn)
	scheme := "http"
	if conn.secure {
		scheme = "https"
	}
	o := newOrigin(scheme, conn.target)
	if r.URL.IsAbs() || newOrigin(scheme, r.Host) != o {
		http.Error(w, "the request is not for "+o.host, http.StatusMisdirectedRequest)
		return
	}
	s.serveSite(w, r, o)
}
