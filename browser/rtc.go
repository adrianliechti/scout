package browser

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/hex"
	"math/big"
	"strings"
	"time"

	"github.com/adrianliechti/scout/js"
)

// WebRTC's certificates (rtc.js). A peer connection's DTLS certificate,
// and one from RTCPeerConnection.generateCertificate, is what Chrome
// makes: a self-signed X.509 certificate for "WebRTC" (an ECDSA P-256 key
// unless an RSA one is asked for), valid from a day ago, whose SHA-256
// fingerprint the SDP and the statistics show.

// rtcName is the DER of Chrome's subject and issuer, CN=WebRTC as a
// UTF8String.
var rtcName = func() []byte {
	type atv struct {
		Type  asn1.ObjectIdentifier
		Value string `asn1:"utf8"`
	}
	type atvSET []atv
	b, err := asn1.Marshal([]atvSET{{{asn1.ObjectIdentifier{2, 5, 4, 3}, "WebRTC"}}})
	if err != nil {
		panic(err)
	}
	return b
}()

// rtcCertificate makes a certificate valid until expires: with an RSA
// key of rsaBits bits, else ECDSA P-256. It returns the DER and the
// fingerprint ("AB:CD:...").
func rtcCertificate(rsaBits int, expires time.Time) ([]byte, string, crypto.Signer, error) {
	var key crypto.Signer
	var err error
	if rsaBits > 0 {
		key, err = rsa.GenerateKey(rand.Reader, rsaBits)
	} else {
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	}
	if err != nil {
		return nil, "", nil, err
	}
	serial := make([]byte, 8)
	if _, err := rand.Read(serial); err != nil {
		return nil, "", nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: new(big.Int).SetBytes(serial),
		RawSubject:   rtcName,
		NotBefore:    now.Add(-24 * time.Hour),
		NotAfter:     expires,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return nil, "", nil, err
	}
	sum := sha256.Sum256(der)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	var fp strings.Builder
	for i := 0; i < len(h); i += 2 {
		if i > 0 {
			fp.WriteByte(':')
		}
		fp.WriteString(h[i : i+2])
	}
	return der, fp.String(), key, nil
}

// installRTCNatives adds rtcCertificate(rsaBits, expiresMs) for rtc.js:
// [der (Uint8Array), fingerprint, opaque key handle], or null on failure.
func (c *Context) installRTCNatives(n *js.Object) {
	vm := c.realm()
	network, capture := c.page.b.opts.mediaAccess()
	keys := new(js.ObjectMap[crypto.Signer])
	_ = n.Set("rtcCertificate", newFn(vm, "rtcCertificate", func(call *js.Call) (js.Value, error) {
		bits := int(toInt(call.Arg(0)))
		if bits < 0 || bits > 8192 {
			return js.Null, nil
		}
		expires := time.UnixMilli(toInt(call.Arg(1)))
		der, fp, key, err := rtcCertificate(bits, expires)
		if err != nil {
			return js.Null, nil
		}
		handle := vm.NewObject()
		if network != nil {
			keys.Set(handle, key)
		}
		return vm.NewArray(vm.NewUint8Array(der).Value(), js.Str(fp), handle.Value()).Value(), nil
	}))
	if c.worker == nil && (network != nil || capture != nil) {
		sources := new(js.ObjectMap[*rtcMediaRef])
		c.installRTCPlayback(n, sources)
		c.installRTCRecorder(n, sources)
		if network != nil {
			c.installRTCNetwork(n, keys, sources, network)
		}
		if capture != nil {
			c.installRTCCapture(n, sources, capture)
		}
	}
}
