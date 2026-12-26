// Package rtcice supplies the bundled ICE transport used by Scout.
package rtcice

import (
	"context"
	"errors"
	"net"
	"sync"
)

type Server struct {
	URL, Username, Credential string
}

type Config struct {
	Fragment, Password string
	Controlling        bool
	RelayOnly          bool
	Servers            []Server
}

type Event struct {
	Generation    int
	Kind, Value   string
	RelayProtocol string
}

// Agent keeps the selected path available while a restart checks new
// candidates. DTLS and RTP keep using the same Agent during the switch.
type Agent struct {
	mu            sync.Mutex
	current       *generation
	currentState  string
	selected      *generation
	selectedState string
	nextID        int
	loopback      bool
	notify        func(Event)
	done          chan struct{}
	packets       chan []byte
	stats         Stats
}

// Stats counts datagrams on the transport, excluding ICE checks.
type Stats struct {
	PacketsSent, BytesSent         uint64
	PacketsReceived, BytesReceived uint64
}

func New(loopback bool, notify func(Event)) *Agent {
	return &Agent{loopback: loopback, notify: notify, done: make(chan struct{}), packets: make(chan []byte, 128)}
}

func (a *Agent) Gather(cfg Config) (int, error) {
	if cfg.Fragment == "" || cfg.Password == "" {
		return 0, errors.New("missing local ICE credentials")
	}
	a.mu.Lock()
	select {
	case <-a.done:
		a.mu.Unlock()
		return 0, net.ErrClosed
	default:
	}
	a.nextID++
	g := newGeneration(a, cfg, a.nextID)
	old := a.current
	a.current = g
	a.currentState = "new"
	if old == a.selected {
		old = nil
	}
	a.mu.Unlock()
	if old != nil {
		old.close()
	}
	go g.gather()
	return g.id, nil
}

func (a *Agent) stateChanged(g *generation, state string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current == nil || a.current != g && a.selected != g {
		return
	}
	if g == a.current {
		a.currentState = state
	}
	if g == a.current && state == "connected" && a.selected != g {
		old := a.selected
		a.selected = g
		if old != nil {
			// The prior generation can be completing its own check.
			go old.close()
		}
	}
	if g == a.selected {
		a.selectedState = state
	}
	// A restart checks a replacement path while media still flows
	// over the selected pair. Report that pair until it stops working.
	value := a.currentState
	if a.selected != nil && a.selected != a.current {
		if a.selectedState == "connected" || value == "new" {
			value = a.selectedState
		}
	}
	a.notify(Event{Generation: a.current.id, Kind: "connection", Value: value})
}

// Rollback abandons the pending generation and restores the selected path.
func (a *Agent) Rollback() int {
	a.mu.Lock()
	old, selected := a.current, a.selected
	a.current = selected
	a.currentState = a.selectedState
	a.mu.Unlock()
	if old != nil && old != selected {
		old.close()
	}
	if selected != nil {
		return selected.id
	}
	return 0
}

func (a *Agent) Close() {
	a.mu.Lock()
	select {
	case <-a.done:
		a.mu.Unlock()
		return
	default:
		close(a.done)
	}
	current, selected := a.current, a.selected
	a.current, a.selected = nil, nil
	a.mu.Unlock()
	if current != nil {
		current.close()
	}
	if selected != nil && selected != current {
		selected.close()
	}
}

func (a *Agent) SetRemote(fragment, password string, lite bool) {
	a.mu.Lock()
	g := a.current
	a.mu.Unlock()
	if g != nil {
		g.setRemote(fragment, password, lite)
	}
}

func (a *Agent) AddRemote(line string) {
	a.mu.Lock()
	g := a.current
	a.mu.Unlock()
	if g != nil {
		g.addCandidate(line)
	}
}

func (a *Agent) receive(g *generation, packet []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if g != a.selected {
		return
	}
	a.stats.PacketsReceived++
	a.stats.BytesReceived += uint64(len(packet))
	if len(a.packets) < cap(a.packets) {
		a.packets <- packet
	}
}

func (a *Agent) Stats() Stats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stats
}

func (a *Agent) Read(ctx context.Context) ([]byte, error) {
	select {
	case <-a.done:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	case packet := <-a.packets:
		return packet, nil
	}
}

func (a *Agent) Write(packet []byte) error {
	a.mu.Lock()
	g := a.selected
	a.mu.Unlock()
	if g == nil {
		return errors.New("ICE has no selected candidate pair")
	}
	if err := g.write(packet); err != nil {
		return err
	}
	a.mu.Lock()
	a.stats.PacketsSent++
	a.stats.BytesSent += uint64(len(packet))
	a.mu.Unlock()
	return nil
}
