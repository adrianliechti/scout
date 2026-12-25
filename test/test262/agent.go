package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/adrianliechti/scout/js"
)

// An agent group belongs to one test mode. Only the shared backing store,
// primitive broadcast ID and report strings cross runtime boundaries.
type agentGroup struct {
	main            agentLoop
	started         time.Time
	ctx             context.Context
	cancel          context.CancelFunc
	agents          []chan broadcast
	wg              sync.WaitGroup
	mu              sync.Mutex
	reports         []string
	status, message string
}

type broadcast struct {
	data []byte
	id   js.Value // Int32 or BigInt
}

type agentLoop struct {
	group  *agentGroup
	rt     *js.Runtime
	timers []agentTimer
}

type agentTimer struct {
	at time.Time
	fn *js.Object
}

func newAgentGroup(rt *js.Runtime, host *js.Object, deadline time.Time) *agentGroup {
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	g := &agentGroup{started: time.Now(), ctx: ctx, cancel: cancel}
	g.main = agentLoop{group: g, rt: rt}
	a := g.main.install(host)
	a.DefineFunc("start", 1, func(c *js.Call) (js.Value, error) {
		source := c.String(0)
		ch := make(chan broadcast)
		g.agents = append(g.agents, ch)
		ready := make(chan struct{})
		g.wg.Go(func() { g.run(source, ready, ch) })
		select {
		case <-ready:
			return js.Undefined, nil
		case <-g.ctx.Done():
			return js.Undefined, g.ctx.Err()
		}
	}, hidden)
	a.DefineFunc("broadcast", 2, func(c *js.Call) (js.Value, error) {
		o := c.Object(0)
		if o == nil || !o.IsSharedArrayBuffer() {
			return js.Undefined, js.TypeError("expected SharedArrayBuffer")
		}
		data, _ := o.Bytes()
		id := c.Arg(1)
		if !id.IsBigInt() {
			id = js.Int(int64(c.Int32(1)))
		}
		// An unbuffered send waits until receiveBroadcast takes the buffer,
		// without waiting for its callback (which may block in Atomics.wait).
		for _, agent := range g.agents {
			select {
			case agent <- broadcast{data, id}:
			case <-ctx.Done():
				return js.Undefined, ctx.Err()
			}
		}
		return js.Undefined, nil
	}, hidden)
	a.DefineFunc("getReport", 0, func(*js.Call) (js.Value, error) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if len(g.reports) == 0 {
			return js.Null, nil
		}
		s := g.reports[0]
		g.reports[0] = ""
		g.reports = g.reports[1:]
		return js.StringValue(s), nil
	}, hidden)
	return g
}

func (g *agentGroup) close() {
	g.cancel()
	g.wg.Wait()
}

func (g *agentGroup) failure() (string, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.status == "" && errors.Is(g.ctx.Err(), context.DeadlineExceeded) {
		return "timeout", "agent deadline exceeded"
	}
	return g.status, g.message
}

func (g *agentGroup) fail(status, msg string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ctx.Err() != nil {
		return
	}
	g.status, g.message = status, "agent: "+firstLine(msg)
	g.cancel()
	// The parent can be in a tight Atomics.load loop in waitUntil.
	g.main.rt.Interrupt("agent failed")
}

func (g *agentGroup) run(source string, ready chan<- struct{}, messages <-chan broadcast) {
	defer func() {
		if v := recover(); v != nil {
			g.fail("crash", fmt.Sprint(v))
		}
	}()
	rt := js.New()
	rt.SetCanBlock(true)
	stop := context.AfterFunc(g.ctx, func() { rt.Interrupt("agent stopped") })
	defer stop()
	re := rt.Realm()
	var printed []string
	loop := agentLoop{group: g, rt: rt}
	a := loop.install(install262(rt, re, &printed))
	leaving := false
	a.DefineFunc("receiveBroadcast", 1, func(c *js.Call) (js.Value, error) {
		cb := c.Object(0)
		if cb == nil || !cb.IsCallable() {
			return js.Undefined, js.TypeError("expected a broadcast callback")
		}
		select {
		case b := <-messages:
			_, err := cb.Call(js.Undefined, js.ObjectValue(re.NewSharedArrayBuffer(b.data)), b.id)
			return js.Undefined, err
		case <-g.ctx.Done():
			return js.Undefined, g.ctx.Err()
		}
	}, hidden)
	a.DefineFunc("report", 1, func(c *js.Call) (js.Value, error) {
		msg := c.String(0)
		g.mu.Lock()
		g.reports = append(g.reports, msg)
		g.mu.Unlock()
		return js.Undefined, nil
	}, hidden)
	a.DefineFunc("leaving", 0, func(*js.Call) (js.Value, error) {
		leaving = true
		return js.Undefined, nil
	}, hidden)
	close(ready)
	_, err := re.RunScript("agent.js", source)
	if err == nil {
		err = loop.runUntil(func() bool { return leaving })
	}
	if err != nil && g.ctx.Err() == nil {
		g.fail("fail", err.Error())
	}
}

// Agent-only timers let atomicsHelper.js yield to waitAsync notifications
// without spinning a chain of Promise jobs. Callbacks stay on the owner.
func (l *agentLoop) install(host *js.Object) *js.Object {
	rt, g := l.rt, l.group
	re := rt.Realm()
	a := re.NewObject()
	host.DefineValue(rt.Atom("agent"), js.ObjectValue(a), hidden)
	a.DefineFunc("monotonicNow", 0, func(*js.Call) (js.Value, error) {
		return js.Number(float64(time.Since(g.started)) / float64(time.Millisecond)), nil
	}, hidden)
	a.DefineFunc("sleep", 1, func(c *js.Call) (js.Value, error) {
		select {
		case <-time.After(agentDelay(c.Float(0))):
			return js.Undefined, nil
		case <-g.ctx.Done():
			return js.Undefined, g.ctx.Err()
		}
	}, hidden)
	re.Global().DefineFunc("setTimeout", 2, func(c *js.Call) (js.Value, error) {
		cb := c.Object(0)
		if cb == nil || !cb.IsCallable() {
			return js.Undefined, js.TypeError("expected a timer callback")
		}
		l.timers = append(l.timers, agentTimer{time.Now().Add(agentDelay(c.Float(1))), cb})
		return js.Undefined, nil
	}, hidden)
	return a
}

func agentDelay(ms float64) time.Duration {
	if !(ms > 0) {
		return 0
	}
	return time.Duration(min(ms, 1<<31-1) * float64(time.Millisecond))
}

func (l *agentLoop) runUntil(done func() bool) error {
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for !done() {
		if err := l.group.ctx.Err(); err != nil {
			return err
		}
		if l.rt.HasPendingJobs() {
			if err := l.rt.RunJobs(); err != nil {
				return err
			}
			continue
		}
		next := -1
		for i, t := range l.timers {
			if next < 0 || t.at.Before(l.timers[next].at) {
				next = i
			}
		}
		if next >= 0 && !time.Now().Before(l.timers[next].at) {
			fn := l.timers[next].fn
			l.timers = slices.Delete(l.timers, next, next+1)
			if _, err := fn.Call(js.Undefined); err != nil {
				return err
			}
			continue
		}
		select {
		case <-tick.C:
		case <-l.group.ctx.Done():
			return l.group.ctx.Err()
		}
	}
	return nil
}
