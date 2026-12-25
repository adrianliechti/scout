package browser

// CSS animations, CSS transitions and the effects of Web Animations
// (webapis.js). Their values enter the cascade as two declaration blocks
// that cssStyleOf adds after an element's matched declarations: the
// animation origin (above normal declarations, below !important ones) and
// the transition origin (above all), CSS Cascade 5 §6.1. The blocks hold
// the effects' computed values at a sample time: the timeline time of the
// current animation frame (1/60 s), which stands still during a task.
// Nothing ticks: values are sampled when a style is read
// (getComputedStyle, layout, hit testing). When the frame time has moved
// on, cssValidateCache drops the styles of the elements whose effects may
// give other values (cssAnimTick), so infinite animations cost nothing
// while nobody looks. A block whose values did not change is the same
// block, so the style it is in stays in use.
//
// Transitions start when an element's style is computed after a change
// (cssTransCheck). On pages with transition rules a task after each change
// computes the dropped styles (cssTransFlush), as a browser's next frame
// would, so that transitions run even when nothing reads styles.
//
// Events are timers: animationstart/animationend and the transition
// events (animationiteration where a listener waits for it).

import (
	"hash/fnv"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
)

const cssFrameRate = 60
const cssFrameMs = 1000.0 / cssFrameRate

func cssFrameNumber(ms float64) float64 {
	return math.Floor(ms * cssFrameRate / 1000)
}

func cssFrameTime(n float64) float64 {
	return math.Round(n*cssFrameMs*1000) / 1000
}

// cssAnimState is a document's animations and transitions.
type cssAnimState struct {
	anims     map[cssStyleKey][]*cssAnimation     // CSS animations, of elements and their ::before and ::after
	scroll    map[*cssAnimation]cssScrollTimeline // scroll-driven animations (css_anim_scroll.go)
	scheduled bool                                // cssAnimUpdate is queued
	flushing  bool                                // cssTransFlush is queued
	watched   bool                                // in Page.effects
	turn      uint64                              // the page turn turnTime is the frame time of (cssAnimFrame)
	turnTime  float64
	turnSet   bool
	pend      []func(t float64) // effects started this turn, to start at the next (cssAnimPend)
	updating  bool
	candBuf   []int                                     // cssAnimCandidates
	seen      map[cssStyleKey]cssAnimSeen               // the style each animated element was last reconciled with
	trans     map[cssStyleKey]map[string]*cssTransition // running transitions
	web       map[*js.Object]*cssWebAnim                // Web Animations with an effect in effect
	webOf     map[*html.Node][]*cssWebAnim              // web by target, in composite order
	webSeq    int
	elems     map[cssStyleKey]*cssAnimElem
	gen       int                           // the layoutGen the queued steps are for (checkLayouts)
	last      map[cssStyleKey]*cssElemStyle // before-change styles (transitions)
	still     map[[2]*cssVals]bool          // pairs of styles between which nothing transitions (cssTransCheck)
	inherited map[[2]*cssElemStyle][]string // cssInheritedChanges
	sampled   float64                       // the sample time (timeline ms)
	behind    int                           // how many elems the last tick left behind (cssUnseen)
	endless   float64                       // the last sample of an endless animation in view
	objects   map[*js.Object]*cssAnimObject // what getAnimations returned (css_anim_objects.go)
	told      callable                      // tells an object that its animation changed
	transSeq  int                           // the last cssTransition.seq
}

// cssAnimElem is what the cascade keeps of an element's effects.
type cssAnimElem struct {
	base       *cssElemStyle // the style without effects, while its inputs hold
	animBlock  *cssDeclBlock
	transBlock *cssDeclBlock
	sig        uint64 // the effects' state at the last sample (cssAnimTick)
	// what cssUnseen found last, and for what; behind when the style is of
	// an older sample
	unseen, behind bool
	seenKey        cssUnseenKey
	seenAt         time.Time
}

func (c *Context) cssAnims() *cssAnimState {
	st := c.cssState()
	if st.anim == nil {
		st.anim = &cssAnimState{anims: map[cssStyleKey][]*cssAnimation{}, trans: map[cssStyleKey]map[string]*cssTransition{},
			web: map[*js.Object]*cssWebAnim{}, webOf: map[*html.Node][]*cssWebAnim{}, elems: map[cssStyleKey]*cssAnimElem{}, last: map[cssStyleKey]*cssElemStyle{}}
	}
	return st.anim
}

// cssAnimFrame is the timeline time of the current frame, in whole
// microseconds. Like a browser's animation clock it stands still during a
// task: a script reading styles in a loop sees one time, and a layout that
// takes longer than a frame does not invalidate itself.
func (c *Context) cssAnimFrame() float64 {
	t := cssFrameTime(cssFrameNumber(c.now()))
	p := c.page
	if p == nil {
		return t
	}
	a := c.cssAnims()
	if a.turnSet && a.turn == p.turn {
		return a.turnTime
	}
	a.turn, a.turnTime, a.turnSet = p.turn, t, true
	if pend := a.pend; len(pend) > 0 {
		a.pend = nil
		for _, f := range pend {
			f(t)
		}
	}
	return t
}

// cssAnimPend makes the effects that start at this turn's frame time
// start at the next frame's instead, as a browser starts them at the
// frame after the task that created them: the turn may have run long.
// fn moves a start time by the turns' difference.
func (c *Context) cssAnimPend(fn func(shift float64)) {
	a := c.cssAnims()
	at := c.cssAnimFrame()
	a.pend = append(a.pend, func(t float64) {
		if t > at {
			fn(t - at)
		}
	})
}

// cssAnimPlay starts (or resumes) a CSS animation at the current frame.
func (c *Context) cssAnimPlay(k cssStyleKey, an *cssAnimation) {
	an.eff.start = c.cssAnimFrameStart() - an.eff.hold
	an.eff.held = false
	an.eff.pend++
	seq := an.eff.pend
	if c.page != nil {
		c.cssAnimFrame()
		an.turn = c.page.turn
	}
	c.cssAnimPend(func(shift float64) {
		if an.eff.pend != seq || an.eff.held || an.ended {
			return
		}
		an.eff.start += shift
		c.cssAnimTold(an.obj, false, 0)
		c.cssAnimReschedule(k, an)
		c.cssAnimChanged(k)
	})
}

// ---------------------------------------------------------------------------
// Timing (Web Animations 1 §4.8)

// cssTiming is an effect's timing, in ms.
type cssTiming struct {
	delay, endDelay, duration, iterations, iterStart float64
	direction, fill                                  string
	easing                                           *cssEasing
}

const (
	cssPhaseBefore = iota + 1
	cssPhaseActive
	cssPhaseAfter
)

func (t *cssTiming) activeDuration() float64 {
	if t.duration == 0 || t.iterations == 0 {
		return 0
	}
	return t.duration * t.iterations
}

// elapsedEnd is the elapsedTime of the animationend event, in seconds.
func (t *cssTiming) elapsedEnd() float64 {
	if t.duration == 0 || t.iterations == 0 {
		return 0
	}
	return t.duration / 1000 * t.iterations
}

func (t *cssTiming) endTime() float64 {
	return math.Max(t.delay+t.activeDuration()+t.endDelay, 0)
}

func (t *cssTiming) phase(local float64, backwards bool) int {
	end := t.endTime()
	beforeActive := math.Max(math.Min(t.delay, end), 0)
	activeAfter := math.Max(math.Min(t.delay+t.activeDuration(), end), 0)
	switch {
	case local < beforeActive || backwards && local == beforeActive:
		return cssPhaseBefore
	case local > activeAfter || !backwards && local == activeAfter:
		return cssPhaseAfter
	}
	return cssPhaseActive
}

// progress returns the transformed progress of the effect at a local time;
// ok is false when the effect has no value then.
func (t *cssTiming) progress(local float64, backwards bool) (float64, int, bool) {
	ph := t.phase(local, backwards)
	active := t.activeDuration()
	var at float64
	switch ph {
	case cssPhaseBefore:
		if t.fill != "backwards" && t.fill != "both" {
			return 0, ph, false
		}
		at = math.Max(local-t.delay, 0)
	case cssPhaseAfter:
		if t.fill != "forwards" && t.fill != "both" {
			return 0, ph, false
		}
		at = math.Max(math.Min(local-t.delay, active), 0)
	default:
		at = local - t.delay
	}
	var overall float64
	if t.duration == 0 {
		if ph == cssPhaseBefore {
			overall = t.iterStart
		} else {
			overall = t.iterStart + t.iterations
		}
	} else {
		overall = t.iterStart + at/t.duration
	}
	var simple float64
	if math.IsInf(overall, 1) {
		simple = math.Mod(t.iterStart, 1)
	} else {
		simple = math.Mod(overall, 1)
	}
	if simple == 0 && ph != cssPhaseBefore && at == active && t.iterations != 0 && overall != 0 {
		simple = 1
	}
	iter := math.Floor(overall)
	if ph == cssPhaseAfter && math.IsInf(t.iterations, 1) {
		iter = math.Inf(1)
	} else if simple == 1 {
		iter--
	}
	forwards := true
	switch t.direction {
	case "reverse":
		forwards = false
	case "alternate", "alternate-reverse":
		d := iter
		if t.direction == "alternate-reverse" {
			d++
		}
		if !math.IsInf(d, 0) && math.Mod(d, 2) != 0 {
			forwards = false
		}
	}
	directed := simple
	if !forwards {
		directed = 1 - simple
	}
	before := ph == cssPhaseBefore && forwards || ph == cssPhaseAfter && !forwards
	return t.easing.at(directed, before), ph, true
}

// ---------------------------------------------------------------------------
// Keyframe effects

// cssEffect is a keyframe effect and the time it plays at.
type cssEffect struct {
	tm      cssTiming
	frames  []*cssFrame     // by offset
	props   []string        // the animated longhands
	reach   *cssEffectReach // what they change (cssEffect.reaches), once asked
	defEase *cssEasing      // the easing of keyframes without one
	cssClock
	pend int // bumped when it plays: its start waits for the next frame (cssAnimPend)
	// the base style the keyframes' values were computed with
	cBase   []cssMatched
	cParent *cssElemStyle
}

// cssFrame is a keyframe.
type cssFrame struct {
	offset float64
	easing *cssEasing
	eased  bool // the keyframe sets its own easing
	block  *cssDeclBlock
	es     *cssElemStyle // computes its values (cssFrameValue)
}

// state is the effect's phase at now, with now when its value changes
// with time (cssAnimTick).
func (e *cssEffect) state(now float64) (int, float64) {
	l, ok := e.local(now)
	if !ok {
		return 0, 0
	}
	ph := e.tm.phase(l, e.rate < 0)
	if ph == cssPhaseActive && !e.held && e.rate != 0 {
		return ph, now
	}
	return ph, 0
}

// cssFrameProps lists the animatable longhands a block sets.
func cssFrameProps(b *cssDeclBlock, seen map[string]bool, out []string) []string {
	for _, d := range b.longhands() {
		if d.important || seen[d.name] || !cssAnimatable(d.name) && !strings.HasPrefix(d.name, "--") {
			continue
		}
		seen[d.name] = true
		out = append(out, d.name)
	}
	return out
}

// values adds the effect's values at now to out.
func (c *Context) cssEffectValues(e *cssEffect, base *cssElemStyle, now float64, out map[string]string) {
	l, ok := e.local(now)
	if !ok {
		return
	}
	p, _, ok := e.tm.progress(l, e.rate < 0)
	if !ok {
		return
	}
	if e.cParent != base.parent || !c.cssState().sameMatched(e.cBase, base.matched) {
		e.cBase, e.cParent = base.matched, base.parent
		for _, f := range e.frames {
			f.es = nil
		}
	}
	for _, prop := range e.props {
		if v, ok := c.cssEffectValue(e, base, prop, p); ok {
			out[prop] = v
		}
	}
}

// cssEffectValue is the value of one property of an effect at an
// iteration progress (Web Animations 1 §5.3.4).
func (c *Context) cssEffectValue(e *cssEffect, base *cssElemStyle, prop string, p float64) (string, bool) {
	type kf struct {
		offset float64
		easing *cssEasing
		f      *cssFrame // nil: the underlying value
	}
	var frames []kf
	for _, f := range e.frames {
		ex, ok := f.block.lookup(prop)
		if !ok || ex.important {
			continue
		}
		ease := e.defEase
		if f.eased {
			ease = f.easing
		}
		// keyframes at one offset with one easing merge: the last wins
		if n := len(frames); n > 0 && frames[n-1].offset == f.offset && frames[n-1].f != nil && !f.eased && !frames[n-1].f.eased {
			frames[n-1].f = f
			continue
		}
		frames = append(frames, kf{f.offset, ease, f})
	}
	if len(frames) == 0 {
		return "", false
	}
	if frames[0].offset != 0 {
		frames = append([]kf{{0, e.defEase, nil}}, frames...)
	}
	if frames[len(frames)-1].offset != 1 {
		frames = append(frames, kf{1, e.defEase, nil})
	}
	value := func(k kf) string {
		if k.f == nil {
			return c.cssKeyframeValue(base, prop)
		}
		return c.cssFrameValue(k.f, base, prop)
	}
	// the interval
	zeros, ones := 0, 0
	for _, k := range frames {
		if k.offset == 0 {
			zeros++
		}
		if k.offset == 1 {
			ones++
		}
	}
	if p < 0 && zeros > 1 {
		return value(frames[0]), true
	}
	if p >= 1 && ones > 1 {
		return value(frames[len(frames)-1]), true
	}
	si := -1
	for i, k := range frames {
		if k.offset <= p && k.offset < 1 {
			si = i
		}
	}
	if si < 0 {
		for i, k := range frames {
			if k.offset == 0 {
				si = i
			}
		}
	}
	if si < 0 || si+1 >= len(frames) {
		return value(frames[len(frames)-1]), true
	}
	s, t := frames[si], frames[si+1]
	d := 0.0
	if t.offset != s.offset {
		d = (p - s.offset) / (t.offset - s.offset)
	}
	d = s.easing.at(d, false)
	a, b := value(s), value(t)
	if v, ok := c.cssInterpolate(base, prop, a, b, d); ok {
		return v, true
	}
	return cssDiscrete(a, b, d), true
}

// cssFrameValue computes a keyframe's value of prop for an element: the
// keyframe's declarations cascaded over its base style.
func (c *Context) cssFrameValue(f *cssFrame, base *cssElemStyle, prop string) string {
	if f.es == nil {
		m := make([]cssMatched, len(base.matched), len(base.matched)+1)
		copy(m, base.matched)
		f.es = &cssElemStyle{n: base.n, pseudo: base.pseudo, matched: append(m, cssMatched{block: f.block, anim: cssOriginAnimation}),
			parent: base.parent}
	}
	return c.cssKeyframeValue(f.es, prop)
}

// Resolve variables and the registered syntax before interpolation, for
// both explicit keyframes and the underlying value at a missing endpoint.
func (c *Context) cssKeyframeValue(es *cssElemStyle, prop string) string {
	if strings.HasPrefix(prop, "--") {
		if v, ok := c.cssCustom(es, prop); ok {
			return v
		}
		return "initial"
	}
	return c.cssGet(es, prop)
}

// ---------------------------------------------------------------------------
// The cascade

// cssAnimApply adds the animation and transition origins to a new style
// (cssStyleOf, before it is compared with the dropped style old).
func (c *Context) cssAnimApply(st *cssState, es, old *cssElemStyle) {
	a := c.cssAnims()
	n := es.n
	if n.Type != html.ElementNode {
		return
	}
	k := cssStyleKey{n, es.pseudo}
	ae := a.elems[k]
	trans := st.transRules && cssDeclaresTransition(es.matched) && (es.pseudo == "" || cssTransPseudos[es.pseudo])
	if es.pseudo != "" && !trans && ae == nil && len(a.last) == 0 && !c.cssHasEffects(k) {
		return
	}
	if ae == nil && !c.cssHasEffects(k) {
		if !trans {
			delete(a.last, k)
			return
		}
		// no transition can start without a before-change style, nor
		// when the declarations and the inherited values are the same
		before := old
		if before == nil {
			before = a.last[k]
		}
		if before == nil || old != nil && old.changed == nil && st.sameMatched(old.baseMatched(), es.matched) && st.sameInherited(old, es) {
			a.last[k] = es
			return
		}
	}
	if ae == nil {
		ae = &cssAnimElem{}
		a.elems[k] = ae
	}
	// without effects, the values to compare are the element's, which it may
	// share with others
	if es.pseudo == "" {
		c.cssShare(st, es)
	}
	base, now := c.cssAnimSample(a, k, ae, es)
	if base.vals == nil {
		base.vals = es.computedVals()
	}
	if trans || len(a.trans[k]) > 0 {
		c.cssTransCheck(es, old, base, ae, now)
	}
	tv := map[string]string{}
	for prop, t := range a.trans[k] {
		if v, ok := c.cssTransValue(t, base, now); ok {
			tv[prop] = v
		}
	}
	ae.transBlock = cssAnimBlockFor(ae.transBlock, tv)
	es.base = es.matched
	if ae.animBlock != nil || ae.transBlock != nil {
		m := make([]cssMatched, len(es.matched), len(es.matched)+2)
		copy(m, es.matched)
		if ae.animBlock != nil {
			m = append(m, cssMatched{block: ae.animBlock, anim: cssOriginAnimation})
		}
		if ae.transBlock != nil {
			m = append(m, cssMatched{block: ae.transBlock, anim: cssOriginTransition})
		}
		es.matched, es.vals = m, nil
	}
	if trans {
		a.last[k] = es
	} else {
		delete(a.last, k)
	}
	if ae.animBlock == nil && ae.transBlock == nil && !c.cssHasEffects(k) {
		delete(a.elems, k)
	}
}

// cssAnimSample sets ae's animation block to the values of k's animations
// at the sample time, over es without effects (base, returned with the
// time).
func (c *Context) cssAnimSample(a *cssAnimState, k cssStyleKey, ae *cssAnimElem, es *cssElemStyle) (*cssElemStyle, float64) {
	if a.sampled == 0 {
		a.sampled = c.cssAnimFrame()
	}
	now := a.sampled
	base := ae.base
	if base == nil || base.parent != es.parent || !c.cssState().sameMatched(base.matched, es.matched) {
		base = &cssElemStyle{n: k.n, pseudo: k.pseudo, matched: es.matched, parent: es.parent}
		ae.base = base
	}
	ae.animBlock = cssAnimBlockFor(ae.animBlock, c.cssAnimValues(a, k, base, now))
	return base, now
}

// cssAnimValues are the values k's animations give its properties at now,
// over base.
func (c *Context) cssAnimValues(a *cssAnimState, k cssStyleKey, base *cssElemStyle, now float64) map[string]string {
	vals := map[string]string{}
	for _, an := range a.anims[k] {
		c.cssEffectValues(&an.eff, base, now, vals)
	}
	for _, w := range c.cssWebAnimsOf(k.n, k.pseudo) {
		c.cssEffectValues(&w.eff, base, now, vals)
	}
	return vals
}

// cssAnimBlockFor returns a block of the values, prev when it has them.
func cssAnimBlockFor(prev *cssDeclBlock, vals map[string]string) *cssDeclBlock {
	if len(vals) == 0 {
		return nil
	}
	if prev != nil && len(prev.decls) == len(vals) {
		same := true
		for _, d := range prev.decls {
			if v, ok := vals[d.name]; !ok || v != d.value {
				same = false
				break
			}
		}
		if same {
			return prev
		}
	}
	names := make([]string, 0, len(vals))
	for k := range vals {
		names = append(names, k)
	}
	sort.Strings(names)
	b := &cssDeclBlock{}
	for _, k := range names {
		b.decls = append(b.decls, cssDecl{name: k, value: vals[k]})
	}
	return b
}

// cssDeclaresTransition reports whether author declarations set
// transitions.
func cssDeclaresTransition(matched []cssMatched) bool {
	for i := range matched {
		m := &matched[i]
		if m.ua || m.anim != 0 {
			continue
		}
		if _, ok := m.block.lookup("transition-duration"); ok {
			return true
		}
		if _, ok := m.block.lookup("transition-property"); ok {
			return true
		}
	}
	return false
}

// cssHasEffects reports whether an element (or a pseudo-element) has
// animations or transitions.
func (c *Context) cssHasEffects(k cssStyleKey) bool {
	a := c.css.anim
	return len(a.anims[k]) > 0 || len(a.trans[k]) > 0 || len(c.cssWebAnimsOf(k.n, k.pseudo)) > 0
}

// cssAnimTick drops the styles of the elements whose effects may have
// other values at the current frame.
func (c *Context) cssAnimTick(st *cssState) {
	a := st.anim
	if a == nil || len(a.elems) == 0 {
		return
	}
	now := c.cssAnimFrame()
	if now == a.sampled {
		return
	}
	a.sampled, a.behind = now, 0
	unseen := c.newUnseen(a, now)
	for k, ae := range a.elems {
		if !c.isConnected(k.n) {
			delete(a.elems, k)
			continue
		}
		c.cssTransExpire(k, now)
		sig := c.cssAnimSig(k, now)
		if sig != ae.sig {
			if ae.behind = unseen.skips(k, ae); ae.behind {
				a.behind++
				continue
			}
			ae.sig = sig
			if c.cssAnimSame(k, ae, now) {
				continue
			}
			c.cssAnimDrop(st, k)
		}
	}
}

// cssAnimSame reports whether k's animations give the values at now that its
// style was computed with: a blinking caret's most of the time.
func (c *Context) cssAnimSame(k cssStyleKey, ae *cssAnimElem, now float64) bool {
	a := c.css.anim
	if ae.base == nil || ae.animBlock == nil || len(a.trans[k]) > 0 {
		return false
	}
	return cssAnimBlockFor(ae.animBlock, c.cssAnimValues(a, k, ae.base, now)) == ae.animBlock
}

// cssAnimSig hashes the state of an element's (or pseudo-element's)
// effects at now.
func (c *Context) cssAnimSig(k cssStyleKey, now float64) uint64 {
	a := c.css.anim
	h := fnv.New64a()
	var buf [16]byte
	put := func(ph int, t float64) {
		bits := math.Float64bits(t)
		for i := 0; i < 8; i++ {
			buf[i] = byte(bits >> (8 * i))
		}
		buf[8] = byte(ph)
		_, _ = h.Write(buf[:9])
	}
	for _, an := range a.anims[k] {
		put(an.eff.state(now))
	}
	for _, w := range c.cssWebAnimsOf(k.n, k.pseudo) {
		put(w.eff.state(now))
	}
	for _, t := range a.trans[k] {
		if at := t.at(now); at >= t.start && at < t.start+t.duration {
			put(cssPhaseActive, at)
		} else {
			put(cssPhaseBefore, 0)
		}
	}
	return h.Sum64()
}

// cssAnimDrop drops the cached styles an element's effects change: its
// own (with its pseudo-elements'), and its descendants' when an effect of
// the element sets a property they read.
func (c *Context) cssAnimDrop(st *cssState, k cssStyleKey) {
	n := k.n
	deep := false
	var custom []string
	affectsChildren := func(prop string) bool {
		if !strings.HasPrefix(prop, "--") {
			return !cssChildBlind(prop)
		}
		if !slices.Contains(custom, prop) {
			custom = append(custom, prop)
		}
		return false
	}
	for _, es := range [...]*cssElemStyle{st.styles[n], st.staleStyles[n]} {
		deep = deep || es != nil && es.vals != nil && es.vals.given
	}
	a := st.anim
	if ae := a.elems[k]; ae != nil && k.pseudo == "" {
		for _, b := range [2]*cssDeclBlock{ae.animBlock, ae.transBlock} {
			if b != nil {
				for _, d := range b.decls {
					if affectsChildren(d.name) {
						deep = true
					}
				}
			}
		}
	}
	if !deep && k.pseudo == "" {
		for _, an := range a.anims[k] {
			for _, p := range an.eff.props {
				deep = deep || affectsChildren(p)
			}
		}
		for _, w := range c.cssWebAnimsOf(n, "") {
			for _, p := range w.eff.props {
				deep = deep || affectsChildren(p)
			}
		}
		for p := range a.trans[k] {
			deep = deep || affectsChildren(p)
		}
	}
	if !deep && len(custom) > 0 {
		deep = !c.cssLocalAnimVars(st, st.styles[n], custom)
	}
	if !deep {
		st.dropKept(n)
	} else {
		var walk func(e *html.Node)
		walk = func(e *html.Node) {
			if e.Type == html.ElementNode {
				st.dropKept(e)
				if sr := c.shadowRoots.get(e); sr != nil {
					walk(sr)
				}
			}
			for ch := e.FirstChild; ch != nil; ch = ch.NextSibling {
				walk(ch)
			}
		}
		walk(n)
	}
	c.stylesChanged() // (restyled: laid out again if a layout property changes)
}

// A non-inheriting @property used only by e.g. a scrollport's mask
// need not restyle the whole list as its edge fades. A variable read
// by an inherited property (or another variable) still can. Explicit
// inheritance was checked through vals.given in cssAnimDrop.
func (c *Context) cssLocalAnimVars(st *cssState, es *cssElemStyle, names []string) bool {
	sc := st.scopes[c.doc]
	if es == nil || sc == nil || sc.stale || st.styleQueried(names) {
		return false
	}
	for _, name := range names {
		reg := st.registered[name]
		if reg == nil {
			reg = sc.registeredProperty(name)
		}
		if reg == nil || reg.inherits {
			return false
		}
	}
	props, own := cssVarProps(es.matched, names)
	for _, p := range props {
		if !cssChildBlind(p) {
			return false
		}
	}
	return len(own) == 0
}

// cssAnimChanged drops an element's styles after its (or its
// pseudo-element's) effects changed.
func (c *Context) cssAnimChanged(k cssStyleKey) {
	st := c.css
	if st == nil || st.anim == nil || k.n == nil {
		return
	}
	a := st.anim
	if a.elems[k] == nil {
		a.elems[k] = &cssAnimElem{}
	}
	a.elems[k].seenAt = time.Time{}
	c.cssAnimDrop(st, k)
}

// ---------------------------------------------------------------------------
// CSS animations (CSS Animations 1)

type cssAnimation struct {
	name    string
	nth     int // occurrence of the name in the element's list
	eff     cssEffect
	rule    *cssRule // the @keyframes rule
	version int      // of the style sheets when the keyframes were read
	started bool
	ended   bool
	timer   int
	ease    string  // animation-timing-function
	paused  bool    // by animation-play-state
	iter    float64 // the last iteration that began
	turn    uint64  // the page turn it was played or paused in: it is pending until the next
	obj     *cssAnimObject
	// a script plays and pauses it, set its timing, its keyframes: the
	// style's no longer count
	scripted, timed, framed bool
}

// cssAnimSeen is the computed style an element's animations were
// reconciled with, and the version of the sheets.
type cssAnimSeen struct {
	es      *cssElemStyle
	version int
}

// cssAnimSchedule queues an update of the running animations after a
// change that may affect styles.
func (c *Context) cssAnimSchedule() {
	if c.page == nil || c.disposed {
		return
	}
	st := c.cssState()
	anims := st.animRules || st.anim != nil && len(st.anim.anims) > 0
	if !anims && !st.transRules {
		return
	}
	a := c.cssAnims()
	if !a.watched {
		a.watched = true
		c.page.effects = append(c.page.effects, c)
	}
	c.cssTransFlushSchedule()
	if !anims || a.scheduled {
		return
	}
	a.scheduled = true
	c.post(func() {
		if a.scheduled && !c.disposed {
			c.cssAnimRunUpdate(a)
		}
	})
}

// cssAnimRunUpdate runs a queued update (also from cssValidateCache, so
// that a style read sees the animations its changes start).
func (c *Context) cssAnimRunUpdate(a *cssAnimState) {
	if a.updating {
		return
	}
	a.scheduled = false
	a.updating = true
	defer func() { a.updating = false }()
	c.cssAnimUpdate()
}

// cssAnimCandidates reports for n and each of its pseudo-elements that
// want says whether a rule that sets animations may apply (a cheap filter
// before the cascade).
func (c *Context) cssAnimCandidates(n *html.Node, want [len(cssAnimPseudos)]bool, sc *cssScope, m *selMatcher) (got [len(cssAnimPseudos)]bool) {
	if want[0] {
		if b := c.cssInlineBlock(n); b != nil {
			for _, d := range b.decls {
				if strings.HasPrefix(d.name, "animation") {
					got[0] = true
					break
				}
			}
		}
	}
	if len(sc.animIdx) == 0 {
		return got
	}
	a := c.cssAnims()
	a.candBuf = sc.anim.candidates(n, a.candBuf[:0])
	for _, i := range a.candBuf {
		e := sc.entries[i]
		for p, ps := range cssAnimPseudos {
			if want[p] && !got[p] && e.pseudo == ps && c.cssEntryMatches(m, e, n) {
				got[p] = true
			}
		}
	}
	return got
}

// cssAnimPseudos are the pseudo-elements CSS animations run on.
var cssAnimPseudos = [...]string{"", "before", "after"}

// cssAnimTree is a tree cssAnimUpdate looks at.
type cssAnimTree struct {
	root *html.Node
	sc   *cssScope
	m    *selMatcher // (one for the tree: it caches only per node)
}

// cssAnimUpdate starts the animations elements gained and cancels the ones
// they lost: of the elements styled anew since the last time, or of all.
func (c *Context) cssAnimUpdate() {
	a := c.cssAnims()
	st := c.cssValidateCache()
	found := map[cssStyleKey]bool{}
	nodes, all := st.animDirty.take()
	st.cleared = nil // (a change after this is noted again)
	if !all {
		trees := map[*html.Node]*cssAnimTree{}
		var parent *html.Node // the last element's, and its tree
		var t *cssAnimTree
		for _, n := range nodes {
			if n.Parent == nil {
				continue
			}
			if n.Parent != parent {
				parent = n.Parent
				root, ok := rootOf(n), false
				if t, ok = trees[root]; !ok {
					if c.isConnected(root) {
						t = &cssAnimTree{root: root, sc: c.cssScopeFor(root)}
					}
					trees[root] = t
				}
			}
			if t != nil {
				c.cssAnimVisit(st, n, t, found)
			}
		}
		for k, list := range a.anims {
			switch {
			case found[k]:
			case c.isConnected(k.n):
				c.cssAnimElement(k, rootOf(k.n))
			default:
				c.cssAnimSet(k, nil, list, false)
			}
		}
		return
	}
	var visit func(root *html.Node)
	visit = func(root *html.Node) {
		t := &cssAnimTree{root: root, sc: c.cssScopeFor(root)}
		for n := root.FirstChild; n != nil; {
			skip := false // the subtree: nothing in it is rendered
			if n.Type == html.ElementNode {
				if skip = !c.cssAnimVisit(st, n, t, found); !skip {
					if sr := c.shadowRoots.get(n); sr != nil {
						visit(sr)
					}
				}
			}
			// tree order, skipping template contents
			if n.FirstChild != nil && !skip && !isTag(n, "template") {
				n = n.FirstChild
				continue
			}
			for n != nil && n.NextSibling == nil {
				n = n.Parent
				if n == root || n == nil {
					n = nil
					break
				}
			}
			if n != nil {
				n = n.NextSibling
			}
		}
	}
	if c.doc != nil {
		visit(c.doc)
	}
	for k, list := range a.anims {
		if !found[k] {
			c.cssAnimSet(k, nil, list, c.isConnected(k.n))
		}
	}
}

// cssAnimShadowRules reports whether the sheets of a shadow tree that may
// style n from inside (:host for a host, ::slotted for what a slot takes),
// or those of a tree around that may style it as a part, declare
// animations.
func (c *Context) cssAnimShadowRules(st *cssState, n *html.Node) bool {
	animates := func(sr *html.Node) bool { return len(c.cssTreeScope(st, sr).animIdx) > 0 }
	if hasAttr(n, "part") {
		for host := c.shadowHosts.get(rootOf(n)); host != nil; host = c.shadowHosts.get(rootOf(host)) {
			if animates(rootOf(host)) {
				return true
			}
		}
	}
	if sr := c.shadowRoots.get(n); sr != nil && animates(sr) {
		return true
	}
	for n != nil && n.Parent != nil && c.shadowRoots.get(n.Parent) != nil {
		if animates(c.shadowRoots.get(n.Parent)) {
			return true
		}
		n = c.assignedSlot(n)
	}
	return false
}

// cssAnimVisit reconciles the animations of an element and its
// pseudo-elements, noting in found those that have some. It reports false
// for an element that is not rendered.
func (c *Context) cssAnimVisit(st *cssState, n *html.Node, t *cssAnimTree, found map[cssStyleKey]bool) bool {
	// a style computed since the last change answers without matching (most
	// are: a mutation drops few)
	es := st.styles[n]
	if es != nil && c.cssGet(es, "display") == "none" {
		return false
	}
	a := st.anim
	var cand, match [len(cssAnimPseudos)]bool
	any := false
	for i, p := range cssAnimPseudos {
		kes := es
		if p != "" {
			kes = st.pseudoStyles[n][p]
		}
		switch {
		case a.anims[cssStyleKey{n, p}] != nil:
			cand[i] = true
		case kes != nil:
			cand[i] = c.cssGet(kes, "animation-name") != "none"
		default:
			match[i], any = true, true
		}
	}
	if any && (len(t.sc.animIdx) > 0 || c.cssInlineBlock(n) != nil) {
		if t.m == nil {
			t.m = c.newSelMatcher(n, c.doc)
			if h := c.shadowHosts.get(t.root); h != nil {
				t.m.host, t.m.hostRoot = h, t.root
			}
		}
		got := c.cssAnimCandidates(n, match, t.sc, t.m)
		for i := range cand {
			cand[i] = cand[i] || got[i]
		}
	}
	if any && c.cssAnimShadowRules(st, n) {
		for i := range cand {
			cand[i] = cand[i] || match[i]
		}
	}
	for i, p := range cssAnimPseudos {
		if cand[i] {
			k := cssStyleKey{n, p}
			found[k] = true
			c.cssAnimElement(k, t.root)
		}
	}
	return true
}

// cssAnimElement reconciles the animations of an element (or of its
// pseudo-element) with its computed style.
func (c *Context) cssAnimElement(k cssStyleKey, root *html.Node) {
	a := c.cssAnims()
	old := a.anims[k]
	// computed values, without the layout cssComputedValue runs for
	// container queries: this runs while styles are validated (the layout
	// that follows restyles what queries a container that changed)
	if !c.isRendered(k.n) {
		c.cssAnimSet(k, nil, old, true)
		return
	}
	// the same computed style under the same sheets: the same animations
	// (an update runs after every change, and walks every element)
	es := c.cssStyleOf(k.n, k.pseudo)
	version := c.css.version
	if last, ok := a.seen[k]; ok && last.es == es && last.version == version {
		return
	}
	defer func() {
		if a.anims[k] != nil {
			if a.seen == nil {
				a.seen = map[cssStyleKey]cssAnimSeen{}
			}
			a.seen[k] = cssAnimSeen{es, version}
		}
	}()
	prop := func(name string) string { return c.cssGet(es, name) }
	// a pseudo-element animates when it is generated
	if k.pseudo != "" && (prop("display") == "none" || prop("content") == "none" || prop("content") == "normal") {
		c.cssAnimSet(k, nil, old, true)
		return
	}
	names := cssAnimList(prop("animation-name"))
	if len(names) == 1 && names[0] == "none" {
		c.cssAnimSet(k, nil, old, true)
		return
	}
	durations := cssAnimList(prop("animation-duration"))
	delays := cssAnimList(prop("animation-delay"))
	counts := cssAnimList(prop("animation-iteration-count"))
	directions := cssAnimList(prop("animation-direction"))
	fills := cssAnimList(prop("animation-fill-mode"))
	states := cssAnimList(prop("animation-play-state"))
	easings := cssCommaParts(prop("animation-timing-function"))
	var timelines, starts, ends []string
	if s := prop("animation-timeline"); strings.Contains(s, "scroll(") {
		timelines = cssAnimList(s)
		starts = cssCommaParts(prop("animation-range-start"))
		ends = cssCommaParts(prop("animation-range-end"))
	}
	pick := func(list []string, i int) string {
		if len(list) == 0 {
			return ""
		}
		return list[i%len(list)]
	}
	var next []*cssAnimation
	seen := map[string]int{}
	changed := false
	for i, name := range names {
		name = cssAnimName(name)
		if name == "" {
			continue
		}
		rule := c.cssKeyframesRule(root, name)
		if rule == nil {
			continue
		}
		nth := seen[name]
		seen[name]++
		source, axis := cssScrollArgs(pick(timelines, i))
		onScroll := axis != ""
		var cur *cssAnimation
		for _, o := range old {
			_, wasOnScroll := a.scroll[o]
			if o.name == name && o.nth == nth && wasOnScroll == onScroll {
				cur = o
				break
			}
		}
		tm := cssTiming{duration: cssSeconds(pick(durations, i)) * 1000, delay: cssSeconds(pick(delays, i)) * 1000,
			iterations: 1, direction: pick(directions, i), fill: pick(fills, i)}
		if s := pick(counts, i); s == "infinite" {
			tm.iterations = math.Inf(1)
		} else if f, err := strconv.ParseFloat(s, 64); err == nil && f >= 0 {
			tm.iterations = f
		}
		switch tm.direction {
		case "normal", "reverse", "alternate", "alternate-reverse":
		default:
			tm.direction = "normal"
		}
		switch tm.fill {
		case "none", "forwards", "backwards", "both":
		default:
			tm.fill = "none"
		}
		ease := cssEaseText(pick(easings, i))
		defEase, _ := cssParseEasing(ease)
		paused := pick(states, i) == "paused"
		if onScroll && tm.duration == 0 {
			// An auto duration fills the scroll range. Use a unit interval
			// for the effect clock, held at the sampled progress.
			tm.delay, tm.duration = 0, 1
		}
		if onScroll && math.IsInf(tm.iterations, 1) {
			// Infinitely many iterations in a finite range have no duration.
			tm.duration = 0
		}
		if cur == nil {
			cur = &cssAnimation{name: name, nth: nth, ease: ease, paused: paused}
			cur.eff.rate = 1
			if onScroll {
				cur.eff.held, cur.eff.idle = true, true
			} else if paused {
				cur.eff.held, cur.eff.hold = true, 0
				if c.page != nil {
					cur.turn = c.page.turn
				}
			} else {
				c.cssAnimPlay(k, cur)
			}
			cur.eff.tm, cur.eff.defEase = tm, defEase
			c.cssAnimFrames(cur, rule, version)
			c.cssAnimStart(k, cur)
			changed = true
		} else {
			timingChanged := !cur.timed && cur.eff.tm != tm || cur.eff.defEase != defEase && !cssSameEasing(cur.eff.defEase, defEase)
			retimed := timingChanged
			if timingChanged {
				if !cur.timed {
					cur.eff.tm = tm
				}
				cur.eff.defEase, cur.ease = defEase, ease
				changed = true
			}
			if !cur.framed && (cur.rule != rule || cur.version != version) {
				if c.cssAnimFrames(cur, rule, version) {
					changed, retimed = true, true
				}
			}
			switch {
			case cur.scripted || cur.eff.idle || paused == cur.paused || onScroll:
			case paused && !cur.eff.held:
				l, _ := cur.eff.local(c.cssAnimFrameStart())
				cur.eff.held, cur.eff.hold = true, l
				if c.page != nil {
					cur.turn = c.page.turn
				}
				changed, timingChanged = true, true
			case !paused && cur.eff.held:
				c.cssAnimPlay(k, cur)
				changed, timingChanged = true, true
			}
			cur.paused = paused
			if timingChanged || retimed {
				c.cssAnimTold(cur.obj, retimed, 0)
			}
			if timingChanged {
				c.cssAnimReschedule(k, cur)
			}
		}
		if onScroll {
			if a.scroll == nil {
				a.scroll = map[*cssAnimation]cssScrollTimeline{}
			}
			s := lyStyler{c: c, zoom: c.cssZoom(es)}
			fs := c.cssFontSize(es)
			a.scroll[cur] = cssScrollTimeline{k, source, axis, s.length(es, pick(starts, i), fs), s.length(es, pick(ends, i), fs)}
		}
		next = append(next, cur)
	}
	if len(next) != len(old) {
		changed = true
	} else {
		for i := range next {
			if next[i] != old[i] {
				changed = true
			}
		}
	}
	c.cssAnimSet(k, next, old, true)
	if changed {
		c.cssAnimChanged(k)
	}
}

// cssAnimFrameStart is the start time of an effect created now: the
// current frame's time.
func (c *Context) cssAnimFrameStart() float64 {
	a := c.cssAnims()
	now := c.cssAnimFrame()
	if a.sampled == 0 || a.sampled < now {
		return now
	}
	return a.sampled
}

func cssSameEasing(a, b *cssEasing) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.kind != b.kind || a.x1 != b.x1 || a.y1 != b.y1 || a.x2 != b.x2 || a.y2 != b.y2 || a.steps != b.steps || a.pos != b.pos ||
		len(a.pts) != len(b.pts) {
		return false
	}
	for i := range a.pts {
		if a.pts[i] != b.pts[i] {
			return false
		}
	}
	return true
}

// cssAnimFrames reads an animation's keyframes from its @keyframes rule,
// reporting whether they changed.
func (c *Context) cssAnimFrames(an *cssAnimation, rule *cssRule, version int) bool {
	an.rule, an.version = rule, version
	var frames []*cssFrame
	for _, k := range rule.children {
		if k.kind != cssRuleKeyframe || k.decls == nil {
			continue
		}
		var ease *cssEasing
		eased := false
		if d, ok := k.decls.lookup("animation-timing-function"); ok && !d.important {
			ease, eased = cssParseEasing(d.value)
		}
		for _, key := range strings.Split(k.name, ",") {
			key = strings.TrimSuffix(strings.TrimSpace(key), "%")
			f, err := strconv.ParseFloat(key, 64)
			if err != nil {
				continue
			}
			frames = append(frames, &cssFrame{offset: f / 100, easing: ease, eased: eased, block: k.decls})
		}
	}
	sort.SliceStable(frames, func(i, j int) bool { return frames[i].offset < frames[j].offset })
	seen := map[string]bool{}
	var props []string
	for _, f := range frames {
		props = cssFrameProps(f.block, seen, props)
	}
	same := len(frames) == len(an.eff.frames)
	for i := 0; same && i < len(frames); i++ {
		o := an.eff.frames[i]
		same = o.offset == frames[i].offset && o.block == frames[i].block && o.eased == frames[i].eased
	}
	if same && len(props) == len(an.eff.props) {
		return false
	}
	an.eff.frames, an.eff.props, an.eff.reach = frames, props, nil
	an.eff.cBase, an.eff.cParent = nil, nil
	return true
}

// cssKeyframesRule finds the @keyframes rule of a name for an element of
// the tree root: the last one in the tree, else in the trees outside it.
func (c *Context) cssKeyframesRule(root *html.Node, name string) *cssRule {
	for r := root; r != nil; {
		ks := c.cssScopeFor(r).keyframes
		for i := len(ks) - 1; i >= 0; i-- {
			if ks[i].name == name {
				return ks[i]
			}
		}
		h := c.shadowHosts.get(r)
		if h == nil {
			break
		}
		r = rootOf(h)
	}
	return nil
}

// cssAnimSet replaces an element's (or pseudo-element's) animations,
// cancelling the dropped ones.
func (c *Context) cssAnimSet(k cssStyleKey, next, old []*cssAnimation, events bool) {
	a := c.cssAnims()
	dropped := false
	for _, o := range old {
		kept := false
		for _, x := range next {
			if x == o {
				kept = true
			}
		}
		if kept {
			continue
		}
		dropped = true
		delete(a.scroll, o)
		if o.timer != 0 {
			c.clearTimer(o.timer)
			o.timer = 0
		}
		if events {
			c.cssAnimCancelEvent(k, o)
		}
		c.cssAnimTold(o.obj, false, cssAnimCanceled)
	}
	if len(next) == 0 {
		delete(a.anims, k)
		delete(a.seen, k)
	} else {
		a.anims[k] = next
	}
	if dropped {
		c.cssAnimChanged(k)
	}
}

// cssAnimCancelEvent fires animationcancel, in a task of its own, for an
// animation whose start event fired, or would have in the frames it had.
func (c *Context) cssAnimCancelEvent(k cssStyleKey, an *cssAnimation) {
	l, ok := an.eff.local(c.cssAnimFrame())
	tm := an.eff.tm
	if an.ended || !an.started && (!ok || an.turn == 0 || l <= math.Max(0, tm.delay)) {
		return
	}
	started := an.started
	c.addTimer(newFn(c.realm(), "", func(*js.Call) (js.Value, error) {
		if !started {
			c.cssAnimEvent(k, "animationstart", an.name, math.Max(-tm.delay, 0)/1000)
		}
		c.cssAnimEvent(k, "animationcancel", an.name, math.Round(math.Max(0, l-tm.delay)*1000)/1e6)
		return js.Undefined, nil
	}), 0, false, nil)
}

// cssAnimStart schedules an animation's start and end events.
func (c *Context) cssAnimStart(k cssStyleKey, an *cssAnimation) {
	c.cssAnimReschedule(k, an)
}

// cssAnimReschedule (re)schedules the next event of an animation from its
// current time.
func (c *Context) cssAnimReschedule(k cssStyleKey, an *cssAnimation) {
	now := c.cssAnimFrame() // (first: a new frame may reschedule it, cssAnimPlay)
	if an.timer != 0 {
		c.clearTimer(an.timer)
		an.timer = 0
	}
	if an.ended || an.eff.idle {
		return
	}
	tm := &an.eff.tm
	l, _ := an.eff.local(now)
	if an.eff.held {
		// a paused animation fires the events of the phase it is held in
		ph := tm.phase(l, false)
		if !an.started && ph != cssPhaseBefore {
			c.cssAnimTimer(an, now, 0, func() {
				an.started = true
				c.cssAnimEvent(k, "animationstart", an.name, math.Max(-tm.delay, 0)/1000)
				if ph == cssPhaseAfter {
					an.ended = true
					c.cssAnimEvent(k, "animationend", an.name, tm.elapsedEnd())
				}
			})
		} else if an.started && ph == cssPhaseAfter {
			c.cssAnimTimer(an, now, 0, func() {
				an.ended = true
				c.cssAnimEvent(k, "animationend", an.name, tm.elapsedEnd())
			})
		}
		return
	}
	rate := an.eff.rate
	if rate <= 0 {
		return // (it goes back: to its start)
	}
	if !an.started {
		elapsedStart := math.Max(-tm.delay, 0)
		c.cssAnimTimer(an, now, math.Max(tm.delay-l, 0)/rate, func() {
			an.started = true
			c.cssAnimEvent(k, "animationstart", an.name, elapsedStart/1000)
			c.cssAnimReschedule(k, an)
		})
		return
	}
	active := tm.activeDuration()
	if tm.duration > 0 && c.cssAnimWantsIteration() {
		n := math.Max(an.iter, math.Floor((l-tm.delay)/tm.duration)) + 1
		if next := n * tm.duration; next < active {
			c.cssAnimTimer(an, now, math.Max(tm.delay+next-l, 0)/rate, func() {
				// (iterations shorter than the timer's delay go by unsaid)
				l, _ := an.eff.local(c.cssAnimFrame())
				an.iter = math.Max(n, math.Min(math.Floor((l-tm.delay)/tm.duration), math.Ceil(tm.iterations)-1))
				c.cssAnimEvent(k, "animationiteration", an.name, an.iter*(tm.duration/1000))
				if an.timer == 0 {
					c.cssAnimReschedule(k, an)
				}
			})
			return
		}
	}
	if math.IsInf(tm.iterations, 1) {
		return
	}
	c.cssAnimTimer(an, now, math.Max(tm.delay+active-l, 0)/rate, func() {
		an.ended = true
		c.cssAnimEvent(k, "animationend", an.name, tm.elapsedEnd())
	})
}

// CSS calculations may produce infinities. Bound computed times to the
// largest whole second that fits in a timer, and saturate waits separately:
// delays and repeated durations can add up to more than that.
const cssMaxSeconds = float64(math.MaxInt64 / int64(time.Second))

func cssTimerDelay(ms float64) time.Duration {
	if !(ms > 0) {
		return 0
	}
	ns := ms * float64(time.Millisecond)
	if ns >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return time.Duration(ns)
}

// Events must observe the frame that reaches the requested local time.
// A wall-clock timer alone can fire between frames, leaving a short
// animation running in its own animationend handler.
func cssAnimWait(frame, ms, now float64) time.Duration {
	if !(ms > 0) {
		return 0
	}
	n := cssFrameNumber(frame + ms)
	if cssFrameTime(n)-frame < ms {
		n++
	}
	// now() advances in tenths of a millisecond. Wake at the first
	// clock reading that exposes this frame.
	return cssTimerDelay((math.Ceil(n*10000/cssFrameRate) - now*10) / 10)
}

func (c *Context) cssAnimTimer(an *cssAnimation, frame, ms float64, fn func()) {
	f := newFn(c.realm(), "", func(*js.Call) (js.Value, error) {
		an.timer = 0
		fn()
		return js.Undefined, nil
	})
	an.timer = c.addTimer(f, cssAnimWait(frame, ms, c.now()), false, nil)
}

// cssAnimEvent fires an animation event at the element (also for its
// pseudo-element's animations).
func (c *Context) cssAnimEvent(k cssStyleKey, typ, name string, elapsed float64) {
	if !c.isConnected(k.n) {
		return
	}
	ev := c.newEventObject("AnimationEvent", typ, true, true)
	c.setEventField(ev, "animationName", name)
	c.setEventField(ev, "elapsedTime", elapsed)
	c.setEventField(ev, "pseudoElement", cssPseudoText(k.pseudo))
	if t, ok := asObj(c.wrap(k.n)); ok {
		c.dispatch(t, ev)
	}
}

// cssKeyframeNames lists the @keyframes names usable in a tree.
func (c *Context) cssKeyframeNames(root *html.Node) map[string]bool {
	out := map[string]bool{}
	for r := root; r != nil; {
		for _, k := range c.cssScopeFor(r).keyframes {
			out[k.name] = true
		}
		h := c.shadowHosts.get(r)
		if h == nil {
			break
		}
		r = rootOf(h)
	}
	return out
}

func cssAnimList(s string) []string {
	if strings.ContainsAny(s, "\\\"(") {
		return cssCommaParts(s)
	}
	parts := strings.Split(s, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

// cssAnimName decodes a serialized animation name. The bare keyword
// none is distinct from the string "none", a valid keyframes name.
func cssAnimName(s string) string {
	if s == "none" {
		return ""
	}
	if strings.ContainsAny(s, "\\\"'") {
		vals := cssParseComponents(s)
		if len(vals) == 1 && (vals[0].isToken(tkIdent) || vals[0].isToken(tkString)) {
			return vals[0].tok.value
		}
	}
	return s
}

// cssSeconds parses a <time>.
func cssSeconds(s string) float64 {
	s = strings.ToLower(strings.TrimSpace(s))
	switch {
	case strings.HasSuffix(s, "ms"):
		f, _ := strconv.ParseFloat(strings.TrimSuffix(s, "ms"), 64)
		return f / 1000
	case strings.HasSuffix(s, "s"):
		f, _ := strconv.ParseFloat(strings.TrimSuffix(s, "s"), 64)
		return f
	}
	return 0
}

// ---------------------------------------------------------------------------
// CSS transitions (CSS Transitions 1 §3)

type cssTransition struct {
	prop     string
	from, to string
	revFrom  string  // the reversing-adjusted start value
	shorten  float64 // the reversing shortening factor
	start    float64 // timeline ms (the delay is in it)
	duration float64 // ms
	delay    float64 // ms, as specified (events' elapsedTime)
	easing   *cssEasing
	ease     string // easing as the style has it
	timer    int
	run      bool // transitionrun dispatched
	started  bool // transitionstart dispatched
	seq      int  // those that started together have the same
	turn     uint64
	clock    *cssClock // the time a script made it play at (at)
	obj      *cssAnimObject
}

// cssTransPseudos are the pseudo-elements that run transitions.
var cssTransPseudos = map[string]bool{"before": true, "after": true, "marker": true, "backdrop": true, "placeholder": true, fileButton: true,
	"-webkit-slider-thumb": true, "-webkit-slider-runnable-track": true, "-webkit-progress-bar": true, "-webkit-progress-value": true,
	layout.SpinButton: true, layout.ClearButton: true, layout.PickerIndicator: true, layout.SwatchWrapper: true, layout.Swatch: true}

// cssAnimShown reports whether scripts see the animations of a
// pseudo-element (not those of a control's parts).
func cssAnimShown(pseudo string) bool {
	return slices.Contains(cssAnimPseudoOrder, pseudo)
}

// cssPseudoText is a pseudo-element's name for scripts.
func cssPseudoText(pseudo string) string {
	if pseudo == "" {
		return ""
	}
	return "::" + pseudo
}

// cssTransList is an element's transition-* lists.
type cssTransList struct {
	props     []string
	durations []string
	delays    []string
	easings   []string
	behaviors []string
}

func (l *cssTransList) match(prop string) int {
	for i := len(l.props) - 1; i >= 0; i-- {
		if p := l.props[i]; p == "all" || p == prop || slices.Contains(cssTransLonghands(p), prop) {
			return i
		}
	}
	return -1
}

// cssTransLonghands lists the longhands a name in transition-property is
// about: those of a shorthand, and physical ones for logical ones.
func cssTransLonghands(name string) []string {
	if v, ok := cssTransLonghandsOf.Load(name); ok {
		return v.([]string)
	}
	var out []string
	var add func(name string, depth int)
	add = func(name string, depth int) {
		if n := cssCanonicalProperty(name); n != "" {
			name = n // (-webkit-transform)
		}
		if l := cssLogicalToPhysical[name]; l != "" {
			name = l
		}
		subs := cssLeafLonghands(name)
		if subs == nil {
			subs = cssBlockShorthands[name]
		}
		if len(subs) == 0 || depth > 3 {
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
			return
		}
		for _, s := range subs {
			add(s, depth+1)
		}
	}
	add(name, 0)
	if cssProps[name] != nil {
		cssTransLonghandsOf.Store(name, out) // (as many as there are properties)
	}
	return out
}

var cssTransLonghandsOf sync.Map

// cssIsCurrentColor reports whether a color computes to currentcolor. It
// follows the element's color then, and does not transition itself.
func (c *Context) cssIsCurrentColor(es *cssElemStyle, prop string) bool {
	if info := cssProps[prop]; info == nil || info.kind != pkColor || prop == "color" {
		return false
	}
	v, _, inherit := c.cssSpecified(es, prop)
	if inherit {
		v = c.cssGet(es, prop)
	} else if v == "" {
		v = cssInitial(prop)
	}
	return strings.EqualFold(v, "currentcolor")
}

// cssTransCheck starts, reverses and cancels transitions as the style
// changes from the before-change style (old, or the last style of the
// element) to es (CSS Transitions 1 §3.1).
func (c *Context) cssTransCheck(es, old, base *cssElemStyle, ae *cssAnimElem, now float64) {
	a := c.css.anim
	n, k := es.n, cssStyleKey{es.n, es.pseudo}
	before := old
	if before == nil {
		before = a.last[k]
	}
	// the after-change style: the base style with the animations
	after := base
	if ae.animBlock != nil {
		m := make([]cssMatched, len(base.matched), len(base.matched)+1)
		copy(m, base.matched)
		after = &cssElemStyle{n: n, pseudo: es.pseudo, matched: append(m, cssMatched{block: ae.animBlock, anim: cssOriginAnimation}), parent: base.parent}
	}
	running := a.trans[k]
	if c.cssUnrendered(after) || c.cssNotGenerated(after) {
		for p := range running {
			c.cssTransCancel(k, p)
		}
		return
	}
	moved := false // something starts, or may on another element
	list := cssTransList{
		props:     cssAnimList(c.cssGet(after, "transition-property")),
		durations: cssAnimList(c.cssGet(after, "transition-duration")),
		delays:    cssAnimList(c.cssGet(after, "transition-delay")),
		easings:   cssCommaParts(c.cssGet(after, "transition-timing-function")),
		behaviors: cssAnimList(c.cssGet(after, "transition-behavior")),
	}
	pick := func(l []string, i int) string {
		if len(l) == 0 {
			return ""
		}
		return l[i%len(l)]
	}
	// running transitions of properties no longer transitioned end
	for p := range running {
		if list.match(p) < 0 {
			c.cssTransCancel(k, p)
		}
	}
	if before != nil && (c.cssUnrendered(before) || c.cssNotGenerated(before)) {
		// an element that was not rendered (display: none, or in such a
		// subtree) has no before-change style to start from, as in Chrome
		before = nil
	}
	if before == nil || len(list.props) == 0 || len(list.props) == 1 && list.props[0] == "none" {
		return
	}
	animated := map[string]bool{}
	for _, b := range [...]*cssDeclBlock{ae.animBlock, cssAnimBlockOf(before)} {
		if b != nil {
			for _, d := range b.decls {
				animated[d.name] = true
			}
		}
	}
	// elements that share both styles' values start the same transitions,
	// mostly none: they are compared once
	still := [2]*cssVals{before.vals, base.vals}
	if len(running) == 0 && len(animated) == 0 && before.vals != nil {
		if a.still[still] {
			return
		}
		defer func() {
			if !moved {
				if a.still == nil || len(a.still) > 1<<12 {
					a.still = map[[2]*cssVals]bool{}
				}
				a.still[still] = true
			}
		}()
	} else {
		moved = true
	}
	a.transSeq++
	for _, prop := range c.cssTransCandidates(es, before, base, &list) {
		if animated[prop] || !cssAnimatable(prop) {
			continue
		}
		i := list.match(prop)
		if i < 0 {
			continue
		}
		dur := cssSeconds(pick(list.durations, i)) * 1000
		delay := cssSeconds(pick(list.delays, i)) * 1000
		easing := cssEaseText(pick(list.easings, i))
		ease, _ := cssParseEasing(easing)
		discrete := pick(list.behaviors, i) == "allow-discrete"
		combined := math.Max(dur, 0) + delay
		run := a.trans[k][prop]
		if run == nil && combined <= 0 {
			continue
		}
		to := c.cssGet(after, prop)
		// a value inherited from an element in transition is the one it ends
		// at, and starts one of its own when that does
		up, animates := c.cssAncestorAnimates(k, prop)
		moved = moved || animates
		if animates && up != nil {
			if _, _, inherits := c.cssSpecified(after, prop); inherits {
				to = up.to
				animates = up.start-up.delay != now
			}
		}
		var from string
		if run != nil {
			from, _ = c.cssTransValue(run, base, now)
		} else {
			from = c.cssBeforeValue(before, base, prop)
			if from == to || animates || c.cssIsCurrentColor(before, prop) && c.cssIsCurrentColor(after, prop) {
				continue
			}
		}
		if run == nil {
			if _, ok := c.cssInterpolate(base, prop, from, to, 0.5); !ok && !discrete {
				continue
			}
			moved = true
			c.cssTransStart(k, &cssTransition{prop: prop, from: from, to: to, revFrom: from, shorten: 1,
				start: now + delay, duration: dur, delay: delay, easing: ease, ease: easing})
			continue
		}
		if run.to == to {
			continue
		}
		_, interp := c.cssInterpolate(base, prop, from, to, 0.5)
		switch {
		case from == to || !interp && !discrete || combined <= 0:
			c.cssTransCancel(k, prop)
		case run.revFrom == to:
			// a reversed transition is shorter by what the old one had done
			p := 0.0
			if run.duration > 0 {
				p = math.Max(0, math.Min(1, (run.at(now)-run.start)/run.duration))
			}
			f := math.Abs(run.easing.at(p, false)*run.shorten + 1 - run.shorten)
			f = math.Max(0, math.Min(1, f))
			d := delay
			if delay < 0 {
				d = f * delay
			}
			c.cssTransCancel(k, prop)
			c.cssTransStart(k, &cssTransition{prop: prop, from: from, to: to, revFrom: run.to, shorten: f,
				start: now + d, duration: dur * f, delay: d, easing: ease, ease: easing})
		default:
			c.cssTransCancel(k, prop)
			c.cssTransStart(k, &cssTransition{prop: prop, from: from, to: to, revFrom: from, shorten: 1,
				start: now + delay, duration: dur, delay: delay, easing: ease, ease: easing})
		}
	}
}

// cssUnrendered reports whether a style is display: none, or inherits
// from one that is.
func (c *Context) cssUnrendered(es *cssElemStyle) bool {
	for s := es; s != nil; s = s.parent {
		if c.cssGet(s, "display") == "none" {
			return true
		}
	}
	return false
}

// cssNotGenerated reports whether es is the style of a pseudo-element that
// has no content: there is none.
func (c *Context) cssNotGenerated(es *cssElemStyle) bool {
	if es.pseudo != "before" && es.pseudo != "after" {
		return false
	}
	v := c.cssGet(es, "content")
	return v == "none" || v == "normal"
}

// cssAnimBlockOf returns the animation-origin block of a style.
func cssAnimBlockOf(es *cssElemStyle) *cssDeclBlock {
	for i := range es.matched {
		if es.matched[i].anim == cssOriginAnimation {
			return es.matched[i].block
		}
	}
	return nil
}

// cssBeforeValue is a property's value in the before-change style, with
// the transitions it showed updated to now: one no longer running shows
// nothing (it completed or was cancelled).
func (c *Context) cssBeforeValue(before, base *cssElemStyle, prop string) string {
	for i := range before.matched {
		m := &before.matched[i]
		if _, ok := m.block.lookup(prop); m.anim != cssOriginTransition || !ok {
			continue
		}
		tmp := &cssElemStyle{n: before.n, pseudo: before.pseudo, matched: make([]cssMatched, 0, len(before.matched)), parent: before.parent, dropped: before.dropped}
		for j := range before.matched {
			if j != i {
				tmp.matched = append(tmp.matched, before.matched[j])
			}
		}
		return c.cssGet(tmp, prop)
	}
	return c.cssGet(before, prop)
}

// cssTransFlushSchedule queues a rendering opportunity for a page with
// transitions (cssTransFlush).
func (c *Context) cssTransFlushSchedule() {
	st := c.css
	if c.page == nil || c.disposed || st == nil || !st.transRules {
		return
	}
	a := c.cssAnims()
	if a.flushing {
		return
	}
	a.flushing = true
	c.post(func() { c.cssTransFlush(a) })
}

// cssTransFlush is a rendering opportunity of a page with transitions:
// the styles of rendered elements that changes dropped (or that were
// never computed) are computed, as a browser does at its next frame. A
// transition starts when an element's style is computed after a change,
// and a page may wait for its transitionend without reading any style.
func (c *Context) cssTransFlush(a *cssAnimState) {
	a.flushing = false
	if c.disposed || c.doc == nil || c.page == nil {
		return
	}
	if c.readyState == "loading" {
		// the first styles once the document is parsed
		a.flushing = true
		f := newFn(c.realm(), "", func(*js.Call) (js.Value, error) {
			c.cssTransFlush(a)
			return js.Undefined, nil
		})
		c.addTimer(f, 50*time.Millisecond, false, nil)
		return
	}
	st := c.cssValidateCache()
	defer func() { a.inherited, a.still = nil, nil }()
	st.cleared = nil // (a change after this is noted again)
	if nodes, all := st.transDirty.take(); !all {
		rendered := map[*html.Node]bool{c.doc: true}
		var isRendered func(n *html.Node) bool // connected ones
		inRendered := func(n *html.Node) bool {
			p, ok := c.renderParent(n)
			return ok && p != nil && isRendered(p)
		}
		isRendered = func(n *html.Node) bool {
			r, ok := rendered[n]
			if !ok {
				r = inRendered(n) && c.renderedSelfIn(n, true, st)
				rendered[n] = r
			}
			return r
		}
		for _, n := range nodes {
			switch {
			case !c.isConnected(n):
				delete(a.last, cssStyleKey{n: n})
				for p := range cssTransPseudos {
					delete(a.last, cssStyleKey{n, p})
				}
			case inRendered(n):
				if st.styles[n] == nil {
					c.cssStyleOf(n, "")
				}
				c.cssTransFlushPseudos(st, n)
			}
		}
		return
	}
	var walk func(root *html.Node)
	walk = func(root *html.Node) {
		for n := root.FirstChild; n != nil; n = n.NextSibling {
			if n.Type != html.ElementNode {
				continue
			}
			es := st.styles[n]
			if es == nil {
				es = c.cssStyleOf(n, "")
			}
			c.cssTransFlushPseudos(st, n)
			if c.cssGet(es, "display") == "none" {
				continue
			}
			if sr := c.shadowRoots.get(n); sr != nil {
				walk(sr)
			}
			if !isTag(n, "template") {
				walk(n)
			}
		}
	}
	walk(c.doc)
	for k := range a.last {
		if !c.isConnected(k.n) {
			delete(a.last, k)
		}
	}
}

// cssTransFlushPseudos computes the styles of n's pseudo-elements that a
// change dropped.
func (c *Context) cssTransFlushPseudos(st *cssState, n *html.Node) {
	for p := range st.stalePseudo[n] {
		if cssTransPseudos[p] {
			c.cssStyleOf(n, p)
		}
	}
}

// cssAncestorAnimates reports whether an ancestor's effects set an
// inherited property: the element's value changes with them, which starts
// no transition. It returns the transition of the nearest one, if that is
// what sets it.
func (c *Context) cssAncestorAnimates(k cssStyleKey, prop string) (*cssTransition, bool) {
	info := cssProps[prop]
	if info == nil || !info.inherited {
		return nil, false
	}
	a := c.css.anim
	e := k.n // (a pseudo-element inherits from its element)
	if k.pseudo == "" {
		e = c.cssInheritParent(e)
	}
	for ; e != nil; e = c.cssInheritParent(e) {
		ae := a.elems[cssStyleKey{n: e}]
		if ae == nil {
			continue
		}
		if ae.transBlock != nil {
			if _, ok := ae.transBlock.lookup(prop); ok {
				return a.trans[cssStyleKey{n: e}][prop], true
			}
		}
		if ae.animBlock != nil {
			if _, ok := ae.animBlock.lookup(prop); ok {
				return nil, true
			}
		}
	}
	return nil, false
}

// cssTransCandidates lists the properties whose value may differ between
// the before-change and after-change styles: the transitioned longhands
// named, or for all, those the changed declarations set (and the
// inherited ones when the parent style changed).
func (c *Context) cssTransCandidates(es, before, base *cssElemStyle, list *cssTransList) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	all := false
	for _, p := range list.props {
		switch {
		case p == "all":
			all = true
		case p == "none":
		default:
			for _, l := range cssTransLonghands(p) {
				add(l)
			}
		}
	}
	if !all {
		return out
	}
	addBlock := func(b *cssDeclBlock) {
		for _, e := range b.longhands() {
			if e.pending != nil {
				for _, l := range cssTransLonghands(e.pending.name) {
					add(l)
				}
				continue
			}
			if l := cssLogicalToPhysical[e.name]; l != "" {
				add(l)
			} else {
				add(e.name)
			}
		}
	}
	for _, m := range cssMatchedDiff(before.baseMatched(), base.matched) {
		addBlock(m.block)
	}
	// the inherited values that changed, and the declared ones that may be
	// relative to them (em, currentcolor, var())
	if ch := c.cssInheritedChanges(before.parent, base.parent); len(ch) > 0 || before.changed != nil {
		for name := range before.changed {
			add(name)
		}
		for _, name := range ch {
			add(name)
		}
		for i := range base.matched {
			addBlock(base.matched[i].block)
		}
	}
	return out
}

// cssInheritedChanges lists the inherited properties, custom ones included,
// that have other values in np than in the style bp of the same element. The
// children of an element ask for the same two (cssAnimState.inherited).
func (c *Context) cssInheritedChanges(bp, np *cssElemStyle) []string {
	if bp == np {
		return nil
	}
	if bp == nil || np == nil {
		return cssInheritedAnimatable()
	}
	a := c.cssAnims()
	k := [2]*cssElemStyle{bp, np}
	if ch, ok := a.inherited[k]; ok {
		return ch
	}
	// only what the declarations that differ set, and what bp and np inherit
	// themselves, can change, and what is relative to it
	may := map[string]bool{}
	note := func(name string) {
		if l, ok := cssLogicalToPhysical[name]; ok && l != "" {
			name = l
		}
		if info := cssProps[name]; info != nil && info.inherited || strings.HasPrefix(name, "--") {
			may[name] = true
		}
	}
	for name := range bp.changed {
		note(name)
	}
	set := func(b *cssDeclBlock) {
		for _, e := range b.longhands() {
			note(e.name)
			if e.pending != nil {
				for _, l := range cssTransLonghands(e.pending.name) {
					note(l)
				}
			}
			if e.name == "all" {
				for _, l := range cssInheritedAnimatable() {
					may[l] = true
				}
			}
		}
	}
	diff := cssMatchedDiff(bp.matched, np.matched)
	for _, m := range diff {
		set(m.block)
	}
	for _, name := range c.cssInheritedChanges(bp.parent, np.parent) {
		may[name] = true
	}
	if len(may) > 0 {
		for i := range np.matched {
			set(np.matched[i].block)
		}
	}
	var ch []string
	for name := range may {
		same := false
		if strings.HasPrefix(name, "--") {
			v, ok := c.cssCustom(bp, name)
			w, ok2 := c.cssCustom(np, name)
			same = v == w && ok == ok2
		} else {
			same = c.cssGet(bp, name) == c.cssGet(np, name)
		}
		if !same {
			ch = append(ch, name)
		}
	}
	sort.Strings(ch)
	if a.inherited == nil || len(a.inherited) > 1<<12 {
		a.inherited = map[[2]*cssElemStyle][]string{}
	}
	a.inherited[k] = ch
	return ch
}

var cssInheritedAnimatableList []string

// cssInheritedAnimatable lists the animatable inherited properties.
func cssInheritedAnimatable() []string {
	if cssInheritedAnimatableList == nil {
		l := []string{}
		for name, info := range cssProps {
			if info.inherited && cssAnimatable(name) {
				l = append(l, name)
			}
		}
		sort.Strings(l)
		cssInheritedAnimatableList = l
	}
	return cssInheritedAnimatableList
}

// cssTransValue is a transition's value at now; ok false once it is done.
func (c *Context) cssTransValue(t *cssTransition, base *cssElemStyle, now float64) (string, bool) {
	now = t.at(now)
	if now >= t.start+t.duration {
		return t.to, false
	}
	p := 0.0
	if now >= t.start && t.duration > 0 {
		p = (now - t.start) / t.duration
	}
	p = t.easing.at(p, now < t.start)
	if v, ok := c.cssInterpolate(base, t.prop, t.from, t.to, p); ok {
		return v, true
	}
	return cssDiscrete(t.from, t.to, p), true
}

// cssTransStart adds a transition and schedules its events.
func (c *Context) cssTransStart(k cssStyleKey, t *cssTransition) {
	a := c.css.anim
	if a.trans[k] == nil {
		a.trans[k] = map[string]*cssTransition{}
	}
	a.trans[k][t.prop] = t
	t.seq = a.transSeq
	if c.page != nil {
		c.cssAnimFrame()
		t.turn = c.page.turn
	}
	if a.elems[k] == nil {
		a.elems[k] = &cssAnimElem{}
	}
	c.cssTransSchedule(k, t)
	c.cssAnimPend(func(shift float64) {
		if a.trans[k][t.prop] != t || t.clock != nil {
			return
		}
		t.start += shift
		c.cssAnimTold(t.obj, false, 0)
		if t.timer != 0 {
			c.clearTimer(t.timer)
			t.timer = 0
		}
		c.cssTransSchedule(k, t)
		c.cssAnimChanged(k)
	})
}

// cssTransSchedule schedules the next event of a transition:
// transitionrun at once, transitionstart after the delay, transitionend
// at the end.
func (c *Context) cssTransSchedule(k cssStyleKey, t *cssTransition) {
	now := c.now()
	at := t.at(now)
	var fire func()
	switch {
	case !t.run:
		fire = func() {
			t.run = true
			c.cssTransEvent(k, "transitionrun", t.prop, math.Max(math.Min(-t.delay, t.duration), 0)/1000)
		}
	case !t.started:
		at = t.start
		fire = func() {
			t.started = true
			c.cssTransEvent(k, "transitionstart", t.prop, math.Max(math.Min(-t.delay, t.duration), 0)/1000)
		}
	default:
		at = t.start + t.duration
		fire = func() {
			if a := c.css.anim; a.trans[k][t.prop] == t {
				delete(a.trans[k], t.prop)
				c.cssAnimTold(t.obj, false, cssAnimDone)
				c.cssAnimChanged(k)
			}
			c.cssTransEvent(k, "transitionend", t.prop, t.duration/1000)
		}
	}
	wait, ok := t.when(at, now)
	if !ok {
		return // (a script holds it)
	}
	f := newFn(c.realm(), "", func(*js.Call) (js.Value, error) {
		t.timer = 0
		fire()
		if a := c.css.anim; a.trans[k][t.prop] == t {
			c.cssTransSchedule(k, t)
		}
		return js.Undefined, nil
	})
	t.timer = c.addTimer(f, cssTimerDelay(wait), false, nil)
}

// cssTransCancel removes a running transition (transitioncancel).
func (c *Context) cssTransCancel(k cssStyleKey, prop string) {
	a := c.css.anim
	t := a.trans[k][prop]
	if t == nil {
		return
	}
	delete(a.trans[k], prop)
	if len(a.trans[k]) == 0 {
		delete(a.trans, k)
	}
	if t.timer != 0 {
		c.clearTimer(t.timer)
		t.timer = 0
	}
	c.cssAnimTold(t.obj, false, cssAnimCanceled)
	// (the events of the frames it had fire first)
	at := t.at(c.cssAnimFrame())
	if run, started := t.run, t.started; run || t.clock != nil || at > t.start-t.delay {
		elapsed := math.Max(0, at-t.start) / 1000
		f := newFn(c.realm(), "", func(*js.Call) (js.Value, error) {
			before := math.Max(math.Min(-t.delay, t.duration), 0) / 1000
			if !run {
				c.cssTransEvent(k, "transitionrun", prop, before)
			}
			if !started && at >= t.start {
				c.cssTransEvent(k, "transitionstart", prop, before)
			}
			c.cssTransEvent(k, "transitioncancel", prop, elapsed)
			return js.Undefined, nil
		})
		c.addTimer(f, 0, false, nil)
	}
}

// cssTransExpire removes the transitions of k that are done at now.
func (c *Context) cssTransExpire(k cssStyleKey, now float64) {
	a := c.css.anim
	for p, t := range a.trans[k] {
		if t.at(now) >= t.start+t.duration && t.timer == 0 {
			delete(a.trans[k], p)
			c.cssAnimTold(t.obj, false, cssAnimDone)
		}
	}
	if len(a.trans[k]) == 0 {
		delete(a.trans, k)
	}
}

func (c *Context) cssTransEvent(k cssStyleKey, typ, prop string, elapsed float64) {
	if !c.isConnected(k.n) || k.pseudo != "" && !cssAnimShown(k.pseudo) {
		return
	}
	ev := c.newEventObject("TransitionEvent", typ, true, typ != "transitionrun" && typ != "transitionstart" && typ != "transitioncancel")
	c.setEventField(ev, "propertyName", prop)
	c.setEventField(ev, "elapsedTime", math.Round(elapsed*1e6)/1e6)
	c.setEventField(ev, "pseudoElement", cssPseudoText(k.pseudo))
	if t, ok := asObj(c.wrap(k.n)); ok {
		c.dispatch(t, ev)
	}
}

// ---------------------------------------------------------------------------
// Web Animations (webapis.js keeps the timing model; it tells this file
// each animation's keyframes, timing and times)

type cssWebAnim struct {
	obj    *js.Object
	n      *html.Node
	pseudo string
	eff    cssEffect
	seq    int
}

// cssWebAnimsOf returns the Web Animations of an element, or of its
// pseudo-element, in composite order.
func (c *Context) cssWebAnimsOf(n *html.Node, pseudo string) []*cssWebAnim {
	a := c.css.anim
	if a == nil || len(a.web) == 0 {
		return nil
	}
	ws := a.webOf[n]
	for _, w := range ws {
		if w.pseudo != pseudo {
			out := make([]*cssWebAnim, 0, len(ws))
			for _, w := range ws {
				if w.pseudo == pseudo {
					out = append(out, w)
				}
			}
			return out
		}
	}
	return ws
}

// cssWebIndex moves w from its old target's list to its current one,
// keeping each list in composite order.
func (a *cssAnimState) cssWebIndex(w *cssWebAnim, old *html.Node) {
	if old != nil {
		ws := a.webOf[old]
		for i, x := range ws {
			if x == w {
				ws = without(ws, i)
				break
			}
		}
		if len(ws) == 0 {
			delete(a.webOf, old)
		} else {
			a.webOf[old] = ws
		}
	}
	if w.n == nil {
		return
	}
	ws := a.webOf[w.n]
	for _, x := range ws {
		if x == w {
			return
		}
	}
	ws = append(ws, w)
	sort.Slice(ws, func(i, j int) bool { return ws[i].seq < ws[j].seq })
	a.webOf[w.n] = ws
}

// installAnimNatives adds the helpers webapis.js uses for Web Animations.
func (c *Context) installAnimNatives(nat *js.Object) {
	c.installAnimObjects(nat)
	// animSync(anim, target, pseudo, frames, timing, startTime, holdTime,
	// rate): the animation's effect now; a null target removes it.
	_ = nat.Set("animSync", newFn(c.realm(), "animSync", func(call *js.Call) (js.Value, error) {
		obj, ok := asObj(call.Arg(0))
		if !ok {
			return js.Undefined, nil
		}
		a := c.cssAnims()
		prev := a.web[obj]
		target := c.nodeArg(call.Arg(1))
		if target == nil || target.Type != html.ElementNode {
			if prev != nil {
				delete(a.web, obj)
				old := prev.n
				prev.n = nil
				a.cssWebIndex(prev, old)
				c.cssAnimChanged(cssStyleKey{old, prev.pseudo})
			}
			return js.Undefined, nil
		}
		w := prev
		if w == nil {
			a.webSeq++
			w = &cssWebAnim{obj: obj, seq: a.webSeq}
		}
		var old *html.Node
		if prev != nil && prev.n != target {
			old = prev.n
			c.cssAnimChanged(cssStyleKey{old, prev.pseudo})
		}
		w.n = target
		if prev == nil || old != nil {
			a.cssWebIndex(w, old)
		}
		w.pseudo = strings.TrimPrefix(strings.TrimPrefix(call.String(2), ":"), ":")
		if call.Arg(2).IsNull() || call.Arg(2).IsUndefined() {
			w.pseudo = ""
		}
		c.cssWebFrames(&w.eff, call.Arg(3))
		c.cssWebTiming(&w.eff, call.Arg(4))
		start, hold := call.Arg(5), call.Arg(6)
		w.eff.rate = toNum(call.Arg(7))
		w.eff.idle = false
		switch {
		case !hold.IsNull() && !hold.IsUndefined():
			w.eff.held, w.eff.hold = true, toNum(hold)
		case !start.IsNull() && !start.IsUndefined():
			w.eff.held, w.eff.start = false, toNum(start)
		default:
			w.eff.idle = true
		}
		a.web[obj] = w
		c.cssAnimChanged(cssStyleKey{target, w.pseudo})
		return js.Undefined, nil
	}))
	// animValues(anim): the property values of an animation's effect now
	// (commitStyles), as [name, value] pairs.
	_ = nat.Set("animValues", newFn(c.realm(), "animValues", func(call *js.Call) (js.Value, error) {
		obj, ok := asObj(call.Arg(0))
		a := c.cssAnims()
		var pairs []js.Value
		var n *html.Node
		var eff *cssEffect
		if w := a.web[obj]; ok && w != nil {
			n, eff = w.n, &w.eff
		} else if o := a.objects[obj]; ok && o != nil && o.k.pseudo == "" {
			if n = o.k.n; o.an != nil {
				eff = &o.an.eff
			} else if c.isConnected(n) {
				pairs = append(pairs, c.realm().NewArray(js.Str(o.tr.prop), js.Str(c.cssGet(c.cssStyleOf(n, ""), o.tr.prop))).Value())
			}
		}
		if eff != nil && c.isConnected(n) {
			es := c.cssStyleOf(n, "")
			base := &cssElemStyle{n: n, matched: es.baseMatched(), parent: es.parent}
			vals := map[string]string{}
			// Chrome commits the end values of an effect that has just
			// reached its end (finish()), filling or not.
			now := c.cssAnimFrame()
			if l, ok := eff.local(now); ok && eff.rate >= 0 {
				tm := &eff.tm
				after := math.Max(math.Min(tm.delay+tm.activeDuration(), tm.endTime()), 0)
				if l == after && tm.fill != "forwards" && tm.fill != "both" {
					cp := *eff
					cp.tm.fill = "both"
					eff = &cp
				}
			}
			c.cssEffectValues(eff, base, now, vals)
			names := make([]string, 0, len(vals))
			for k := range vals {
				names = append(names, k)
			}
			sort.Strings(names)
			for _, k := range names {
				pairs = append(pairs, c.realm().NewArray(js.Str(k), js.Str(vals[k])).Value())
			}
		}
		return c.realm().NewArray(pairs...).Value(), nil
	}))
	// animNow(): the document timeline's time, the current frame's.
	_ = nat.Set("animNow", newFn(c.realm(), "animNow", func(call *js.Call) (js.Value, error) {
		return js.Number(c.cssAnimFrame()), nil
	}))
	// easingAt(easing, p, before): an easing function's output; NaN for
	// an invalid easing.
	_ = nat.Set("easingAt", newFn(c.realm(), "easingAt", func(call *js.Call) (js.Value, error) {
		e, ok := cssParseEasing(call.String(0))
		if !ok {
			return js.Number(math.NaN()), nil
		}
		return js.Number(e.at(toNum(call.Arg(1)), call.Bool(2))), nil
	}))
}

// cssWebFrames reads keyframes from webapis.js: [{offset, easing,
// decls}], decls the keyframe's declarations as text.
func (c *Context) cssWebFrames(e *cssEffect, v js.Value) {
	arr, ok := asObj(v)
	if !ok {
		e.frames, e.props, e.reach = nil, nil, nil
		return
	}
	n := int(toInt(jsGet(arr, "length")))
	var frames []*cssFrame
	for i := 0; i < n; i++ {
		f, ok := asObj(jsGet(arr, strconv.Itoa(i)))
		if !ok {
			continue
		}
		decls := toStr(jsGet(f, "decls"))
		ease, ok := cssParseEasing(toStr(jsGet(f, "easing")))
		var old *cssFrame
		if i < len(e.frames) {
			old = e.frames[i]
		}
		fr := &cssFrame{offset: toNum(jsGet(f, "offset")), easing: ease, eased: ok}
		if old != nil && old.block != nil && cssBlockText(old.block) == decls {
			fr.block = old.block
		} else {
			fr.block = cssParseInlineStyle(decls, false)
		}
		frames = append(frames, fr)
	}
	sort.SliceStable(frames, func(i, j int) bool { return frames[i].offset < frames[j].offset })
	seen := map[string]bool{}
	var props []string
	for _, f := range frames {
		props = cssFrameProps(f.block, seen, props)
	}
	e.frames, e.props, e.reach = frames, props, nil
	e.cBase, e.cParent = nil, nil
}

// cssBlockText is the text a Web Animations keyframe block was parsed
// from.
func cssBlockText(b *cssDeclBlock) string {
	var sb strings.Builder
	for _, d := range b.decls {
		sb.WriteString(d.name)
		sb.WriteString(": ")
		sb.WriteString(d.value)
		sb.WriteString("; ")
	}
	return sb.String()
}

// cssWebTiming reads an effect's timing from webapis.js.
func (c *Context) cssWebTiming(e *cssEffect, v js.Value) {
	o, ok := asObj(v)
	if !ok {
		return
	}
	num := func(k string, def float64) float64 {
		x := jsGet(o, k)
		if x.IsUndefined() || x.IsNull() {
			return def
		}
		f := toNum(x)
		if math.IsNaN(f) {
			return def
		}
		return f
	}
	e.tm.delay = num("delay", 0)
	e.tm.endDelay = num("endDelay", 0)
	e.tm.duration = num("duration", 0)
	e.tm.iterations = num("iterations", 1)
	e.tm.iterStart = num("iterationStart", 0)
	e.tm.direction = toStr(jsGet(o, "direction"))
	e.tm.fill = toStr(jsGet(o, "fill"))
	if e.tm.fill == "auto" {
		e.tm.fill = "none"
	}
	e.tm.easing, _ = cssParseEasing(toStr(jsGet(o, "easing")))
	e.defEase = nil
}
