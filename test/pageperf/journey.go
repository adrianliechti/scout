package main

import (
	"fmt"
	"sync"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/engine"
	"github.com/adrianliechti/scout/test/internal/stability"
)

type phase struct {
	Name    string `json:"name"`
	Steps   int    `json:"steps,omitempty"`
	Skipped string `json:"skipped,omitempty"`
	stability.Trace
}

func (p phase) String() string {
	if p.Skipped != "" {
		return "skipped (" + p.Skipped + ")"
	}
	return p.Trace.String()
}

func (r *result) sample(p *browser.Page, name string, keep bool) error {
	t, err := stability.Collect(p, keep)
	if err != nil {
		return fmt.Errorf("%s samples: %w", name, err)
	}
	r.Shifts = append(r.Shifts, phase{Name: name, Trace: *t})
	return nil
}

type loadTiming struct {
	dcl, load float64
	err       error
}

// A previous document may still be streaming resources. Wait for the
// lifecycle events of the new loader and reject failed navigations.
func awaitLoad(p *browser.Page, start time.Time, timeout time.Duration, navigate func()) (loadTiming, error) {
	done := make(chan loadTiming, 1)
	var mu sync.Mutex
	var loader string
	var t loadTiming
	unsubscribe := p.Subscribe(func(e browser.Event) {
		mu.Lock()
		defer mu.Unlock()
		switch ev := e.(type) {
		case browser.NavigationFailedEvent:
			t.err = fmt.Errorf("%s: %w", ev.URL, ev.Err)
		case browser.NavigatedEvent:
			if ev.SameDocument || ev.URL == "about:blank" {
				return
			}
			loader, t = ev.LoaderID, loadTiming{}
			if ev.Status < 400 {
				return
			}
			t.err = fmt.Errorf("%s: HTTP %d", ev.URL, ev.Status)
		case browser.LifecycleEvent:
			if loader == "" || ev.LoaderID != loader {
				return
			}
			switch ev.Name {
			case "DOMContentLoaded":
				t.dcl = ms(time.Since(start))
				return
			case "load":
				t.load = ms(time.Since(start))
			default:
				return
			}
		default:
			return
		}
		select {
		case done <- t:
		default:
		}
	})
	defer unsubscribe()
	navigate()
	select {
	case result := <-done:
		return result, result.err
	case <-time.After(timeout):
		return loadTiming{}, fmt.Errorf("no load after %s", timeout)
	}
}

// journey keeps the same tab, history and cache across navigations.
func (r *result) journey(o options, tab *engine.Tab, p *browser.Page) error {
	visit := func(name string, start func()) error {
		if _, err := awaitLoad(p, time.Now(), o.timeout, start); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		time.Sleep(o.settle)
		return r.sample(p, name, false)
	}
	if o.reload {
		if err := visit("reload", tab.Reload); err != nil {
			return err
		}
	}
	if o.via != "" {
		if err := visit("visit", func() { tab.Navigate(o.via) }); err != nil {
			return err
		}
		if err := visit("back", tab.Back); err != nil {
			return err
		}
		return visit("forward", tab.Forward)
	}
	return nil
}
