package rtcdtls

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
)

func (c *client) accept(ctx context.Context) error {
	message, err := c.next(ctx)
	if err != nil {
		return err
	}
	if message.kind != clientHello || !c.parseClientHello(message.body) {
		return errors.New("client did not offer DTLS 1.2, EMS and SRTP")
	}
	c.appendIncoming(message)
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := c.sendServerFlight(key); err != nil {
		return err
	}
	message, err = c.next(ctx)
	if err != nil {
		return err
	}
	if message.kind != certificate {
		return errors.New("DTLS client did not send a certificate")
	}
	if err := c.readCertificate(message.body); err != nil {
		return err
	}
	c.appendIncoming(message)
	message, err = c.next(ctx)
	if err != nil {
		return err
	}
	if message.kind != clientKeyExchange || len(message.body) < 2 || int(message.body[0]) != len(message.body)-1 {
		return errors.New("malformed DTLS client key exchange")
	}
	c.appendIncoming(message)
	remote, err := ecdh.P256().NewPublicKey(message.body[1:])
	if err != nil {
		return err
	}
	secret, err := key.ECDH(remote)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(c.transcript)
	if err := c.recordKeys(secret, hash, false); err != nil {
		return err
	}
	message, err = c.next(ctx)
	if err != nil {
		return err
	}
	proof := message.body
	if message.kind != certificateVerify || len(proof) < 4 || !bytes.Equal(proof[:2], []byte{4, 3}) ||
		int(binary.BigEndian.Uint16(proof[2:])) != len(proof)-4 || !ecdsa.VerifyASN1(c.remote, hash[:], proof[4:]) {
		return errors.New("invalid DTLS client certificate proof")
	}
	c.appendIncoming(message)
	message, err = c.next(ctx)
	if err != nil {
		return err
	}
	hash = sha256.Sum256(c.transcript)
	if message.kind != finished || !hmac.Equal(message.body, tlsPRF(c.proof, "client finished", hash[:], 12)) {
		return errors.New("invalid DTLS Finished")
	}
	c.appendIncoming(message)
	hash = sha256.Sum256(c.transcript)
	verify := tlsPRF(c.proof, "server finished", hash[:], 12)
	c.flight = [][]byte{
		c.record(recordCCS, 0, []byte{1}),
		c.record(recordHandshake, 1, c.outgoing(finished, verify)),
	}
	return c.send()
}

func (c *client) parseClientHello(body []byte) bool {
	if len(body) < 39 || binary.BigEndian.Uint16(body) != dtls12 {
		return false
	}
	copy(c.random[:], body[2:34])
	pos := 35 + int(body[34])
	if pos >= len(body) {
		return false
	}
	pos += 1 + int(body[pos]) // DTLS cookie
	if len(body)-pos < 2 {
		return false
	}
	length := int(binary.BigEndian.Uint16(body[pos:]))
	pos += 2
	if length < 2 || length%2 != 0 || length >= len(body)-pos {
		return false
	}
	ciphers := body[pos : pos+length]
	supported := false
	for len(ciphers) > 0 {
		supported = supported || binary.BigEndian.Uint16(ciphers) == suite
		ciphers = ciphers[2:]
	}
	pos += length
	compression := int(body[pos])
	pos++
	if !supported || compression == 0 || compression > len(body)-pos ||
		!bytes.Contains(body[pos:pos+compression], []byte{0}) {
		return false
	}
	pos += compression
	if len(body)-pos < 2 || int(binary.BigEndian.Uint16(body[pos:])) != len(body)-pos-2 {
		return false
	}
	var ems, srtp, p256, ecdsa bool
	for ext := body[pos+2:]; len(ext) > 0; {
		if len(ext) < 4 {
			return false
		}
		kind, size := binary.BigEndian.Uint16(ext), int(binary.BigEndian.Uint16(ext[2:]))
		if size > len(ext)-4 {
			return false
		}
		value := ext[4 : 4+size]
		ext = ext[4+size:]
		switch kind {
		case 10:
			p256 = hasUint16(value, 23)
		case 13:
			ecdsa = hasUint16(value, 0x0403)
		case 14:
			if size < 3 {
				return false
			}
			n := int(binary.BigEndian.Uint16(value))
			srtp = n+3 == size && value[size-1] == 0 && hasUint16(value[:n+2], 1)
		case 23:
			ems = size == 0
		}
	}
	return ems && srtp && p256 && ecdsa
}

func hasUint16(vec []byte, expected uint16) bool {
	if len(vec) < 2 || len(vec)%2 != 0 || int(binary.BigEndian.Uint16(vec)) != len(vec)-2 {
		return false
	}
	for vec = vec[2:]; len(vec) > 0; vec = vec[2:] {
		if binary.BigEndian.Uint16(vec) == expected {
			return true
		}
	}
	return false
}

func (c *client) sendServerFlight(key *ecdh.PrivateKey) error {
	hello := binary.BigEndian.AppendUint16(nil, dtls12)
	hello = append(hello, c.server[:]...)
	hello = append(hello, 0) // no session resumption
	hello = binary.BigEndian.AppendUint16(hello, suite)
	hello = append(hello, 0)
	extensions := []byte{
		0, 14, 0, 5, 0, 2, 0, 1, 0, // use_srtp
		0, 23, 0, 0, // extended_master_secret
		0xff, 1, 0, 1, 0, // renegotiation_info
	}
	hello = binary.BigEndian.AppendUint16(hello, uint16(len(extensions)))
	hello = append(hello, extensions...)
	cert := append24(nil, len(c.cfg.Certificate)+3)
	cert = append24(cert, len(c.cfg.Certificate))
	cert = append(cert, c.cfg.Certificate...)
	public := key.PublicKey().Bytes()
	dhe := append([]byte{3, 0, 23, byte(len(public))}, public...)
	h := sha256.New()
	h.Write(c.random[:])
	h.Write(c.server[:])
	h.Write(dhe)
	signed, err := c.cfg.PrivateKey.Sign(rand.Reader, h.Sum(nil), crypto.SHA256)
	if err != nil {
		return err
	}
	dhe = binary.BigEndian.AppendUint16(append(dhe, 4, 3), uint16(len(signed)))
	dhe = append(dhe, signed...)
	c.flight = [][]byte{
		c.record(recordHandshake, 0, c.outgoing(serverHello, hello)),
		c.record(recordHandshake, 0, c.outgoing(certificate, cert)),
		c.record(recordHandshake, 0, c.outgoing(serverKeyExchange, dhe)),
		c.record(recordHandshake, 0, c.outgoing(certificateReq, []byte{1, 64, 0, 2, 4, 3, 0, 0})),
		c.record(recordHandshake, 0, c.outgoing(serverHelloDone, nil)),
	}
	return c.send()
}
