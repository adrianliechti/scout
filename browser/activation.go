package browser

import "time"

// transientActivationDuration is how long a user activation stays
// transient (navigator.userActivation.isActive): Chrome's 5 seconds.
const transientActivationDuration = 5 * time.Second

// notifyActivation is HTML's activation notification, run for a trusted
// activation-triggering input event (mouse press, touch release, keydown
// other than Escape): the document's window and its ancestors' get sticky
// and transient activation.
func (c *Context) notifyActivation() {
	now := time.Now()
	c.activation = now
	c.sel.watchers.activated()
	if c.fr != nil && c.fr.frame != nil {
		for f := c.fr.frame.parent; f != nil; f = f.parent {
			if f.ctx != nil {
				f.ctx.activation = now
			}
		}
	}
}

// UserGesture gives the document a user activation (CDP's userGesture).
func (c *Context) UserGesture() { c.notifyActivation() }

// activationState reports sticky activation (hasBeenActive) and
// transient activation (isActive).
func (c *Context) activationState() (sticky, transient bool) {
	if c.activation.IsZero() {
		return false, false
	}
	return true, time.Since(c.activation) < transientActivationDuration
}

// consumeActivation expires this gesture in the document and in ancestors
// notified by the same input.
func (c *Context) consumeActivation() {
	for f := c.bctx(); f != nil; f = f.parent {
		if f.ctx != nil && f.ctx != c && f.ctx.activation == c.activation {
			f.ctx.activation = f.ctx.activation.Add(-transientActivationDuration)
		}
	}
	c.activation = c.activation.Add(-transientActivationDuration)
}
