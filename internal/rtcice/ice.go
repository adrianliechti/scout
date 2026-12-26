package rtcice

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Config describes a bundled ICE transport. Events may be called from
// different goroutines. A client must close the agent when its owner exits.
type Config struct {
	Fragment, Password string
	Controlling        bool
	Loopback           bool
	RelayOnly          bool
	Servers            []string
	Candidate          func(string)
	Gathering          func(string)
	Connection         func(string)
}

type Agent struct {
	cfg    Config
	conn   *net.UDPConn
	ctx    context.Context
	cancel context.CancelFunc
	tie    uint64

	mu          sync.Mutex
	peer        parameters
	role        bool // controlling
	state       string
	best        netip.AddrPort
	candidates  map[netip.AddrPort]struct{}
	checking    map[netip.AddrPort]struct{}
	outstanding map[transaction]chan reply
	packets     chan []byte
	stats       Stats
}

// Stats counts datagrams on the selected transport, excluding ICE checks.
type Stats struct {
	PacketsSent, BytesSent         uint64
	PacketsReceived, BytesReceived uint64
}

func (a *Agent) Stats() Stats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stats
}

type parameters struct{ fragment, password string }

type reply struct {
	from netip.AddrPort
	stun stunMessage
}

func Open(cfg Config) (*Agent, error) {
	if cfg.Fragment == "" || cfg.Password == "" {
		return nil, errors.New("missing local ICE credentials")
	}
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	var tie [8]byte
	rand.Read(tie[:])
	a := &Agent{cfg: cfg, conn: conn, ctx: ctx, cancel: cancel, tie: binary.BigEndian.Uint64(tie[:]),
		role: cfg.Controlling, state: "new", candidates: make(map[netip.AddrPort]struct{}),
		checking: make(map[netip.AddrPort]struct{}), outstanding: make(map[transaction]chan reply), packets: make(chan []byte, 128)}
	go a.read()
	go a.gather()
	return a, nil
}

func (a *Agent) Close() {
	a.cancel()
	_ = a.conn.Close()
}

func (a *Agent) Read(ctx context.Context) ([]byte, error) {
	select {
	case <-a.ctx.Done():
		return nil, a.ctx.Err()
	case <-ctx.Done():
		return nil, ctx.Err()
	case packet := <-a.packets:
		return packet, nil
	}
}

func (a *Agent) Write(packet []byte) error {
	a.mu.Lock()
	addr := a.best
	a.mu.Unlock()
	if !addr.IsValid() {
		return errors.New("ICE has no nominated address")
	}
	n, err := a.conn.WriteToUDPAddrPort(packet, addr)
	if err == nil {
		a.mu.Lock()
		a.stats.PacketsSent++
		a.stats.BytesSent += uint64(n)
		a.mu.Unlock()
	}
	return err
}

func (a *Agent) SetRemote(fragment, password string, lite bool) {
	if fragment == "" || password == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.peer = parameters{fragment, password}
	if lite {
		a.role = true
	}
	for addr := range a.candidates {
		a.startCheck(addr)
	}
}

func (a *Agent) AddRemote(addr netip.AddrPort) {
	addr = netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port())
	if !addr.Addr().Is4() || !addr.Addr().IsGlobalUnicast() && !(a.cfg.Loopback && addr.Addr().IsLoopback()) ||
		addr.Port() == 0 || a.cfg.RelayOnly {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.candidates) < 64 {
		a.candidates[addr] = struct{}{}
		a.startCheck(addr)
	}
}

func (a *Agent) emitState(state string) {
	if a.state != state {
		a.state = state
		a.cfg.Connection(state)
	}
}

// startCheck is called with mu held.
func (a *Agent) startCheck(addr netip.AddrPort) {
	if a.best.IsValid() || a.peer.fragment == "" || a.ctx.Err() != nil {
		return
	}
	if _, busy := a.checking[addr]; busy {
		return
	}
	a.checking[addr] = struct{}{}
	a.emitState("checking")
	go a.connect(addr, a.peer)
}

func (a *Agent) connect(addr netip.AddrPort, peer parameters) {
	defer func() {
		a.mu.Lock()
		delete(a.checking, addr)
		a.mu.Unlock()
	}()
	for range 2 { // rerun once after an ICE role conflict
		a.mu.Lock()
		role := a.role
		valid := a.peer == peer && !a.best.IsValid()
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
		if a.check(addr, peer, role, true) == bindingSuccess {
			a.mu.Lock()
			if a.peer == peer && a.role == role {
				a.nominate(addr)
			}
			a.mu.Unlock()
		}
		return
	}
}

func (a *Agent) check(addr netip.AddrPort, peer parameters, controlling, nominate bool) uint16 {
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
	if code := reply.attr(stunErrorCode); reply.kind == bindingError && len(code) >= 4 && code[2]&7 == 4 && code[3] == 87 {
		return bindingError
	}
	return 0
}

// nominate is called with mu held, after an authenticated check.
func (a *Agent) nominate(addr netip.AddrPort) {
	if a.best.IsValid() || a.ctx.Err() != nil {
		return
	}
	a.best = addr
	a.emitState("connected")
	go a.keepConsent(addr, a.peer)
}

func (a *Agent) keepConsent(addr netip.AddrPort, peer parameters) {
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
					a.best = netip.AddrPort{}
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

func (a *Agent) exchange(addr netip.AddrPort, id transaction, packet []byte, key string, attempts int) (stunMessage, bool) {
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
		if _, err := a.conn.WriteToUDPAddrPort(packet, addr); err != nil {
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

func (a *Agent) read() {
	var buffer [2048]byte
	for {
		n, addr, err := a.conn.ReadFromUDPAddrPort(buffer[:])
		if err != nil {
			return
		}
		packet := buffer[:n]
		addr = netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port())
		a.mu.Lock()
		if data, ok := parseSTUN(packet); ok {
			if data.kind == bindingRequest {
				a.answer(addr, data)
			} else if ch := a.outstanding[data.id]; ch != nil {
				owned, _ := parseSTUN(bytes.Clone(packet))
				select {
				case ch <- reply{addr, owned}:
				default:
				}
			}
		} else if a.best == addr && len(packet) > 0 &&
			(packet[0] >= 20 && packet[0] <= 25 || packet[0]>>6 == 2) {
			a.stats.PacketsReceived++
			a.stats.BytesReceived += uint64(n)
			if len(a.packets) < cap(a.packets) {
				select {
				case a.packets <- bytes.Clone(packet):
				default:
				}
			}
		}
		a.mu.Unlock()
	}
}

func (a *Agent) answer(addr netip.AddrPort, msg stunMessage) {
	if a.cfg.RelayOnly || a.peer.fragment == "" || !addr.Addr().Is4() ||
		(!a.cfg.Loopback && addr.Addr().IsLoopback()) ||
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
			_, _ = a.conn.WriteToUDPAddrPort(finishSTUN(packet, a.cfg.Password), addr)
			return
		}
		a.role = !a.role
	}
	packet := addSTUN(stunHeader(bindingSuccess, msg.id), stunXORMapped, xorAddress(addr))
	_, _ = a.conn.WriteToUDPAddrPort(finishSTUN(packet, a.cfg.Password), addr)
	if len(controlling) == 8 && msg.attr(stunUseCandidate) != nil {
		a.nominate(addr)
	} else if !a.best.IsValid() && len(a.candidates) < 64 {
		a.candidates[addr] = struct{}{}
		a.startCheck(addr)
	}
}

func (a *Agent) gather() {
	a.cfg.Gathering("gathering")
	defer func() {
		a.cfg.Gathering("complete")
		a.cfg.Candidate("")
	}()
	if a.cfg.RelayOnly {
		return
	}
	local := a.conn.LocalAddr().(*net.UDPAddr).AddrPort()
	if a.cfg.Loopback {
		a.cfg.Candidate(fmt.Sprintf("candidate:1 1 UDP 2130706431 127.0.0.1 %d typ host", local.Port()))
	}
	// Public hosts can be exposed directly. Private interface addresses
	// stay out of signaling until host candidate mDNS is available.
	interfaces, _ := net.InterfaceAddrs()
	for _, item := range interfaces {
		prefix, err := netip.ParsePrefix(item.String())
		if err != nil {
			continue
		}
		ip := prefix.Addr()
		if ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
			a.cfg.Candidate(fmt.Sprintf("candidate:2 1 UDP 2130706431 %s %d typ host", ip, local.Port()))
		}
	}
	var probes sync.WaitGroup
	var found sync.Map
	for index, server := range a.cfg.Servers[:min(len(a.cfg.Servers), 8)] {
		if !strings.HasPrefix(strings.ToLower(server), "stun:") {
			continue
		}
		probes.Go(func() {
			host := server[5:]
			host = strings.TrimSuffix(host, "?transport=udp")
			name, port, err := net.SplitHostPort(host)
			if err != nil {
				name, port = host, "3478"
			}
			ctx, cancel := context.WithTimeout(a.ctx, 3*time.Second)
			defer cancel()
			addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", name)
			if err != nil || len(addresses) == 0 {
				return
			}
			addr, err := netip.ParseAddrPort(net.JoinHostPort(addresses[0].String(), port))
			if err != nil {
				return
			}
			var id transaction
			rand.Read(id[:])
			res, ok := a.exchange(addr, id, finishSTUN(stunHeader(bindingRequest, id), ""), "", 3)
			if !ok || res.kind != bindingSuccess {
				return
			}
			mapped := readXORAddress(res.attr(stunXORMapped))
			if _, duplicate := found.LoadOrStore(mapped, true); !duplicate && mapped.IsValid() {
				a.cfg.Candidate(fmt.Sprintf("candidate:%d 1 UDP 1694498815 %s %d typ srflx raddr 0.0.0.0 rport 0",
					index+3, mapped.Addr(), mapped.Port()))
			}
		})
	}
	probes.Wait()
}
