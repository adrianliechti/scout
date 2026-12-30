package browser

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Make a private root and a server certificate it signs for the loopback
// IP. The same endpoint reached as "localhost" has a name mismatch.
func testServerCA(t *testing.T, until time.Time) (*x509.Certificate, tls.Certificate) {
	t.Helper()
	makeCert := func(template *x509.Certificate, parent *tls.Certificate) tls.Certificate {
		t.Helper()
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		template.NotBefore = time.Now().Add(-24 * time.Hour)
		if parent == nil {
			parent = &tls.Certificate{Leaf: template, PrivateKey: key}
		}
		der, err := x509.CreateCertificate(rand.Reader, template, parent.Leaf, &key.PublicKey, parent.PrivateKey)
		if err != nil {
			t.Fatal(err)
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}
	}
	root := makeCert(&x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Local CA"},
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
		NotAfter: time.Now().Add(48 * time.Hour),
	}, nil)
	leaf := makeCert(&x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "Site"}, NotAfter: until,
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature,
	}, &root)
	return root.Leaf, leaf
}

func certificateFailure(t *testing.T, b *Browser, addr string) CertificateException {
	t.Helper()
	resp, err := b.Client().Get(addr)
	if err == nil {
		resp.Body.Close()
		t.Fatalf("unexpectedly trusted %s", addr)
	}
	failure, ok := errors.AsType[*CertificateError](err)
	if _, tlsErr := errors.AsType[*tls.CertificateVerificationError](err); !ok || !tlsErr {
		t.Fatalf("want a certificate error, got %v", err)
	}
	return failure.CertificateException
}

func TestTLSConfig(t *testing.T) {
	root, leaf := testServerCA(t, time.Now().Add(time.Hour))
	oldRoot, expired := testServerCA(t, time.Now().Add(-time.Hour))
	server := func(cert tls.Certificate) *httptest.Server {
		s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Upgrade") == "websocket" {
				w.Header().Set("Connection", "Upgrade")
				w.Header().Set("Upgrade", "websocket")
				w.Header().Set("Sec-WebSocket-Accept", wsAcceptKey(r.Header.Get("Sec-WebSocket-Key")))
				w.WriteHeader(http.StatusSwitchingProtocols)
				return
			}
			io.WriteString(w, "<title>Trusted</title>")
		}))
		s.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
		s.EnableHTTP2 = true
		s.StartTLS()
		t.Cleanup(s.Close)
		return s
	}
	good, old := server(leaf), server(expired)
	plain := New(Options{})
	defer plain.Close()
	certificateFailure(t, plain, good.URL)
	opts := Options{TLS: TLSConfig{AdditionalCAs: []*x509.Certificate{root, oldRoot}}}
	b := New(opts)
	defer b.Close()
	resp, err := b.Client().Get(good.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(resp.TLS.VerifiedChains) == 0 || len(resp.TLS.VerifiedChains[0]) < 2 || !resp.TLS.VerifiedChains[0][1].Equal(root) {
		t.Fatal("added CA did not verify the server chain")
	}
	_, port, _ := net.SplitHostPort(good.Listener.Addr().String())
	other := "https://localhost:" + port
	mismatch := certificateFailure(t, b, other)
	certificateFailure(t, b, old.URL)
	b.AcceptCertificate(mismatch)
	p := b.NewPage()
	if err := p.Navigate(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	// The same CA and exception apply to secure WebSocket handshakes.
	for _, origin := range []string{good.URL, other} {
		u, _ := url.Parse(origin)
		u.Scheme = "wss"
		conn, _, _, err := p.wsHandshake(t.Context(), u, nil, origin)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
	}
	// Neither the default trust store nor the embedder's configuration
	// inherits a user approval.
	again := New(b.Options())
	defer again.Close()
	certificateFailure(t, again, other)
	certificateFailure(t, plain, good.URL)
}

func TestCertificateExceptionScope(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Strict-Transport-Security", "max-age=1000")
		w.Header().Set("Set-Cookie", "id=1; Secure")
		io.WriteString(w, r.Header.Get("Cookie"))
	}))
	defer s.Close()
	other := httptest.NewTLSServer(http.NotFoundHandler())
	defer other.Close()
	_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
	_, otherPort, _ := net.SplitHostPort(other.Listener.Addr().String())
	local := "https://localhost:" + port
	b := New(Options{})
	defer b.Close()
	ex := certificateFailure(t, b, local)
	if ex.Host != "localhost:"+port || ex.Fingerprint != sha256.Sum256(s.Certificate().Raw) {
		t.Fatalf("wrong exception: %+v", ex)
	}
	b.AcceptCertificate(ex)
	for _, want := range []string{"", "id=1"} {
		resp, err := b.Client().Get(local + "/asset")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || string(body) != want {
			t.Fatalf("cookie = %q, %v, want %q", body, err, want)
		}
	}
	// Same certificate, different hostname or port.
	certificateFailure(t, b, s.URL)
	certificateFailure(t, b, "https://localhost:"+otherPort)
	if b.hsts.secure("localhost") {
		t.Fatal("learned HSTS from an unverified connection")
	}
	u, _ := url.Parse(local)
	b.hsts.note(u, http.Header{"Strict-Transport-Security": {"max-age=1000"}})
	resp, err := b.Client().Get(local)
	if err == nil {
		resp.Body.Close()
		t.Fatal("exception overrode HSTS")
	}
	if _, ok := errors.AsType[*CertificateError](err); ok {
		t.Fatal("offered an exception for an HSTS site")
	}
}

func TestCertificateChange(t *testing.T) {
	root, next := testServerCA(t, time.Now().Add(time.Hour))
	_, former := testServerCA(t, time.Now().Add(time.Hour))
	var active atomic.Pointer[tls.Certificate]
	active.Store(&former)
	var hits atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Connection", "close")
		io.Copy(w, r.Body)
	}))
	// An IP address sends no SNI, so use GetConfigForClient on the server.
	srv.TLS = &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return &tls.Config{Certificates: []tls.Certificate{*active.Load()}}, nil
	}}
	srv.StartTLS()
	defer srv.Close()
	ex := CertificateException{Host: srv.Listener.Addr().String(), Fingerprint: sha256.Sum256(former.Leaf.Raw)}
	cfg := TLSConfig{Exceptions: []CertificateException{ex}}
	b := New(Options{TLS: cfg})
	defer b.Close()
	check := func(b *Browser) {
		t.Helper()
		resp, err := b.Client().Post(srv.URL, "text/plain", strings.NewReader("request"))
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || string(data) != "request" {
			t.Fatalf("response %q, %v", data, err)
		}
	}
	check(b)
	active.Store(&next)
	changed := certificateFailure(t, b, srv.URL)
	if changed.Fingerprint != sha256.Sum256(next.Leaf.Raw) || hits.Load() != 1 {
		t.Fatal("accepted a new certificate without asking")
	}
	b.AcceptCertificate(changed)
	check(b)
	// A replacement that validates normally needs no exception. Its
	// request body must arrive once even on the first new connection.
	cfg.AdditionalCAs = []*x509.Certificate{root}
	trusted := New(Options{TLS: cfg})
	defer trusted.Close()
	check(trusted)
	if hits.Load() != 3 {
		t.Fatalf("server received %d requests", hits.Load())
	}
}
