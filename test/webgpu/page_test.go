// Package webgpu_test runs real WebGPU pages in Scout. No page scripts are
// linked into Scout or fetched by the normal Go test suite.
package webgpu_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

func loadPage(t testing.TB, opts browser.Options, url, initScript string, timeout time.Duration) (*browser.Page, <-chan string, <-chan error) {
	t.Helper()
	b := browser.New(opts)
	t.Cleanup(b.Close)
	p := b.NewPage()
	complete := make(chan string, 1)
	failure := make(chan error, 1)
	fail := func(err error) {
		select {
		case failure <- err:
		default:
		}
	}
	p.Subscribe(func(event browser.Event) {
		switch e := event.(type) {
		case browser.ExceptionEvent:
			fail(fmt.Errorf("%s\n%s", e.Message, e.Stack))
		case browser.ConsoleEvent:
			if e.Level == "error" {
				fail(errors.New(e.Text))
			}
		case browser.BindingCalledEvent:
			switch e.Name {
			case "scoutGPUReady":
				select {
				case complete <- e.Payload:
				default:
					fail(errors.New("unexpected duplicate page completion"))
				}
			case "scoutGPUFailed":
				fail(errors.New(e.Payload))
			}
		}
	})
	// A queue error and completion can arrive in the same turn. Avoid
	// losing an error to select choosing completion on the last iteration.
	t.Cleanup(func() {
		select {
		case err := <-failure:
			t.Error(err)
		default:
		}
	})
	p.AddBinding("scoutGPUReady")
	p.AddBinding("scoutGPUFailed")
	if initScript != "" {
		p.AddInitScript(initScript)
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	if err := p.Navigate(ctx, url); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-failure:
		t.Fatal(err)
	case msg := <-complete:
		t.Log(msg)
	case <-ctx.Done():
		t.Fatal("page init:", ctx.Err())
	}
	return p, complete, failure
}
