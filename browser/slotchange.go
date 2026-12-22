package browser

import "github.com/adrianliechti/scout/html"

// Slot change signals (DOM "signal a slot change"): after a mutation that
// can change slot assignment, the slots of the affected shadow root are
// re-evaluated and those whose assigned nodes changed get a slotchange
// event when mutation observers are notified.

// slotMutation looks at a DOM change for slot assignment effects.
func (c *Context) slotMutation(rec *mutationRecord) {
	if !c.shadowHosts.some() && !c.slotAssigned.some() {
		return
	}
	t := rec.target
	switch rec.typ {
	case "childList":
		if r := c.shadowRoots.get(t); r != nil {
			c.refreshSlots(r) // the host's children changed
		}
		if isSlot(t) && c.shadowHosts.get(rootOf(t)) != nil && len(c.slottables(t)) == 0 {
			c.signalSlotChange(t) // its fallback content changed
		}
		hasSlot := func(list []*html.Node) bool {
			for _, n := range list {
				if isSlot(n) || findFirst(n, isSlot) != nil {
					return true
				}
			}
			return false
		}
		if hasSlot(rec.added) {
			if root := rootOf(t); c.shadowHosts.get(root) != nil {
				c.refreshSlots(root)
			}
		}
		for _, n := range rec.removed {
			if !hasSlot([]*html.Node{n}) {
				continue
			}
			if root := rootOf(t); c.shadowHosts.get(root) != nil {
				c.refreshSlots(root)
			}
			c.refreshSlots(n) // removed slots lose their assigned nodes
		}
	case "attributes":
		switch {
		case rec.attrName == "slot" && t.Parent != nil && c.shadowRoots.get(t.Parent) != nil:
			c.refreshSlots(c.shadowRoots.get(t.Parent))
		case rec.attrName == "name" && isSlot(t):
			if root := rootOf(t); c.shadowHosts.get(root) != nil {
				c.refreshSlots(root)
			}
		}
	}
}

// refreshSlots recomputes the assigned nodes of the slots in root's tree
// (root itself included) and signals the ones that changed.
func (c *Context) refreshSlots(root *html.Node) {
	visit := func(s *html.Node) {
		now := c.slottables(s)
		if sameNodes(now, c.slotAssigned.get(s)) {
			return
		}
		if c.css != nil && (len(now) == 0) != (len(c.slotAssigned.get(s)) == 0) {
			// its fallback content is rendered now, or no longer
			for ch := s.FirstChild; ch != nil; ch = ch.NextSibling {
				c.cssChangedTree(ch)
			}
		}
		if len(now) == 0 {
			c.slotAssigned.del(s)
		} else {
			c.slotAssigned.set(s, now)
		}
		c.signalSlotChange(s)
	}
	if isSlot(root) {
		visit(root)
	}
	walkDescendants(root, func(n *html.Node) bool {
		if isSlot(n) {
			visit(n)
		}
		return true
	})
}

func sameNodes(a, b []*html.Node) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (c *Context) signalSlotChange(s *html.Node) {
	for _, x := range c.signalSlots {
		if x == s {
			return
		}
	}
	c.signalSlots = append(c.signalSlots, s)
	if !c.mutationDeliveryQueued {
		c.mutationDeliveryQueued = true
		c.queueMicrotask(c.deliverMutations)
	}
}

// fireSlotChanges fires slotchange at the signaled slots (the end of
// "notify mutation observers").
func (c *Context) fireSlotChanges(slots []*html.Node) {
	for _, s := range slots {
		if c.disposed {
			return
		}
		c.fire(s, "slotchange", true, false)
	}
}
