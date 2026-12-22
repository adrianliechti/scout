package browser

import "github.com/adrianliechti/scout/js"

// Script-implemented event targets can have an event parent, the way the
// IndexedDB spec's "get the parent" makes request events propagate to the
// transaction and then to the connection. The event path of a target that is
// not a node follows these links (see eventPath).

// installEventParents adds N.setEventParent(target, parent); a non-object
// parent removes the link.
func (c *Context) installEventParents() {
	_ = c.native().Set("setEventParent", newFn(c.realm(), "setEventParent", func(call *js.Call) (js.Value, error) {
		child, ok := asObj(call.Arg(0))
		if !ok {
			return js.Undefined, nil
		}
		if p, ok := asObj(call.Arg(1)); ok && p != child {
			if c.eventParents == nil {
				c.eventParents = map[*js.Object]*js.Object{}
			}
			c.eventParents[child] = p
		} else {
			delete(c.eventParents, child)
		}
		return js.Undefined, nil
	}))
	// N.hasEventListeners(target): whether target has a listener added
	// with addEventListener (XHR's upload listener flag)
	_ = c.native().Set("hasEventListeners", newFn(c.realm(), "hasEventListeners", func(call *js.Call) (js.Value, error) {
		if t, ok := asObj(call.Arg(0)); ok {
			for _, l := range c.listeners[t] {
				if !l.removed {
					return js.Bool(true), nil
				}
			}
		}
		return js.Bool(false), nil
	}))
	// N.setMessageData(event, data): a message's data as sent, undefined
	// included (MessageEventInit's data defaults to null)
	_ = c.native().Set("setMessageData", newFn(c.realm(), "setMessageData", func(call *js.Call) (js.Value, error) {
		if ev, ok := asObj(call.Arg(0)); ok {
			c.setEventField(ev, "data", call.Arg(1))
		}
		return js.Undefined, nil
	}))
}

// scriptEventPath extends path (holding a non-node target) with the target's
// event parents.
func (c *Context) scriptEventPath(path []*js.Object) []*js.Object {
	for p := c.eventParents[path[0]]; p != nil && len(path) < 32; p = c.eventParents[p] {
		path = append(path, p)
	}
	return path
}
