package rtcice

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type serverURI struct {
	host, address string
	transport     string
	relay, secure bool
}

func parseServer(raw string) (serverURI, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Opaque == "" || strings.ContainsAny(u.Opaque, "/@#") || u.Fragment != "" {
		return serverURI{}, errors.New("invalid ICE server URL")
	}
	var out serverURI
	port := "3478"
	switch strings.ToLower(u.Scheme) {
	case "stun":
	case "turn":
		out.relay = true
	case "turns":
		out.relay, out.secure = true, true
		port = "5349"
	default:
		return serverURI{}, errors.New("unsupported ICE server scheme")
	}
	host, parsedPort, err := net.SplitHostPort(u.Opaque)
	if err == nil {
		port = parsedPort
	} else {
		host = strings.Trim(u.Opaque, "[]")
		if strings.Contains(host, ":") {
			if ip, err := netip.ParseAddr(host); err != nil || !ip.Is6() {
				return serverURI{}, errors.New("invalid ICE server address")
			}
		}
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 || host == "" {
		return serverURI{}, errors.New("invalid ICE server port or host")
	}
	out.host, out.address = host, net.JoinHostPort(host, port)
	out.transport = "udp"
	if out.secure {
		out.transport = "tcp"
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return serverURI{}, err
	}
	if len(query) != 0 {
		values := query["transport"]
		if !out.relay || len(query) != 1 || len(values) != 1 ||
			values[0] != "udp" && values[0] != "tcp" || out.secure && values[0] != "tcp" {
			return serverURI{}, errors.New("unsupported ICE server transport")
		}
		out.transport = values[0]
	}
	return out, nil
}

func (a *generation) candidate(value, relayProtocol string) {
	if a.ctx.Err() == nil {
		a.owner.notify(Event{Generation: a.id, Kind: "candidate", Value: value, RelayProtocol: relayProtocol})
	}
}

func (a *generation) gather() {
	if a.ctx.Err() == nil {
		a.owner.notify(Event{Generation: a.id, Kind: "gathering", Value: "gathering"})
	}
	defer func() {
		if a.ctx.Err() == nil {
			a.candidate("", "")
			a.owner.notify(Event{Generation: a.id, Kind: "gathering", Value: "complete"})
		}
	}()
	var direct []*socket
	if !a.cfg.RelayOnly {
		direct = a.gatherHost()
	}
	var wg sync.WaitGroup
	for index, server := range a.cfg.Servers[:min(len(a.cfg.Servers), 8)] {
		u, err := parseServer(server.URL)
		if err != nil {
			continue
		}
		if u.relay {
			wg.Go(func() {
				relay, err := openTURN(a.ctx, u, server.Username, server.Credential, a.owner.loopback)
				if err != nil {
					return
				}
				addr := relay.addr
				if a.addSocket(relay, addr) == nil {
					return
				}
				related := "0.0.0.0"
				if addr.Addr().Is6() {
					related = "::"
				}
				protocol := u.transport
				if u.secure {
					protocol = "tls"
				}
				a.candidate(fmt.Sprintf("candidate:%d 1 udp 16777215 %s %d typ relay raddr %s rport 0",
					index+10, addr.Addr(), addr.Port(), related), protocol)
			})
		} else {
			for _, socket := range direct {
				wg.Go(func() { a.gatherReflexive(socket, u, index) })
			}
		}
	}
	wg.Wait()
}

func (a *generation) gatherHost() []*socket {
	var sockets []*socket
	for index, network := range []string{"udp4", "udp6"} {
		conn, err := net.ListenUDP(network, nil)
		if err != nil {
			continue
		}
		local := conn.LocalAddr().(*net.UDPAddr).AddrPort()
		if socket := a.addSocket(conn, local); socket != nil {
			sockets = append(sockets, socket)
			if a.owner.loopback {
				address := "127.0.0.1"
				if network == "udp6" {
					address = "::1"
				}
				a.candidate(fmt.Sprintf("candidate:%d 1 udp 2130706431 %s %d typ host", index+1, address, local.Port()), "")
			}
		}
	}
	// Local interface addresses stay out of SDP until host mDNS is
	// available. Public addresses and explicit loopback remain usable.
	interfaces, _ := net.InterfaceAddrs()
	carrierNAT := netip.MustParsePrefix("100.64.0.0/10")
	for i, item := range interfaces {
		prefix, err := netip.ParsePrefix(item.String())
		if err != nil {
			continue
		}
		ip := prefix.Addr().Unmap()
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || carrierNAT.Contains(ip) {
			continue
		}
		for _, socket := range sockets {
			if ip.Is4() == socket.address.Addr().Is4() {
				a.candidate(fmt.Sprintf("candidate:h%d 1 udp 2130706431 %s %d typ host", i, ip, socket.address.Port()), "")
			}
		}
	}
	return sockets
}

func (a *generation) gatherReflexive(socket *socket, uri serverURI, index int) {
	ctx, cancel := context.WithTimeout(a.ctx, 3*time.Second)
	defer cancel()
	family, related := "ip4", "0.0.0.0"
	if socket.address.Addr().Is6() {
		family, related = "ip6", "::"
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, family, uri.host)
	if err != nil || len(addresses) == 0 || addresses[0].Unmap().IsLoopback() && !a.owner.loopback {
		return
	}
	_, port, _ := net.SplitHostPort(uri.address)
	peer, err := netip.ParseAddrPort(net.JoinHostPort(addresses[0].String(), port))
	if err != nil {
		return
	}
	var id transaction
	_, _ = rand.Read(id[:])
	reply, ok := a.exchange(route{socket, peer}, id, finishSTUN(stunHeader(bindingRequest, id), ""), "", 3)
	if !ok || reply.kind != bindingSuccess {
		return
	}
	mapped := readXORAddress(reply.attr(stunXORMapped), id)
	if a.accepts(mapped) && !mapped.Addr().IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(mapped.Addr()) {
		a.candidate(fmt.Sprintf("candidate:s%d%s 1 udp 1694498815 %s %d typ srflx raddr %s rport 0",
			index, family, mapped.Addr(), mapped.Port(), related), "")
	}
}
