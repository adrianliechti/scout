package rtcice

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	turnAllocate   = 0x0003
	turnRefresh    = 0x0004
	turnPermission = 0x0008
	turnSend       = 0x0016
	turnData       = 0x0017
	stunLifetime   = 0x000d
	stunXORPeer    = 0x0012
	stunData       = 0x0013
	stunRealm      = 0x0014
	stunNonce      = 0x0015
	stunXORRelay   = 0x0016
	stunAddrFamily = 0x0017
	stunRequested  = 0x0019
)

type turnAuth struct{ realm, nonce, key string }

type turnPacket struct {
	from netip.AddrPort
	data []byte
}

// turnConn exposes the allocated relay as a packet socket. It uses TURN
// indications for traffic and long-term credentials for allocation,
// refresh, and peer permissions (RFC 8656).
type turnConn struct {
	ctx      context.Context
	cancel   context.CancelFunc
	conn     net.Conn
	stream   bool
	addr     netip.AddrPort
	username string
	password string
	packets  chan turnPacket
	closed   sync.Once
	wire     sync.Mutex

	mu          sync.Mutex
	auth        turnAuth
	outstanding map[transaction]chan stunMessage
	permMu      sync.Mutex
	permissions map[netip.Addr]time.Time
}

func openTURN(parent context.Context, uri serverURI, username, password string, loopback bool) (*turnConn, error) {
	ctx, cancel := context.WithCancel(parent)
	dialCtx, finishDial := context.WithTimeout(ctx, 3*time.Second)
	defer finishDial()
	var dial net.Dialer
	if !loopback {
		dial.Control = func(_, address string, _ syscall.RawConn) error {
			if addr, err := netip.ParseAddrPort(address); err == nil && addr.Addr().Unmap().IsLoopback() {
				return errors.New("loopback TURN is unavailable to this origin")
			}
			return nil
		}
	}
	var conn net.Conn
	var err error
	if uri.secure {
		tlsDial := tls.Dialer{NetDialer: &dial, Config: &tls.Config{ServerName: uri.host, MinVersion: tls.VersionTLS12}}
		conn, err = tlsDial.DialContext(dialCtx, "tcp", uri.address)
	} else {
		conn, err = dial.DialContext(dialCtx, uri.transport, uri.address)
	}
	if err != nil {
		cancel()
		return nil, err
	}
	r := &turnConn{ctx: ctx, cancel: cancel, conn: conn, stream: uri.transport == "tcp",
		username: username, password: password, packets: make(chan turnPacket, 128),
		outstanding: make(map[transaction]chan stunMessage), permissions: make(map[netip.Addr]time.Time)}
	go r.readWire()

	allocate := func(msg []byte, _ transaction) []byte {
		msg = addSTUN(msg, stunRequested, []byte{17, 0, 0, 0}) // UDP relay
		if host, _, err := net.SplitHostPort(conn.RemoteAddr().String()); err == nil {
			if ip, err := netip.ParseAddr(host); err == nil && ip.Is6() && !ip.Is4In6() {
				msg = addSTUN(msg, stunAddrFamily, []byte{2, 0, 0, 0})
			}
		}
		return msg
	}
	reply, err := r.request(turnAllocate, allocate)
	if err != nil {
		_ = r.Close()
		return nil, err
	}
	r.addr = readXORAddress(reply.attr(stunXORRelay), reply.id)
	if !r.addr.IsValid() || r.addr.Port() == 0 {
		_ = r.Close()
		return nil, errors.New("invalid TURN relay address")
	}
	context.AfterFunc(parent, func() { _ = r.Close() })
	go r.refresh(reply)
	return r, nil
}

func (r *turnConn) build(kind uint16, id transaction, attributes func([]byte, transaction) []byte, auth turnAuth) []byte {
	msg := attributes(stunHeader(kind, id), id)
	if auth.key != "" {
		msg = addSTUN(msg, stunUsername, []byte(r.username))
		msg = addSTUN(msg, stunRealm, []byte(auth.realm))
		msg = addSTUN(msg, stunNonce, []byte(auth.nonce))
	}
	return finishSTUN(msg, auth.key)
}

func (r *turnConn) request(kind uint16, attributes func([]byte, transaction) []byte) (stunMessage, error) {
	r.mu.Lock()
	auth := r.auth
	r.mu.Unlock()
	for range 3 {
		var id transaction
		_, _ = rand.Read(id[:])
		reply, err := r.exchange(id, r.build(kind, id, attributes, auth))
		if err != nil {
			return stunMessage{}, err
		}
		switch reply.kind {
		case kind | 0x0100:
			if auth.key == "" || !reply.integrity(auth.key) {
				return stunMessage{}, errors.New("TURN response failed authentication")
			}
			return reply, nil
		case kind | 0x0110:
			code := errorCode(reply)
			challenge := code == 401 && auth.key == "" || code == 438 && auth.key != "" &&
				(reply.attr(stunIntegrity) == nil || reply.integrity(auth.key))
			if !challenge {
				return stunMessage{}, fmt.Errorf("TURN request rejected (%d)", code)
			}
			realm, nonce := reply.attr(stunRealm), reply.attr(stunNonce)
			if len(realm) == 0 || len(realm) > 128 || len(nonce) == 0 || len(nonce) > 763 ||
				auth.realm != "" && auth.realm != string(realm) {
				return stunMessage{}, errors.New("invalid TURN authentication challenge")
			}
			// A nonce cookie with no enabled features is compatible
			// with the legacy long-term credential procedure.
			if features, ok := strings.CutPrefix(string(nonce), "obMatJos2"); ok && !strings.HasPrefix(features, "AAAA") {
				return stunMessage{}, errors.New("TURN server requires unsupported STUN security features")
			}
			// RFC 8489 long-term credentials use the binary MD5 key for
			// MESSAGE-INTEGRITY with legacy TURN password servers.
			key := md5.Sum([]byte(r.username + ":" + string(realm) + ":" + r.password))
			next := turnAuth{string(realm), string(nonce), string(key[:])}
			r.mu.Lock()
			if r.auth == auth {
				r.auth = next
			}
			auth = r.auth
			r.mu.Unlock()
		default:
			return stunMessage{}, errors.New("invalid TURN reply")
		}
	}
	return stunMessage{}, errors.New("TURN authentication did not complete")
}

func (r *turnConn) exchange(id transaction, packet []byte) (stunMessage, error) {
	reply := make(chan stunMessage, 1)
	r.mu.Lock()
	r.outstanding[id] = reply
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.outstanding, id)
		r.mu.Unlock()
	}()
	attempts := 4
	if r.stream {
		attempts = 1
	}
	for attempt := range attempts {
		if err := r.writeWire(packet); err != nil {
			return stunMessage{}, err
		}
		timeout := (200 * time.Millisecond) << attempt
		if r.stream {
			timeout = 3 * time.Second
		}
		timer := time.NewTimer(timeout)
		select {
		case msg := <-reply:
			timer.Stop()
			return msg, nil
		case <-r.ctx.Done():
			timer.Stop()
			return stunMessage{}, r.ctx.Err()
		case <-timer.C:
		}
	}
	return stunMessage{}, errors.New("TURN response timed out")
}

func (r *turnConn) writeWire(packet []byte) error {
	r.wire.Lock()
	defer r.wire.Unlock()
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if err := r.conn.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	n, err := r.conn.Write(packet)
	if err == nil && n != len(packet) {
		err = io.ErrShortWrite
	}
	return err
}

func (r *turnConn) readWire() {
	defer r.cancel()
	defer r.conn.Close()
	var buffer [8192]byte
	for {
		var n int
		var err error
		if r.stream {
			// A TCP/TLS stream carries consecutive STUN frames. This
			// client uses indications, so no ChannelData is negotiated.
			if _, err = io.ReadFull(r.conn, buffer[:20]); err != nil {
				return
			}
			n = 20 + int(binary.BigEndian.Uint16(buffer[2:]))
			if n > len(buffer) || buffer[0]&0xc0 != 0 {
				return
			}
			_, err = io.ReadFull(r.conn, buffer[20:n])
		} else {
			n, err = r.conn.Read(buffer[:])
		}
		if err != nil {
			return
		}
		msg, ok := parseSTUN(buffer[:n])
		if !ok {
			continue
		}
		if msg.kind == turnData {
			from := readXORAddress(msg.attr(stunXORPeer), msg.id)
			data := msg.attr(stunData)
			if from.IsValid() && len(data) > 0 && len(data) <= 2048 && len(r.packets) < cap(r.packets) {
				r.packets <- turnPacket{from, bytes.Clone(data)}
			}
			continue
		}
		r.mu.Lock()
		if reply := r.outstanding[msg.id]; reply != nil {
			owned, _ := parseSTUN(bytes.Clone(buffer[:n]))
			select {
			case reply <- owned:
			default:
			}
		}
		r.mu.Unlock()
	}
}

func (r *turnConn) permit(addr netip.AddrPort) error {
	r.permMu.Lock()
	defer r.permMu.Unlock()
	now := time.Now()
	if r.permissions[addr.Addr()].After(now) {
		return nil
	}
	if len(r.permissions) >= maxRemoteCandidates {
		for ip, expires := range r.permissions {
			if !expires.After(now) {
				delete(r.permissions, ip)
			}
		}
		if len(r.permissions) >= maxRemoteCandidates {
			return errors.New("TURN permission limit")
		}
	}
	_, err := r.request(turnPermission, func(msg []byte, id transaction) []byte {
		return addSTUN(msg, stunXORPeer, xorAddress(addr, id))
	})
	if err == nil {
		r.permissions[addr.Addr()] = now.Add(4 * time.Minute)
	}
	return err
}

func (r *turnConn) refresh(reply stunMessage) {
	for {
		delay := 5 * time.Minute
		if life := reply.attr(stunLifetime); len(life) == 4 {
			delay = max(time.Second, min(delay, time.Duration(binary.BigEndian.Uint32(life))*time.Second/2))
		}
		timer := time.NewTimer(delay)
		select {
		case <-r.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		var err error
		reply, err = r.request(turnRefresh, func(msg []byte, _ transaction) []byte { return msg })
		if err != nil {
			_ = r.Close()
			return
		}
	}
}

func (r *turnConn) ReadFrom(packet []byte) (int, net.Addr, error) {
	select {
	case <-r.ctx.Done():
		return 0, nil, net.ErrClosed
	case p := <-r.packets:
		if len(p.data) > len(packet) {
			return 0, nil, io.ErrShortBuffer
		}
		return copy(packet, p.data), net.UDPAddrFromAddrPort(p.from), nil
	}
}

func (r *turnConn) WriteTo(packet []byte, remote net.Addr) (int, error) {
	udp, ok := remote.(*net.UDPAddr)
	if !ok || len(packet) > 2048 {
		return 0, errors.New("invalid TURN datagram")
	}
	addr := udp.AddrPort()
	if err := r.permit(addr); err != nil {
		return 0, err
	}
	var id transaction
	_, _ = rand.Read(id[:])
	msg := addSTUN(stunHeader(turnSend, id), stunXORPeer, xorAddress(addr, id))
	msg = addSTUN(msg, stunData, packet)
	if err := r.writeWire(finishSTUN(msg, "")); err != nil {
		return 0, err
	}
	return len(packet), nil
}

func (r *turnConn) Close() error {
	r.closed.Do(func() {
		r.cancel()
		// Deallocate best-effort. Closing TCP/TLS also releases the
		// allocation at the server when the connection goes away.
		r.mu.Lock()
		auth := r.auth
		r.mu.Unlock()
		if auth.key != "" {
			var id transaction
			_, _ = rand.Read(id[:])
			release := r.build(turnRefresh, id, func(msg []byte, _ transaction) []byte {
				return addSTUN(msg, stunLifetime, []byte{0, 0, 0, 0})
			}, auth)
			_ = r.conn.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
			r.wire.Lock()
			_, _ = r.conn.Write(release)
			r.wire.Unlock()
		}
		_ = r.conn.Close()
	})
	return nil
}
