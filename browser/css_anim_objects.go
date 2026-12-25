package browser

// The CSSAnimation and CSSTransition objects of the animations and
// transitions css_anim.go runs (getAnimations). A script gets them when it
// asks: until then an animation is the engine's alone. webapis.js keeps an
// object's timing model as it does for element.animate(); it takes the
// engine's times when they changed (cssAnimState), and tells what a script
// changed (cssAnimSync).

import (
	"math"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// cssClock is the time an effect plays at.
type cssClock struct {
	start float64 // timeline ms: local time = (now - start) * rate
	hold  float64 // the local time while held
	held  bool
	rate  float64
	idle  bool // no current time: no value
}

func (e *cssClock) local(now float64) (float64, bool) {
	switch {
	case e.idle:
		return 0, false
	case e.held:
		return e.hold, true
	}
	return (now - e.start) * e.rate, true
}

// cssAnimObject is the engine's side of a CSSAnimation (an) or a
// CSSTransition (tr).
type cssAnimObject struct {
	obj     *js.Object
	k       cssStyleKey
	an      *cssAnimation
	tr      *cssTransition
	gen     int  // bumped when the engine changed something
	pending bool // the object was told it is pending
	timing  bool // the change is of the timing or the keyframes too
	gone    int  // cssAnimCanceled or cssAnimDone
	posted  bool // the object will be told
}

const (
	cssAnimCanceled = 1 + iota // the style has it no more
	cssAnimDone                // a transition is at its end
)

// at is the timeline time a transition is at when it is now: its own once a
// script controls it.
func (t *cssTransition) at(now float64) float64 {
	if t.clock == nil {
		return now
	}
	l, _ := t.clock.local(now)
	return t.start - t.delay + l
}

// when returns how long it takes from now until the transition is at the
// timeline time x; ok false when it doesn't get there.
func (t *cssTransition) when(x, now float64) (ms float64, ok bool) {
	d := x - t.at(now)
	switch {
	case d <= 0:
		return 0, true
	case t.clock == nil:
		return d, true
	case t.clock.held || t.clock.rate <= 0:
		return 0, false
	}
	return d / t.clock.rate, true
}

// cssAnimTold notes that the engine changed what a script's object of an
// animation shows, and tells the object, in a task: it may have a promise
// to settle.
func (c *Context) cssAnimTold(o *cssAnimObject, timing bool, gone int) {
	if o == nil {
		return
	}
	o.gen++
	o.timing = o.timing || timing
	if o.gone == 0 {
		o.gone = gone
	}
	if o.posted {
		return
	}
	o.posted = true
	c.addTimer(newFn(c.realm(), "", func(*js.Call) (js.Value, error) {
		o.posted = false
		if fn := c.cssAnims().told; fn != nil {
			_, _ = c.Call(fn, js.Undefined, o.obj.Value())
		}
		return js.Undefined, nil
	}), 0, false, nil)
}

// cssAnimListed is an animation or transition getAnimations returns.
type cssAnimListed struct {
	k  cssStyleKey
	an *cssAnimation
	tr *cssTransition
}

var cssAnimPseudoOrder = []string{"", "marker", "before", "after", "backdrop"}

// cssAnimsUnder lists the running animations and transitions of n, or with
// deep those of its tree's elements under it and of their pseudo-elements,
// in composite order: transitions first, each by element.
func (c *Context) cssAnimsUnder(n *html.Node, deep bool) (out []cssAnimListed) {
	a := c.cssAnims()
	st := c.cssValidateCache()
	switch {
	case n.Type == html.ElementNode && !deep:
		if c.isConnected(n) {
			c.cssStyleOf(n, "") // (starts its transitions)
		}
	case st.transRules && c.readyState != "loading":
		c.cssTransFlush(a)
	}
	now := c.cssAnimFrame()
	root := rootOf(n)
	under := func(k cssStyleKey) bool {
		if !deep {
			return k.n == n && k.pseudo == ""
		}
		if rootOf(k.n) != root {
			return false
		}
		for p := k.n; p != nil; p = p.Parent {
			if p == n {
				return true
			}
		}
		return false
	}
	for k, ts := range a.trans {
		if !under(k) || !cssAnimShown(k.pseudo) {
			continue
		}
		for _, t := range ts {
			if t.at(now) < t.start+t.duration {
				out = append(out, cssAnimListed{k: k, tr: t})
			}
		}
	}
	for k, ans := range a.anims {
		if !under(k) {
			continue
		}
		for _, an := range ans {
			out = append(out, cssAnimListed{k: k, an: an})
		}
	}
	slices.SortStableFunc(out, func(x, y cssAnimListed) int {
		switch {
		case (x.tr != nil) != (y.tr != nil):
			if x.tr != nil {
				return -1
			}
			return 1
		case x.k.n != y.k.n:
			return documentPosition(x.k.n, y.k.n)
		case x.k.pseudo != y.k.pseudo:
			return slices.Index(cssAnimPseudoOrder, x.k.pseudo) - slices.Index(cssAnimPseudoOrder, y.k.pseudo)
		case x.tr != nil && x.tr.seq != y.tr.seq:
			return x.tr.seq - y.tr.seq
		case x.tr != nil:
			return strings.Compare(x.tr.prop, y.tr.prop)
		}
		return 0 // (an element's animations are in the order of their names)
	})
	return out
}

// cssJSProp is a property's name in a keyframe object.
func cssJSProp(name string) string {
	switch {
	case strings.HasPrefix(name, "--"):
		return name
	case name == "float":
		return "cssFloat"
	case name == "offset":
		return "cssOffset"
	}
	var sb strings.Builder
	up := false
	for _, r := range name {
		if r == '-' {
			up = sb.Len() > 0 || strings.HasPrefix(name, "-webkit-")
			continue
		}
		if up {
			r = r - 'a' + 'A'
			up = false
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// jsTiming is the timing of a listed animation as getTiming() returns it.
func (l *cssAnimListed) jsTiming(vm *js.Realm) js.Value {
	o := vm.NewObject()
	set := func(k string, v js.Value) { _ = o.Set(k, v) }
	tm, ease := cssTiming{iterations: 1, direction: "normal", fill: "backwards"}, "linear"
	if l.an != nil {
		tm = l.an.eff.tm
	} else {
		tm.delay, tm.duration, ease = l.tr.delay, l.tr.duration, l.tr.ease
	}
	set("delay", js.Number(tm.delay))
	set("direction", js.Str(tm.direction))
	set("duration", js.Number(tm.duration))
	set("easing", js.Str(ease))
	set("endDelay", js.Number(tm.endDelay))
	set("fill", js.Str(tm.fill))
	set("iterationStart", js.Number(tm.iterStart))
	set("iterations", js.Number(tm.iterations))
	return o.Value()
}

// jsKeyframes are the keyframes of a listed animation as getKeyframes()
// returns them: with computed values, and those of the element where the
// rule sets none for the start or the end.
func (c *Context) jsKeyframes(l *cssAnimListed) js.Value {
	vm := c.realm()
	var out []js.Value
	frame := func(offset float64, easing, composite string, props []string, value func(prop string) string) {
		o := vm.NewObject()
		_ = o.Set("offset", js.Number(offset))
		_ = o.Set("easing", js.Str(easing))
		_ = o.Set("composite", js.Str(composite))
		for _, p := range props {
			_ = o.Set(cssJSProp(p), js.Str(value(p)))
		}
		_ = o.Set("computedOffset", js.Number(offset))
		out = append(out, o.Value())
	}
	if t := l.tr; t != nil {
		frame(0, "linear", "auto", []string{t.prop}, func(string) string { return t.from })
		frame(1, "linear", "auto", []string{t.prop}, func(string) string { return t.to })
		return vm.NewArray(out...).Value()
	}
	es := c.cssStyleOf(l.k.n, l.k.pseudo)
	base := &cssElemStyle{n: l.k.n, pseudo: l.k.pseudo, matched: es.baseMatched(), parent: es.parent}
	own := func(prop string) string { return c.cssKeyframeValue(base, prop) }
	type kf struct {
		offset float64
		easing string
		props  []string
		from   map[string]*cssFrame
	}
	var frames []*kf
	for _, f := range l.an.eff.frames {
		ease := l.an.ease
		if d, ok := f.block.lookup("animation-timing-function"); ok && !d.important {
			ease = d.value
		}
		var to *kf
		if n := len(frames); n > 0 && frames[n-1].offset == f.offset && frames[n-1].easing == ease {
			to = frames[n-1]
		} else {
			to = &kf{offset: f.offset, easing: ease, from: map[string]*cssFrame{}}
			frames = append(frames, to)
		}
		for _, p := range cssFrameProps(f.block, map[string]bool{}, nil) {
			if to.from[p] == nil {
				to.props = append(to.props, p)
			}
			to.from[p] = f
		}
	}
	missing := func(offset float64) (props []string) {
		for _, p := range l.an.eff.props {
			if !slices.ContainsFunc(frames, func(f *kf) bool { return f.offset == offset && f.from[p] != nil }) {
				props = append(props, p)
			}
		}
		return props
	}
	atStart, atEnd := missing(0), missing(1)
	if len(frames) == 0 || frames[0].offset != 0 {
		frame(0, l.an.ease, "replace", atStart, own)
		atStart = nil
	}
	for i, f := range frames {
		props := f.props
		if i == 0 {
			props = append(props, atStart...)
		}
		if i == len(frames)-1 && f.offset == 1 {
			props = append(props, atEnd...)
			atEnd = nil
		}
		frame(f.offset, f.easing, "auto", props, func(p string) string {
			if from := f.from[p]; from != nil {
				return c.cssFrameValue(from, base, p)
			}
			return own(p)
		})
	}
	if len(frames) == 0 || frames[len(frames)-1].offset != 1 {
		frame(1, l.an.ease, "replace", atEnd, own)
	}
	return vm.NewArray(out...).Value()
}

// installAnimObjects adds the helpers webapis.js uses for the objects of
// CSS animations and transitions.
func (c *Context) installAnimObjects(nat *js.Object) {
	fn := func(name string, f func(call *js.Call) js.Value) {
		_ = nat.Set(name, newFn(c.realm(), name, func(call *js.Call) (js.Value, error) { return f(call), nil }))
	}
	var listed []cssAnimListed
	// cssAnimList(node, deep): what getAnimations lists for the CSS of node,
	// each the object of an animation or, if it has none yet, what to make
	// one of.
	fn("cssAnimList", func(call *js.Call) js.Value {
		listed = nil
		n := c.nodeArg(call.Arg(0))
		if n == nil || c.css == nil || !c.css.animRules && !c.css.transRules && c.css.anim == nil {
			return c.realm().NewArray().Value()
		}
		vm := c.realm()
		listed = c.cssAnimsUnder(n, call.Bool(1))
		out := make([]js.Value, 0, len(listed))
		for i := range listed {
			l := &listed[i]
			o, name := l.object(), ""
			if o != nil {
				out = append(out, o.obj.Value())
				continue
			}
			if l.an != nil {
				name = l.an.name
			} else {
				name = l.tr.prop
			}
			pseudo := js.Null
			if l.k.pseudo != "" {
				pseudo = js.Str("::" + l.k.pseudo)
			}
			out = append(out, vm.NewArray(js.Bool(l.tr != nil), js.Str(name), c.wrap(l.k.n), pseudo, l.jsTiming(vm), c.jsKeyframes(l)).Value())
		}
		return vm.NewArray(out...).Value()
	})
	// cssAnimBind(i, obj): obj is the object of the i'th listed.
	fn("cssAnimBind", func(call *js.Call) js.Value {
		i := int(toInt(call.Arg(0)))
		obj, ok := asObj(call.Arg(1))
		if !ok || i < 0 || i >= len(listed) || listed[i].object() != nil {
			return js.Undefined
		}
		l := &listed[i]
		o := &cssAnimObject{obj: obj, k: l.k, an: l.an, tr: l.tr, gen: 1}
		if l.an != nil {
			l.an.obj = o
		} else {
			l.tr.obj = o
		}
		a := c.cssAnims()
		if a.objects == nil {
			a.objects = map[*js.Object]*cssAnimObject{}
		}
		a.objects[obj] = o
		return js.Undefined
	})
	// cssAnimHook(fn): fn is called with an object whose animation changed.
	fn("cssAnimHook", func(call *js.Call) js.Value {
		if f, ok := assertFunction(call.Arg(0)); ok {
			c.cssAnims().told = f
		}
		return js.Undefined
	})
	// cssAnimState(obj, gen, own): undefined when nothing changed since gen
	// (one pending is not any more, unless a script plays it: own), else
	// [gen, start, hold, rate, pending, gone, timing, keyframes]: pending is
	// 1 for playing and 2 for pausing.
	fn("cssAnimState", func(call *js.Call) js.Value {
		obj, _ := asObj(call.Arg(0))
		a := c.cssAnims()
		o := a.objects[obj]
		if o == nil {
			return js.Undefined
		}
		c.cssValidateCache() // (a change of the style may have ended it)
		if o.tr != nil && c.isConnected(o.k.n) {
			c.cssStyleOf(o.k.n, "")
		}
		now := c.cssAnimFrame()
		if o.gen == int(toInt(call.Arg(1))) && (!o.pending || call.Bool(2)) {
			return js.Undefined
		}
		var clock cssClock
		turn := uint64(0)
		if o.an != nil {
			clock, turn = o.an.eff.cssClock, o.an.turn
		} else {
			clock, turn = cssClock{start: o.tr.start - o.tr.delay, rate: 1}, o.tr.turn
			if o.tr.clock != nil {
				clock, turn = *o.tr.clock, 0
			}
		}
		o.pending = o.gone == 0 && !clock.idle && c.page != nil && turn == c.page.turn
		start, hold, pending := js.Null, js.Null, 0
		switch {
		case o.pending:
			l, _ := clock.local(now)
			// Rounding a small timeline subtraction error can produce -0.
			// A just-started transition exposes positive zero to script.
			l = math.Round(l*1000) / 1000
			if l == 0 {
				l = 0
			}
			hold, pending = js.Number(l), 1
			if clock.held {
				pending = 2
			}
		case clock.idle:
		case clock.held:
			hold = js.Number(clock.hold)
		default:
			start = js.Number(clock.start)
		}
		timing, frames := js.Null, js.Null
		if o.timing && o.gone == 0 {
			l := cssAnimListed{k: o.k, an: o.an, tr: o.tr}
			timing, frames = l.jsTiming(c.realm()), c.jsKeyframes(&l)
		}
		o.timing = false
		if o.gone != 0 {
			delete(a.objects, obj)
		}
		return c.realm().NewArray(js.Number(float64(o.gen)), start, hold, js.Number(clock.rate), js.Number(float64(pending)),
			js.Number(float64(o.gone)), timing, frames).Value()
	})
	// cssAnimSync(obj, start, hold, rate, controls, timing, frames): what a
	// script made of the animation, which has no time without start and
	// hold. With controls it played or paused it: animation-play-state no
	// longer does. Null timing or frames are as they were. It returns the
	// state's gen, -1 when the object is on its own from here.
	fn("cssAnimSync", func(call *js.Call) js.Value {
		obj, _ := asObj(call.Arg(0))
		a := c.cssAnims()
		o := a.objects[obj]
		if o == nil {
			return js.Number(-1)
		}
		clock := cssClock{rate: toNum(call.Arg(3))}
		switch start, hold := call.Arg(1), call.Arg(2); {
		case !isNullish(hold):
			clock.held, clock.hold = true, toNum(hold)
		case !isNullish(start):
			clock.start = toNum(start)
		default:
			clock.idle = true
		}
		o.pending = false
		if t := o.tr; t != nil {
			if clock.idle {
				t.obj = nil
				delete(a.objects, obj)
				c.cssTransCancel(o.k, t.prop)
				c.cssAnimChanged(o.k)
				return js.Number(-1)
			}
			if !isNullish(call.Arg(5)) {
				var e cssEffect
				c.cssWebTiming(&e, call.Arg(5))
				t.start += e.tm.delay - t.delay
				t.delay, t.duration = e.tm.delay, e.tm.duration
				if e.tm.easing != nil {
					t.easing = e.tm.easing
				}
			}
			t.clock = &clock
			if t.timer != 0 {
				c.clearTimer(t.timer)
				t.timer = 0
			}
			c.cssTransSchedule(o.k, t)
			c.cssAnimChanged(o.k)
			return js.Number(float64(o.gen))
		}
		an := o.an
		an.scripted = an.scripted || call.Bool(4)
		if !isNullish(call.Arg(5)) {
			def := an.eff.defEase
			c.cssWebTiming(&an.eff, call.Arg(5))
			an.eff.defEase, an.timed = def, true
		}
		if !isNullish(call.Arg(6)) {
			c.cssWebFrames(&an.eff, call.Arg(6))
			an.framed = true
		}
		now := c.cssAnimFrame()
		if clock.idle {
			c.cssAnimCancelEvent(o.k, an)
		}
		an.eff.cssClock = clock
		an.eff.pend++ // (it starts when the script says)
		an.turn = 0
		l, ok := clock.local(now)
		ph := cssPhaseBefore
		if ok {
			ph = an.eff.tm.phase(l, clock.rate < 0)
		}
		if ph != cssPhaseAfter {
			an.ended = false
		}
		an.iter = 0
		if ph == cssPhaseBefore {
			an.started = false
		} else if d := an.eff.tm.duration; d > 0 {
			an.iter = math.Floor((l - an.eff.tm.delay) / d)
		}
		c.cssAnimReschedule(o.k, an)
		c.cssAnimChanged(o.k)
		return js.Number(float64(o.gen))
	})
}

func (l *cssAnimListed) object() *cssAnimObject {
	if l.an != nil {
		return l.an.obj
	}
	return l.tr.obj
}

// cssAnimWantsIteration reports whether a listener waits for
// animationiteration: only then does an animation fire it.
func (c *Context) cssAnimWantsIteration() bool { return c.iterationEvents }

// cssAnimListen notes that a listener for typ was added.
func (c *Context) cssAnimListen(typ string) {
	if c.iterationEvents || !strings.EqualFold(typ, "animationiteration") && !strings.EqualFold(typ, "webkitAnimationIteration") {
		return
	}
	c.iterationEvents = true
	if c.css == nil || c.css.anim == nil {
		return
	}
	for k, ans := range c.css.anim.anims {
		for _, an := range ans {
			c.cssAnimReschedule(k, an)
		}
	}
}

// cssEaseText is a timing function as an effect's timing shows it.
func cssEaseText(s string) string {
	if s = strings.TrimSpace(s); s == "" {
		return "ease"
	}
	return s
}
