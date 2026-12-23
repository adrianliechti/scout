package browser

// The state of form controls (their values, checkedness, selection and
// validity) decides what :checked, :placeholder-shown, :valid and the like
// match. A page sets it one control at a time, often in between reading
// geometry: what changed is noted for each control, and before a style is
// read again, only the styles that rules with these pseudo-classes decide
// otherwise are dropped, as those of the other element states are
// (cssStatesChanged).

import "github.com/adrianliechti/scout/html"

// cssMaxFormChanged bounds the controls noted: past it, every style is
// dropped.
const cssMaxFormChanged = 4096

// watchFormState has the maps of form state tell what changes.
func (c *Context) watchFormState() {
	c.values.changed = c.formStateChanged
	c.checkedState.changed = c.formStateChanged
	c.selectedState.changed = c.formStateChanged
	c.indeterminate.changed = c.formStateChanged
	c.userValidity.changed = c.formStateChanged
	c.customValidity.changed = c.formStateChanged
}

// formStateChanged notes that the state of a control, which selectors may
// read, changed.
func (c *Context) formStateChanged(n *html.Node) {
	c.formChanges++
	st := c.css
	if st == nil || n == nil || !st.formState || st.formAll || st.dropAll {
		return
	}
	if k := len(st.formChanged); k > 0 && st.formChanged[k-1] == n {
		return
	}
	if !c.isConnected(n) {
		return // (inserting it drops the styles it decides)
	}
	if len(st.formChanged) >= cssMaxFormChanged {
		st.formChanged, st.formAll = nil, true
		return
	}
	st.formChanged = append(st.formChanged, n)
}

// takeFormChanged returns the controls whose state changed since the last
// call.
func (st *cssState) takeFormChanged() []*html.Node {
	nodes := st.formChanged
	st.formChanged = nil
	return nodes
}

// cssFormReaders returns the elements for which a form state pseudo-class
// may match otherwise once the state of controls is another: these, the
// other radio buttons of their groups (:indeterminate, and the :valid of
// required ones), the select of an option, and the forms and fieldsets
// around them (:valid, :invalid).
func (c *Context) cssFormReaders(controls []*html.Node) []*html.Node {
	if len(controls) == 0 {
		return nil
	}
	seen := make(map[*html.Node]bool, len(controls))
	out := make([]*html.Node, 0, len(controls))
	add := func(n *html.Node) {
		if n != nil && !seen[n] && n.Type == html.ElementNode && c.isConnected(n) {
			seen[n] = true
			out = append(out, n)
		}
	}
	grouped := map[*html.Node]bool{} // the radio buttons whose groups were added
	for _, n := range controls {
		if !c.isConnected(n) {
			continue
		}
		add(n)
		if isTag(n, "option") {
			if sel := c.selectOf(n); sel != nil {
				n = sel
				add(n)
			}
		}
		if isTag(n, "input") && inputType(n) == "radio" && !grouped[n] {
			for _, o := range c.radioGroup(n) {
				grouped[o] = true
				add(o)
			}
		}
		add(c.formOwner(n))
		for p := n.Parent; p != nil; p = p.Parent {
			if isTag(p, "form", "fieldset") {
				add(p)
			}
		}
	}
	return out
}
