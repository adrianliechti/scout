package browser

import (
	"slices"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Mutation observers. The nodes they observe hold them (DOM "registered
// observer list"), so that an observer goes with the last of its nodes and
// its script object, and a change is seen by looking at the nodes above it
// only, whatever else of the page is observed.

type mutationObserver struct {
	ctx      *Context // the world it was made in, which gets its records
	obj      *js.Object
	callback callable
	seq      int // observers are called in the order they were made
	pending  bool
	nodes    nodeList // the observed nodes
	records  []mutationRecord
	// transient are the nodes that went out of an observed tree since the
	// last call, which it observes until the next one.
	transient []*html.Node
}

// An observerReg is an entry of a node's registered observer list.
type observerReg struct {
	mo     *mutationObserver
	opts   observerOptions
	source *observerReg // of a transient one
}

// observe registers mo with target, or changes what it looks for there.
func (mo *mutationObserver) observe(target *html.Node, opts observerOptions) {
	p := mo.ctx.page
	regs := p.observerRegs.get(target)
	for _, r := range regs {
		if r.mo == mo && r.source == nil {
			mo.dropTransient(r)
			r.opts = opts
			return
		}
	}
	p.observerRegs.set(target, append(regs, &observerReg{mo: mo, opts: opts}))
	mo.nodes.add(target)
}

func (mo *mutationObserver) disconnect() {
	for _, n := range mo.nodes.all() {
		mo.unregister(n, func(*observerReg) bool { return true })
	}
	mo.nodes, mo.records = nodeList{}, nil
	mo.dropTransient(nil)
}

// unregister removes those registrations of mo with n that drop accepts.
func (mo *mutationObserver) unregister(n *html.Node, drop func(*observerReg) bool) {
	m := &mo.ctx.page.observerRegs
	regs := slices.DeleteFunc(slices.Clone(m.get(n)), func(r *observerReg) bool { return r.mo == mo && drop(r) })
	if len(regs) == 0 {
		m.del(n)
	} else {
		m.set(n, regs)
	}
}

// dropTransient removes mo's transient registrations that come from of
// (nil: all).
func (mo *mutationObserver) dropTransient(of *observerReg) {
	for _, n := range mo.transient {
		mo.unregister(n, func(r *observerReg) bool { return r.source != nil && (of == nil || r.source == of) })
	}
	if of == nil {
		mo.transient = nil
	}
}

// dropObservers lets the nodes of other documents go of the observers of
// c, which goes away.
func (c *Context) dropObservers() {
	for _, mo := range c.mutationObservers.all() {
		mo.disconnect()
	}
}

// wants reports whether o asks for rec, a change of a descendant (sub) or
// of the node itself.
func (o *observerOptions) wants(rec *mutationRecord, sub bool) bool {
	if sub && !o.subtree {
		return false
	}
	switch rec.typ {
	case "childList":
		return o.childList
	case "attributes": // (an empty filter matches nothing)
		return o.attributes && (o.attributeFilter == nil || slices.Contains(o.attributeFilter, rec.attrName))
	}
	return o.characterData
}

// notifyObservers queues rec for the interested mutation observers (DOM
// "queue a mutation record").
func (c *Context) notifyObservers(rec mutationRecord) {
	p := c.page
	if !p.observerRegs.some() {
		return
	}
	type interest struct {
		mo       *mutationObserver
		oldValue bool
	}
	var few [4]interest
	found := few[:0]
	queued := false
	for n := rec.target; n != nil; n = n.Parent {
		for _, r := range p.observerRegs.get(n) {
			if r.mo.ctx.disposed {
				continue
			}
			if len(rec.removed) > 0 && r.opts.subtree {
				// what happens in the removed trees is seen until the
				// observer is called
				src := r
				if r.source != nil {
					src = r.source
				}
				for _, x := range rec.removed {
					p.observerRegs.set(x, append(slices.Clip(p.observerRegs.get(x)), &observerReg{mo: r.mo, opts: r.opts, source: src}))
					r.mo.transient = append(r.mo.transient, x)
				}
				p.pendObserver(r.mo)
				queued = true
			}
			if !r.opts.wants(&rec, n != rec.target) {
				continue
			}
			old := rec.typ == "attributes" && r.opts.attributeOldValue || rec.typ == "characterData" && r.opts.characterDataOldValue
			if i := slices.IndexFunc(found, func(f interest) bool { return f.mo == r.mo }); i >= 0 {
				found[i].oldValue = found[i].oldValue || old
			} else {
				found = append(found, interest{r.mo, old})
			}
		}
	}
	for _, f := range found {
		r := rec
		if !f.oldValue {
			r.oldValue = nil
		}
		f.mo.records = append(f.mo.records, r)
		p.pendObserver(f.mo)
		queued = true
	}
	if queued && !c.mutationDeliveryQueued {
		c.mutationDeliveryQueued = true
		c.queueMicrotask(c.deliverMutations)
	}
}

func (p *Page) pendObserver(mo *mutationObserver) {
	if !mo.pending {
		mo.pending = true
		p.pendingObservers = append(p.pendingObservers, mo)
	}
}

// deliverMutations calls the mutation observers that have records (DOM
// "notify mutation observers").
func (c *Context) deliverMutations() {
	c.mutationDeliveryQueued = false
	slots := c.signalSlots
	c.signalSlots = nil
	mos := c.page.pendingObservers
	c.page.pendingObservers = nil
	slices.SortFunc(mos, func(a, b *mutationObserver) int { return a.seq - b.seq })
	for _, mo := range mos {
		mo.pending = false
		mo.dropTransient(nil)
		recs := mo.records
		mo.records = nil
		if len(recs) == 0 || mo.ctx.realmIfMade == nil || mo.ctx.disposed || (mo.ctx != c && mo.ctx.mainWorld != nil && !mo.ctx.inDocument()) {
			continue
		}
		_, _ = mo.ctx.Call(mo.callback, mo.obj.Value(), mo.ctx.recordsToJS(recs), mo.obj.Value())
	}
	c.fireSlotChanges(slots)
}

func (c *Context) installMutationObserver() {
	c.installMutationRecord()
	cl := c.defineClass("MutationObserver", nil, func(call *js.Call, this *js.Object) (*js.Object, error) {
		if call.Len() == 0 {
			return nil, js.TypeError("Failed to construct 'MutationObserver': 1 argument required, but only 0 present.")
		}
		fn, ok := assertFunction(call.Arg(0))
		if !ok {
			return nil, js.TypeError("Failed to construct 'MutationObserver': parameter 1 is not of type 'Function'.")
		}
		c.page.observerSeq++
		mo := &mutationObserver{ctx: c, obj: this, callback: fn, seq: c.page.observerSeq}
		this.SetHost(mo)
		c.mutationObservers.add(mo)
		return nil, nil
	})
	get := func(this js.Value) *mutationObserver {
		if o := this.Object(); o != nil {
			if mo, ok := o.Host().(*mutationObserver); ok {
				return mo
			}
		}
		c.throwType("Illegal invocation")
		return nil
	}
	cl.method("observe", func(call *js.Call) (js.Value, error) {
		mo := get(call.This())
		target := c.nodeArg(call.Arg(0))
		if target == nil {
			return js.Undefined, js.TypeError("Failed to execute 'observe' on 'MutationObserver': parameter 1 is not of type 'Node'.")
		}
		var opts observerOptions
		o, _ := asObj(call.Arg(1))
		const failed = "Failed to execute 'observe' on 'MutationObserver': The options object "
		// member reads a boolean member of the options and whether it has it
		member := func(k string) (v, has bool) {
			if o == nil {
				return false, false
			}
			x := jsGet(o, k)
			return x.Truthy(), !x.IsUndefined()
		}
		opts.childList, _ = member("childList")
		opts.subtree, _ = member("subtree")
		attributes, hasAttributes := member("attributes")
		characterData, hasCharacterData := member("characterData")
		attributeOldValue, hasAttributeOldValue := member("attributeOldValue")
		characterDataOldValue, hasCharacterDataOldValue := member("characterDataOldValue")
		if o != nil {
			if f := jsGet(o, "attributeFilter"); !f.IsUndefined() {
				opts.attributeFilter = []string{}
				if err := exportTo(f, &opts.attributeFilter); err != nil {
					return js.Undefined, err
				}
			}
		}
		opts.attributes = attributes || !hasAttributes && (hasAttributeOldValue || opts.attributeFilter != nil)
		opts.characterData = characterData || !hasCharacterData && hasCharacterDataOldValue
		opts.attributeOldValue, opts.characterDataOldValue = attributeOldValue, characterDataOldValue
		switch {
		case !opts.childList && !opts.attributes && !opts.characterData && !attributeOldValue && opts.attributeFilter == nil && !characterDataOldValue:
			return js.Undefined, js.TypeError(failed + "must set at least one of 'attributes', 'characterData', or 'childList' to true.")
		case attributeOldValue && !opts.attributes:
			return js.Undefined, js.TypeError(failed + "may only set 'attributeOldValue' to true when 'attributes' is true or not present.")
		case opts.attributeFilter != nil && !opts.attributes:
			return js.Undefined, js.TypeError(failed + "may only set 'attributeFilter' when 'attributes' is true or not present.")
		case characterDataOldValue && !opts.characterData:
			return js.Undefined, js.TypeError(failed + "may only set 'characterDataOldValue' to true when 'characterData' is true or not present.")
		}
		mo.observe(target, opts)
		return js.Undefined, nil
	})
	cl.method("disconnect", func(call *js.Call) (js.Value, error) {
		mo := get(call.This())
		mo.disconnect()
		return js.Undefined, nil
	})
	cl.method("takeRecords", func(call *js.Call) (js.Value, error) {
		mo := get(call.This())
		v := c.recordsToJS(mo.records)
		mo.records = nil
		return v, nil
	})
	_ = c.window().Set("WebKitMutationObserver", cl.ctor.Value())
}
