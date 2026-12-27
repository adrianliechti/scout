package rtcice

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxRemoteCandidates = 64

type parameters struct{ fragment, password string }

type socket struct {
	conn    packetSocket
	address netip.AddrPort
}

type packetSocket interface {
	ReadFrom([]byte) (int, net.Addr, error)
	WriteTo([]byte, net.Addr) (int, error)
	Close() error
}

type route struct {
	socket *socket
	remote netip.AddrPort
}

type reply struct {
	from route
	stun stunMessage
}

type generation struct {
	id     int
	owner  *Agent
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc
	tie    uint64

	mu          sync.Mutex
	nomination  sync.Mutex
	peer        parameters
	role        bool
	state       string
	best        route
	sockets     []*socket
	candidates  map[netip.AddrPort]struct{}
	checking    map[route]struct{}
	outstanding map[transaction]chan reply
	remoteNames map[string]struct{}
	checkTimer  *time.Timer
}

func newGeneration(owner *Agent, cfg Config, id int) *generation {
	ctx, cancel := context.WithCancel(context.Background())
	var tie [8]byte
	_, _ = rand.Read(tie[:])
	return &generation{owner: owner, cfg: cfg, id: id, ctx: ctx, cancel: cancel,
		tie: binary.BigEndian.Uint64(tie[:]), role: cfg.Controlling, state: "new",
		candidates: make(map[netip.AddrPort]struct{}), checking: make(map[route]struct{}),
		outstanding: make(map[transaction]chan reply), remoteNames: make(map[string]struct{})}
}

func (a *generation) close() {
	a.cancel()
	a.mu.Lock()
	sockets := a.sockets
	a.sockets = nil
	if a.checkTimer != nil {
		a.checkTimer.Stop()
	}
	a.mu.Unlock()
	for _, socket := range sockets {
		_ = socket.conn.Close()
	}
}

func (a *generation) setRemote(fragment, password string, lite bool) {
	if fragment == "" || password == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.peer == (parameters{fragment, password}) {
		return
	}
	a.peer = parameters{fragment, password}
	if lite {
		a.role = true
	}
	if a.best.socket == nil {
		a.emitState("checking")
		if a.checkTimer == nil {
			a.checkTimer = time.AfterFunc(25*time.Second, func() {
				a.mu.Lock()
				defer a.mu.Unlock()
				if a.ctx.Err() == nil && a.best.socket == nil {
					a.emitState("failed")
				}
			})
		}
	}
	for remote := range a.candidates {
		for _, socket := range a.sockets {
			a.startCheck(route{socket, remote})
		}
	}
}

func (a *generation) accepts(addr netip.AddrPort) bool {
	ip := addr.Addr()
	return addr.Port() != 0 && (ip.IsGlobalUnicast() || a.owner.loopback && ip.IsLoopback())
}

func (a *generation) addCandidate(line string) {
	parts := strings.Fields(line)
	if len(parts) < 8 || parts[1] != "1" || !strings.EqualFold(parts[2], "udp") {
		return
	}
	port, err := strconv.ParseUint(parts[5], 10, 16)
	if err != nil || port == 0 {
		return
	}
	name := strings.Trim(parts[4], "[]")
	if ip, err := netip.ParseAddr(name); err == nil {
		a.addRemote(netip.AddrPortFrom(ip.Unmap(), uint16(port)))
		return
	}
	if !strings.HasSuffix(strings.ToLower(name), ".local") || len(name) > 253 {
		return
	}
	a.mu.Lock()
	if len(a.remoteNames) >= maxRemoteCandidates {
		a.mu.Unlock()
		return
	}
	key := net.JoinHostPort(name, parts[5])
	if _, known := a.remoteNames[key]; known {
		a.mu.Unlock()
		return
	}
	a.remoteNames[key] = struct{}{}
	a.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 2*time.Second)
		defer cancel()
		addresses, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", name)
		for _, ip := range addresses {
			a.addRemote(netip.AddrPortFrom(ip.Unmap(), uint16(port)))
		}
	}()
}

func (a *generation) addRemote(remote netip.AddrPort) {
	if !a.accepts(remote) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.candidates) >= maxRemoteCandidates {
		return
	}
	if _, known := a.candidates[remote]; known {
		return
	}
	a.candidates[remote] = struct{}{}
	for _, socket := range a.sockets {
		a.startCheck(route{socket, remote})
	}
}

func (a *generation) addSocket(conn packetSocket, addr netip.AddrPort) *socket {
	socket := &socket{conn, addr}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ctx.Err() != nil {
		_ = conn.Close()
		return nil
	}
	a.sockets = append(a.sockets, socket)
	go a.read(socket)
	for remote := range a.candidates {
		a.startCheck(route{socket, remote})
	}
	return socket
}

func (a *generation) write(packet []byte) error {
	a.mu.Lock()
	best := a.best
	a.mu.Unlock()
	if best.socket == nil {
		return errors.New("ICE has no selected candidate pair")
	}
	_, err := best.socket.conn.WriteTo(packet, net.UDPAddrFromAddrPort(best.remote))
	return err
}

func (a *generation) read(socket *socket) {
	var buffer [2048]byte
	for {
		n, from, err := socket.conn.ReadFrom(buffer[:])
		if err != nil {
			return
		}
		udp, ok := from.(*net.UDPAddr)
		if !ok {
			continue
		}
		ip := udp.AddrPort()
		pair := route{socket, netip.AddrPortFrom(ip.Addr().Unmap(), ip.Port())}
		packet := buffer[:n]
		a.mu.Lock()
		if data, ok := parseSTUN(packet); ok {
			if data.kind == bindingRequest {
				a.answer(pair, data)
			} else if ch := a.outstanding[data.id]; ch != nil {
				owned, _ := parseSTUN(bytes.Clone(packet))
				select {
				case ch <- reply{pair, owned}:
				default:
				}
			}
		} else if a.best == pair && len(packet) > 0 &&
			(packet[0] >= 20 && packet[0] <= 25 || packet[0]>>6 == 2) {
			a.owner.receive(a, bytes.Clone(packet))
		}
		a.mu.Unlock()
	}
}

func (a *generation) emitState(state string) {
	if a.state != state {
		a.state = state
		a.owner.stateChanged(a, state)
	}
}

// startCheck is called with mu held.
func (a *generation) startCheck(addr route) {
	if a.best.socket != nil || a.peer.fragment == "" || a.ctx.Err() != nil || addr.socket.address.Addr().Is4() != addr.remote.Addr().Is4() {
		return
	}
	if _, busy := a.checking[addr]; busy {
		return
	}
	a.checking[addr] = struct{}{}
	a.emitState("checking")
	go a.connect(addr, a.peer)
}

func (a *generation) connect(addr route, peer parameters) {
	defer func() {
		a.mu.Lock()
		delete(a.checking, addr)
		a.mu.Unlock()
	}()
	for range 2 { // rerun once after an ICE role conflict
		a.mu.Lock()
		role := a.role
		valid := a.peer == peer && a.best.socket == nil
		a.mu.Unlock()
		if !valid {
			return
		}
		result := a.check(addr, peer, role, false)
		if result == bindingError {
			a.mu.Lock()
			if a.role == role {
				a.role = !role
			}
			a.mu.Unlock()
			continue
		}
		if result != bindingSuccess || !role {
			return
		}
		a.nominateRemote(addr, peer)
		return
	}
}

func (a *generation) nominateRemote(addr route, peer parameters) {
	// Concurrent USE-CANDIDATE requests can leave the endpoints on
	// different pairs when more than one route is already viable.
	a.nomination.Lock()
	defer a.nomination.Unlock()
	a.mu.Lock()
	valid := a.peer == peer && a.role && a.best.socket == nil && a.ctx.Err() == nil
	a.mu.Unlock()
	if valid && a.check(addr, peer, true, true) == bindingSuccess {
		a.mu.Lock()
		if a.peer == peer && a.role {
			a.nominate(addr)
		}
		a.mu.Unlock()
	}
}

func (a *generation) check(addr route, peer parameters, controlling, nominate bool) uint16 {
	var id transaction
	rand.Read(id[:])
	msg := addSTUN(stunHeader(bindingRequest, id), stunUsername, []byte(peer.fragment+":"+a.cfg.Fragment))
	var priority [4]byte
	binary.BigEndian.PutUint32(priority[:], 1862270975)
	msg = addSTUN(msg, stunPriority, priority[:])
	var tie [8]byte
	binary.BigEndian.PutUint64(tie[:], a.tie)
	role := uint16(stunICEControlled)
	if controlling {
		role = stunICEControlling
	}
	msg = addSTUN(msg, role, tie[:])
	if nominate {
		msg = addSTUN(msg, stunUseCandidate, nil)
	}
	reply, ok := a.exchange(addr, id, finishSTUN(msg, peer.password), peer.password, 4)
	if !ok {
		return 0
	}
	if reply.kind == bindingSuccess {
		return bindingSuccess
	}
	if reply.kind == bindingError && errorCode(reply) == 487 {
		return bindingError
	}
	return 0
}

// nominate is called with mu held, after an authenticated check.
func (a *generation) nominate(addr route) {
	if a.best.socket != nil || a.ctx.Err() != nil {
		return
	}
	a.best = addr
	if a.checkTimer != nil {
		a.checkTimer.Stop()
		a.checkTimer = nil
	}
	a.emitState("connected")
	go a.keepConsent(addr, a.peer)
}

func (a *generation) keepConsent(addr route, peer parameters) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	var missed int
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-tick.C:
			a.mu.Lock()
			role := a.role
			a.mu.Unlock()
			ok := a.check(addr, peer, role, false) == bindingSuccess
			a.mu.Lock()
			if ok {
				missed = 0
				a.emitState("connected")
			} else {
				missed++
				switch missed {
				case 1:
					a.emitState("disconnected")
				case 3:
					a.best = route{}
					a.emitState("failed")
				}
			}
			a.mu.Unlock()
			if missed == 3 {
				return
			}
		}
	}
}

func (a *generation) exchange(addr route, id transaction, packet []byte, key string, attempts int) (stunMessage, bool) {
	receive := make(chan reply, 4)
	a.mu.Lock()
	a.outstanding[id] = receive
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.outstanding, id)
		a.mu.Unlock()
	}()
	for attempt := range attempts {
		if _, err := addr.socket.conn.WriteTo(packet, net.UDPAddrFromAddrPort(addr.remote)); err != nil {
			break
		}
		timeout := time.NewTimer((250 * time.Millisecond) << attempt)
	await:
		for {
			select {
			case r := <-receive:
				if r.from == addr && (key == "" || r.stun.integrity(key)) {
					timeout.Stop()
					return r.stun, true
				}
			case <-timeout.C:
				break await
			case <-a.ctx.Done():
				timeout.Stop()
				return stunMessage{}, false
			}
		}
	}
	return stunMessage{}, false
}

func (a *generation) answer(addr route, msg stunMessage) {
	if a.peer.fragment == "" || !a.accepts(addr.remote) ||
		string(msg.attr(stunUsername)) != a.cfg.Fragment+":"+a.peer.fragment ||
		!msg.integrity(a.cfg.Password) || len(msg.attr(stunPriority)) != 4 {
		return
	}
	controlling, controlled := msg.attr(stunICEControlling), msg.attr(stunICEControlled)
	if !(len(controlling) == 8 && len(controlled) == 0 || len(controlling) == 0 && len(controlled) == 8) {
		return
	}
	if a.role && len(controlling) == 8 || !a.role && len(controlled) == 8 {
		tie := controlled
		if a.role {
			tie = controlling
		}
		if (a.tie >= binary.BigEndian.Uint64(tie)) == a.role {
			errorCode := []byte{0, 0, 4, 87}
			packet := addSTUN(stunHeader(bindingError, msg.id), stunErrorCode, errorCode)
			_, _ = addr.socket.conn.WriteTo(finishSTUN(packet, a.cfg.Password), net.UDPAddrFromAddrPort(addr.remote))
			return
		}
		a.role = !a.role
	}
	packet := addSTUN(stunHeader(bindingSuccess, msg.id), stunXORMapped, xorAddress(addr.remote, msg.id))
	_, _ = addr.socket.conn.WriteTo(finishSTUN(packet, a.cfg.Password), net.UDPAddrFromAddrPort(addr.remote))
	if len(controlling) == 8 && msg.attr(stunUseCandidate) != nil {
		a.nominate(addr)
	} else if a.best.socket == nil && len(a.candidates) < maxRemoteCandidates {
		a.candidates[addr.remote] = struct{}{}
		a.startCheck(addr)
	}
}
