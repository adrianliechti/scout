package browser

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"strings"
	"sync"
)

// TLSConfig configures a Browser's HTTPS and secure WebSocket connections.
// The zero value uses the system's trusted roots and no exceptions.
type TLSConfig struct {
	// AdditionalCAs adds trusted roots to the system roots. Certificates
	// issued by them still have to match the host and be valid.
	AdditionalCAs []*x509.Certificate
	// Exceptions supplies initial approvals, one per host and port.
	// Browser.AcceptCertificate never writes back to this list.
	Exceptions []CertificateException
}

func (c TLSConfig) configure(tr *http.Transport) {
	if tr.TLSClientConfig == nil {
		tr.TLSClientConfig = new(tls.Config)
	}
	if len(c.AdditionalCAs) == 0 {
		return
	}
	roots := tr.TLSClientConfig.RootCAs
	if roots != nil {
		roots = roots.Clone()
	} else if roots, _ = x509.SystemCertPool(); roots == nil {
		roots = x509.NewCertPool()
	}
	for _, ca := range c.AdditionalCAs {
		if ca != nil {
			roots.AddCert(ca)
		}
	}
	tr.TLSClientConfig.RootCAs = roots
}

// CertificateException approves one HTTPS server certificate. Host is
// the URL's host including any non-default port, e.g. "router.local:8443".
// Fingerprint is the SHA-256 digest of the leaf certificate's DER bytes.
type CertificateException struct {
	Host        string
	Fingerprint [sha256.Size]byte
}

// CertificateError wraps a TLS verification failure for which the browser
// can offer an exception. Host can be the destination of a redirect.
type CertificateError struct {
	CertificateException
	err error
}

func (e *CertificateError) Error() string { return e.err.Error() }
func (e *CertificateError) Unwrap() error { return e.err }

// The default client keeps a separate connection pool for each exception.
// The normal transport, including its certificate checks, never changes.
type tlsTransport struct {
	base *http.Transport
	next http.RoundTripper
	jar  *CookieJar
	hsts *hstsStore
	b    *Browser

	mu      sync.RWMutex
	allowed map[string]*http.Transport // nil after Close
}

func certificateHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(host), ":443")
}

func (t *tlsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" {
		return t.next.RoundTrip(req)
	}
	host := certificateHost(req.URL.Host)
	t.mu.RLock()
	tr := t.allowed[host]
	t.mu.RUnlock()
	if tr != nil && t.allowsException(req) {
		// Keep cookies and content decoding, but neither cache an
		// unverified response across runs nor learn HSTS from it.
		cr, _ := req.Context().Value(cacheCtxKey{}).(cacheRequest)
		res, err := cr.bypass(req, &siteDataTransport{&cookieTransport{next: codingTransport{tr}, jar: t.jar}, t.b})
		if !errors.Is(err, errCertificateChanged) {
			return res, err
		}
		// The peer changed before any HTTP bytes were sent. Let the
		// ordinary TLS verifier check its new certificate from scratch.
		t.mu.Lock()
		if t.allowed[host] == tr {
			delete(t.allowed, host)
		}
		t.mu.Unlock()
		tr.CloseIdleConnections()
		if req.Body != nil && req.Body != http.NoBody {
			if req.GetBody == nil {
				return nil, err
			}
			req = req.Clone(req.Context())
			if req.Body, err = req.GetBody(); err != nil {
				return nil, err
			}
		}
	}
	res, err := t.next.RoundTrip(req)
	if err == nil {
		return res, nil
	}
	failure, ok := errors.AsType[*tls.CertificateVerificationError](err)
	if !ok || len(failure.UnverifiedCertificates) == 0 || !t.allowsException(req) {
		return nil, err
	}
	sum := sha256.Sum256(failure.UnverifiedCertificates[0].Raw)
	return nil, &CertificateError{CertificateException{Host: host, Fingerprint: sum}, err}
}

func (t *tlsTransport) allowsException(req *http.Request) bool {
	if t.hsts.secure(req.URL.Hostname()) {
		return false
	}
	// net/http uses the same TLS config for an HTTPS proxy and the
	// destination. Never make a site's exception apply to a proxy.
	if t.base.Proxy != nil {
		if proxy, e := t.base.Proxy(req); e != nil || proxy != nil && proxy.Scheme == "https" {
			return false
		}
	}
	return true
}

var errCertificateChanged = errors.New("the server certificate changed")

// AcceptCertificate adds a user-approved exception to this Browser's TLS
// configuration until Close. It does not change a caller-supplied transport.
func (b *Browser) AcceptCertificate(e CertificateException) {
	if b.transport != nil {
		b.transport.allow(e)
	}
}

func (t *tlsTransport) allow(e CertificateException) {
	host := certificateHost(e.Host)
	tr := t.base.Clone()
	// Replace chain and hostname verification only in this host's pool,
	// with a check of the exact leaf the user saw, on every handshake.
	tr.TLSClientConfig.InsecureSkipVerify = true
	tr.TLSClientConfig.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 || sha256.Sum256(cs.PeerCertificates[0].Raw) != e.Fingerprint {
			return errCertificateChanged
		}
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.allowed == nil {
		return
	}
	if old := t.allowed[host]; old != nil {
		old.CloseIdleConnections()
	}
	t.allowed[host] = tr
}

func (t *tlsTransport) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, tr := range t.allowed {
		tr.CloseIdleConnections()
	}
	t.allowed = nil
	t.base.CloseIdleConnections()
}
