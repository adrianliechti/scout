package main

import (
	"crypto/rand"
	"errors"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// A tab moves to another window with its page alive: scripts, form fields,
// history and media go on. The window that shows it lets go of it (leave):
// the app parks it, under an ID that the window passes on, and closes its
// socket. The socket of the window that takes it opens with that ID. The
// page needn't know: its window is resized, as if the user had done so.

// parkTime is how long a page waits for the window that takes it.
const parkTime = 15 * time.Second

type parkedTab struct {
	view  *view
	taken chan struct{} // closed once a window shows it
}

var (
	errOtherBrowser = errors.New("a private window doesn't share its tabs with others")
	errNotTaken     = errors.New("no window took the tab")
)

// park keeps a tab that no window shows, and returns its ID.
func (a *app) park(v *view) string {
	v.detachWindow()
	id := rand.Text()
	p := &parkedTab{view: v, taken: make(chan struct{})}
	a.mu.Lock()
	if a.parked == nil {
		a.parked = map[string]*parkedTab{}
	}
	a.parked[id] = p
	a.mu.Unlock()
	go func() {
		late := time.NewTimer(parkTime)
		defer late.Stop()
		select {
		case <-p.taken:
			return
		case <-late.C:
		case <-v.ctx.Done():
		case <-v.tab.Done():
		}
		a.mu.Lock()
		_, parked := a.parked[id]
		delete(a.parked, id)
		a.mu.Unlock()
		if parked {
			v.close()
		}
	}()
	return id
}

// adopt takes a parked tab, for a window whose pages are in b. It returns
// nil if there is none with that ID (the window opens the tab's address).
func (a *app) adopt(id string, b *browser.Browser) (*view, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.parked[id]
	if p == nil {
		return nil, nil
	}
	if p.view.browser != b {
		return nil, errOtherBrowser
	}
	delete(a.parked, id)
	close(p.taken)
	return p.view, nil
}

// waitTaken waits until a window shows the parked tab with that ID, for the
// window it comes from to have it back otherwise. "" is a tab without a
// page, whose address opens anew.
func (a *app) waitTaken(id string, done <-chan struct{}, limit time.Duration) error {
	a.mu.Lock()
	p := a.parked[id]
	a.mu.Unlock()
	if p == nil {
		return nil
	}
	late := time.NewTimer(limit)
	defer late.Stop()
	select {
	case <-p.taken:
		return nil
	case <-late.C:
	case <-done:
	}
	select {
	case <-p.taken: // (just now)
		return nil
	default:
		return errNotTaken
	}
}
