// Package rtcdtls negotiates media keys over DTLS 1.2 for WebRTC. The
// caller authenticates the peer by the SHA-256 fingerprint in signaling.
// Cryptographic primitives come from the Go standard library.
package rtcdtls

import (
	"bytes"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

const (
	dtls12 = 0xfefd
	suite  = 0xc02b // TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256

	recordCCS       = 20
	recordAlert     = 21
	recordHandshake = 22

	clientHello       = 1
	serverHello       = 2
	helloVerify       = 3
	certificate       = 11
	serverKeyExchange = 12
	certificateReq    = 13
	serverHelloDone   = 14
	certificateVerify = 15
	clientKeyExchange = 16
	finished          = 20
)

// Endpoint is an already selected ICE datagram path. DTLS records are sent
// only to the nominated peer.
type Endpoint interface {
	Read(context.Context) ([]byte, error)
	Write([]byte) error
}

// KeyingMaterial is for SRTP_AES128_CM_HMAC_SHA1_80 (RFC 5764).
type KeyingMaterial struct {
	LocalKey, RemoteKey   [16]byte
	LocalSalt, RemoteSalt [14]byte
}

type Config struct {
	Certificate []byte
	PrivateKey  crypto.Signer
	Fingerprint [32]byte
}

type incomingHandshake struct {
	kind     byte
	body     []byte
	present  []bool
	received int
}

type client struct {
	endpoint Endpoint
	cfg      Config
	random   [32]byte
	server   [32]byte
	remote   *ecdsa.PublicKey
	public   *ecdh.PublicKey
	proof    []byte

	epochSequence [2]uint64
	writeAEAD     cipher.AEAD
	readAEAD      cipher.AEAD
	writeIV       []byte
	readIV        []byte

	incoming   map[uint16]*incomingHandshake
	readSeq    uint16
	writeSeq   uint16
	transcript []byte
	flight     [][]byte
}

// Connect completes an active DTLS handshake and exports its SRTP keys.
// A successful return requires both the pin and authenticated Finished.
func Connect(ctx context.Context, endpoint Endpoint, config Config) (KeyingMaterial, error) {
	return negotiate(ctx, endpoint, config, true)
}

// Accept completes the passive side of a DTLS handshake on a nominated
// ICE path. ICE has already authenticated the path, so no cookie exchange
// is needed here.
func Accept(ctx context.Context, endpoint Endpoint, config Config) (KeyingMaterial, error) {
	return negotiate(ctx, endpoint, config, false)
}

func negotiate(ctx context.Context, endpoint Endpoint, config Config, active bool) (KeyingMaterial, error) {
	if _, ok := config.PrivateKey.(*ecdsa.PrivateKey); !ok || len(config.Certificate) == 0 {
		return KeyingMaterial{}, errors.New("DTLS requires an ECDSA certificate and key")
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	c := &client{endpoint: endpoint, cfg: config, incoming: make(map[uint16]*incomingHandshake)}
	var err error
	if active {
		rand.Read(c.random[:])
		err = c.handshake(ctx)
	} else {
		rand.Read(c.server[:])
		err = c.accept(ctx)
	}
	if err != nil {
		return KeyingMaterial{}, err
	}
	randoms := append(bytes.Clone(c.random[:]), c.server[:]...)
	exported := tlsPRF(c.proof, "EXTRACTOR-dtls_srtp", randoms, 60)
	c.proof = nil
	var keys KeyingMaterial
	copy(keys.LocalKey[:], exported[:16])
	copy(keys.RemoteKey[:], exported[16:32])
	copy(keys.LocalSalt[:], exported[32:46])
	copy(keys.RemoteSalt[:], exported[46:60])
	if !active {
		keys.LocalKey, keys.RemoteKey = keys.RemoteKey, keys.LocalKey
		keys.LocalSalt, keys.RemoteSalt = keys.RemoteSalt, keys.LocalSalt
	}
	return keys, nil
}

func (c *client) handshake(ctx context.Context) error {
	if err := c.sendHello(nil); err != nil {
		return err
	}
	hello, err := c.next(ctx)
	if err != nil {
		return err
	}
	if hello.kind == helloVerify {
		if len(hello.body) < 3 || len(hello.body) != 3+int(hello.body[2]) {
			return errors.New("malformed DTLS cookie")
		}
		c.transcript = nil
		if err := c.sendHello(hello.body[3:]); err != nil {
			return err
		}
		hello, err = c.next(ctx)
		if err != nil {
			return err
		}
	}
	if hello.kind != serverHello || !c.parseServerHello(hello.body) {
		return errors.New("server did not negotiate DTLS 1.2, EMS and SRTP")
	}
	c.appendIncoming(hello)
	for _, step := range []struct {
		kind byte
		read func([]byte) error
	}{
		{certificate, c.readCertificate},
		{serverKeyExchange, c.readKeyExchange},
		{certificateReq, requireECDSA},
		{serverHelloDone, emptyHandshake},
	} {
		message, err := c.next(ctx)
		if err != nil {
			return err
		}
		if message.kind != step.kind {
			return fmt.Errorf("unexpected DTLS handshake message %d (expected %d)", message.kind, step.kind)
		}
		if err := step.read(message.body); err != nil {
			return err
		}
		c.appendIncoming(message)
	}
	if err := c.sendAuthentication(); err != nil {
		return err
	}
	message, err := c.next(ctx)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(c.transcript)
	expected := tlsPRF(c.proof, "server finished", hash[:], 12)
	if message.kind != finished || !hmac.Equal(message.body, expected) {
		return errors.New("invalid DTLS Finished")
	}
	return nil
}

func (c *client) sendHello(cookie []byte) error {
	body := binary.BigEndian.AppendUint16(nil, dtls12)
	body = append(body, c.random[:]...)
	body = append(body, 0, byte(len(cookie)))
	body = append(body, cookie...)
	body = binary.BigEndian.AppendUint16(body, 2)
	body = binary.BigEndian.AppendUint16(body, suite)
	body = append(body, 1, 0)
	extensions := []byte{
		0, 10, 0, 4, 0, 2, 0, 23, // named curve: secp256r1
		0, 11, 0, 2, 1, 0, // uncompressed EC points
		0, 13, 0, 4, 0, 2, 4, 3, // SHA-256 / ECDSA
		0, 14, 0, 5, 0, 2, 0, 1, 0, // use_srtp
		0, 23, 0, 0, // extended_master_secret
		0xff, 1, 0, 1, 0, // renegotiation_info (empty)
	}
	body = binary.BigEndian.AppendUint16(body, uint16(len(extensions)))
	body = append(body, extensions...)
	c.flight = [][]byte{c.record(recordHandshake, 0, c.outgoing(clientHello, body))}
	return c.send()
}

func (c *client) parseServerHello(body []byte) bool {
	if len(body) < 40 || binary.BigEndian.Uint16(body) != dtls12 {
		return false
	}
	copy(c.server[:], body[2:34])
	body = body[35+min(int(body[34]), len(body)-35):]
	if len(body) < 5 || binary.BigEndian.Uint16(body) != suite || body[2] != 0 ||
		int(binary.BigEndian.Uint16(body[3:])) != len(body)-5 {
		return false
	}
	var ems, srtp bool
	for body = body[5:]; len(body) > 0; {
		if len(body) < 4 {
			return false
		}
		kind, size := binary.BigEndian.Uint16(body), int(binary.BigEndian.Uint16(body[2:]))
		if len(body) < size+4 {
			return false
		}
		switch kind {
		case 14:
			srtp = !srtp && bytes.Equal(body[4:4+size], []byte{0, 2, 0, 1, 0})
		case 23:
			ems = !ems && size == 0
		}
		body = body[4+size:]
	}
	return srtp && ems
}

func (c *client) readCertificate(body []byte) error {
	if len(body) < 6 || uint24(body) != len(body)-3 {
		return errors.New("malformed DTLS certificate list")
	}
	size := uint24(body[3:])
	if size == 0 || size > len(body)-6 {
		return errors.New("malformed DTLS leaf certificate")
	}
	der := body[6 : 6+size]
	sum := sha256.Sum256(der)
	if !hmac.Equal(sum[:], c.cfg.Fingerprint[:]) {
		return errors.New("DTLS certificate does not match the SDP fingerprint")
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return err
	}
	key, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve.Params().Name != "P-256" {
		return errors.New("unsupported DTLS peer certificate key")
	}
	c.remote = key
	return nil
}

func (c *client) readKeyExchange(body []byte) error {
	if len(body) < 8 || !bytes.Equal(body[:3], []byte{3, 0, 23}) {
		return errors.New("unsupported DTLS ECDHE parameters")
	}
	end := 4 + int(body[3])
	if len(body) < end+4 || !bytes.Equal(body[end:end+2], []byte{4, 3}) ||
		int(binary.BigEndian.Uint16(body[end+2:])) != len(body)-end-4 {
		return errors.New("malformed DTLS ECDHE signature")
	}
	h := sha256.New()
	h.Write(c.random[:])
	h.Write(c.server[:])
	h.Write(body[:end])
	if !ecdsa.VerifyASN1(c.remote, h.Sum(nil), body[end+4:]) {
		return errors.New("invalid signature on DTLS ECDHE parameters")
	}
	key, err := ecdh.P256().NewPublicKey(body[4:end])
	c.public = key
	return err
}

func requireECDSA(data []byte) error {
	if len(data) < 5 || len(data) <= int(data[0]) ||
		!bytes.Contains(data[1:1+int(data[0])], []byte{64}) {
		return errors.New("DTLS peer did not request an ECDSA certificate")
	}
	return nil
}

func emptyHandshake(data []byte) error {
	if len(data) != 0 {
		return errors.New("malformed DTLS ServerHelloDone")
	}
	return nil
}

func (c *client) sendAuthentication() error {
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	secret, err := key.ECDH(c.public)
	if err != nil {
		return err
	}
	cert := append24(nil, len(c.cfg.Certificate)+3)
	cert = append24(cert, len(c.cfg.Certificate))
	cert = append(cert, c.cfg.Certificate...)
	public := key.PublicKey().Bytes()
	messages := [][]byte{
		c.outgoing(certificate, cert),
		c.outgoing(clientKeyExchange, append([]byte{byte(len(public))}, public...)),
	}
	hash := sha256.Sum256(c.transcript)
	if err := c.recordKeys(secret, hash, true); err != nil {
		return err
	}
	signature, err := c.cfg.PrivateKey.Sign(rand.Reader, hash[:], crypto.SHA256)
	if err != nil {
		return err
	}
	signed := binary.BigEndian.AppendUint16([]byte{4, 3}, uint16(len(signature)))
	messages = append(messages, c.outgoing(certificateVerify, append(signed, signature...)))
	c.flight = nil
	for _, msg := range messages {
		c.flight = append(c.flight, c.record(recordHandshake, 0, msg))
	}
	c.flight = append(c.flight, c.record(recordCCS, 0, []byte{1}))
	hash = sha256.Sum256(c.transcript)
	verify := tlsPRF(c.proof, "client finished", hash[:], 12)
	c.flight = append(c.flight, c.record(recordHandshake, 1, c.outgoing(finished, verify)))
	return c.send()
}

func (c *client) recordKeys(secret []byte, hash [32]byte, active bool) error {
	c.proof = tlsPRF(secret, "extended master secret", hash[:], 48)
	keys := tlsPRF(c.proof, "key expansion", append(bytes.Clone(c.server[:]), c.random[:]...), 40)
	clientKey, serverKey := keys[:16], keys[16:32]
	clientIV, serverIV := keys[32:36], keys[36:40]
	if !active {
		clientKey, serverKey = serverKey, clientKey
		clientIV, serverIV = serverIV, clientIV
	}
	w, err := aes.NewCipher(clientKey)
	if err != nil {
		return err
	}
	r, err := aes.NewCipher(serverKey)
	if err != nil {
		return err
	}
	c.writeAEAD, err = cipher.NewGCM(w)
	if err != nil {
		return err
	}
	c.readAEAD, err = cipher.NewGCM(r)
	c.writeIV, c.readIV = clientIV, serverIV
	return err
}

func (c *client) send() error {
	for _, packet := range c.flight {
		if err := c.endpoint.Write(packet); err != nil {
			return err
		}
	}
	return nil
}

func tlsPRF(key []byte, label string, seed []byte, n int) []byte {
	seed = append([]byte(label), seed...)
	var result []byte
	a := seed
	for len(result) < n {
		next := hmac.New(sha256.New, key)
		next.Write(a)
		a = next.Sum(nil)
		out := hmac.New(sha256.New, key)
		out.Write(a)
		out.Write(seed)
		result = out.Sum(result)
	}
	return result[:n]
}
