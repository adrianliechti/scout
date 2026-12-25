package browser

// HTML element insertion, removal and attribute change steps. The mutation
// primitives (mutation.go) report every change through htmlMutation.

import "github.com/adrianliechti/scout/html"

// htmlMutation runs the HTML-specific steps of a DOM change. It must stay
// cheap: it is called for every mutation record.
func (c *Context) htmlMutation(rec *mutationRecord) {
	t := rec.target
	if t == nil || t.Type != html.ElementNode && rec.typ != "childList" {
		return
	}
	c.imgMutation(rec)   // html_image.go
	c.mediaMutation(rec) // media_player.go
	switch rec.typ {
	case "childList":
		if len(rec.added) == 0 && len(rec.removed) == 0 {
			return
		}
		c.mediaTrackMutation(rec) // media.go: <track> insertion steps
		if !mayContainOption(rec.added) && !mayContainOption(rec.removed) {
			return
		}
		// Inserting only disabled, unselected options leaves an empty
		// selection alone (as Blink does); any other change of the list of
		// options asks for a reset.
		if sel := c.selectContaining(t); sel != nil { // before the subtree walks below
			if c.insertsSelectableOption(rec.added) || hasOption(rec.removed) {
				if one, ok := c.hstate().selInit.lookup(sel); ok && !hasAttr(sel, "multiple") {
					// An inserted selected option deselects the others.
					var last *html.Node
					for _, n := range rec.added {
						if isTag(n, "option") && c.optionSelectedRaw(n) {
							last = n
						}
						walkDescendants(n, func(x *html.Node) bool {
							if isTag(x, "option") && c.optionSelectedRaw(x) {
								last = x
							}
							return true
						})
					}
					if last != nil && c.selectOf(last) == sel {
						for _, o := range selectOptionNodes(sel) {
							if o != last && c.optionSelectedRaw(o) {
								c.selectedState.set(o, false)
							}
						}
					} else if last == nil && one != nil && c.optionSelectedRaw(one) && c.selectOf(one) == sel {
						return // the one selected option remains it
					}
				}
				c.selectednessSetting(sel)
			}
		}
	case "attributes":
		if t.Namespace != "" {
			return
		}
		if t == c.focused && rec.attrName == "hidden" && hasAttr(t, "hidden") {
			c.blur() // (at once, as Blink does; focusFixup for the rest)
		}
		switch t.Data {
		case "details":
			if rec.attrName == "name" {
				c.detailsGroup(t, false)
			}
			if rec.attrName == "open" && (rec.oldValue != nil) != hasAttr(t, "open") {
				c.detailsToggle(t, rec.oldValue == nil)
				if rec.oldValue == nil {
					c.detailsGroup(t, true)
				}
			}
		case "canvas":
			if c.ly != nil && (rec.attrName == "width" || rec.attrName == "height") {
				// Setting either attribute resets the bitmap.
				if s := c.ly.cvSurfaces.get(t); s != nil && !s.placeholder {
					s.resize(canvasDim(t, "width", 300), canvasDim(t, "height", 150))
					s.tainted = false
				}
			}
		case "option":
			if rec.attrName == "selected" {
				c.optionSelectedAttrChanged(t)
			}
		case "select":
			if rec.attrName == "multiple" || rec.attrName == "size" {
				if _, ok := c.hstate().selInit.lookup(t); ok {
					if rec.attrName == "multiple" && !hasAttr(t, "multiple") {
						// Dropping multiple keeps the first selected option.
						first := true
						for _, o := range selectOptionNodes(t) {
							if c.optionSelectedRaw(o) {
								if !first {
									c.selectedState.set(o, false)
								}
								first = false
							}
						}
					}
					c.selectednessSetting(t)
				}
			}
		case "input":
			switch rec.attrName {
			case "type":
				c.inputTypeChanged(t, rec.oldValue)
			case "value":
				if hs := c.hstate(); hs.cleanValue.get(t) {
					hs.cleanValue.del(t)
					c.values.del(t)
				}
			case "min", "max", "step":
				// The value sanitization algorithm runs again.
				if v, ok := c.values.lookup(t); ok && inputType(t) == "range" {
					c.values.set(t, c.sanitize(t, "range", v))
				}
			case "multiple":
				if v, ok := c.values.lookup(t); ok && inputType(t) == "email" {
					c.values.set(t, c.sanitize(t, "email", v))
				}
			}
		}
	}
}

func (c *Context) detailsToggle(n *html.Node, open bool) {
	hs := c.hstate()
	task := hs.detailsToggles.get(n)
	if task == nil {
		task = &toggleTask{}
		hs.detailsToggles.set(n, task)
	}
	if open {
		c.queueToggle(task, n, "closed", "open", nil)
	} else {
		c.queueToggle(task, n, "open", "closed", nil)
	}
}

// Opening a named details closes the previous member. A details that
// joins the group already open yields to the existing open member.
func (c *Context) detailsGroup(n *html.Node, opening bool) {
	if !hasAttr(n, "open") {
		return
	}
	name := attr(n, "name")
	if name == "" {
		return
	}
	member := func(x *html.Node) bool {
		return x != n && isTag(x, "details") && hasAttr(x, "open") && attr(x, "name") == name
	}
	other := rootOf(n)
	if !member(other) {
		other = findFirst(other, member)
	}
	if other != nil {
		if opening {
			c.removeAttribute(other, "open")
		} else {
			c.removeAttribute(n, "open")
		}
	}
}

// Text changes and childless elements other than options cannot
// change a list of options. Skip the ancestor walk for these frequent
// mutations, including most insertions by the HTML parser.
func mayContainOption(nodes []*html.Node) bool {
	for _, n := range nodes {
		if n.FirstChild != nil || isTag(n, "option") {
			return true
		}
	}
	return false
}

// insertsSelectableOption reports whether nodes contain an option that is
// selected or not disabled.
func (c *Context) insertsSelectableOption(nodes []*html.Node) bool {
	for _, n := range nodes {
		if n.Type != html.ElementNode && n.Type != html.DocumentNode {
			continue
		}
		found := false
		walkDescendants(n, func(x *html.Node) bool {
			if found {
				return false
			}
			if isTag(x, "option") && (c.optionSelectedRaw(x) || !c.isDisabled(x)) {
				found = true
			}
			return true
		})
		if found || isTag(n, "option") && (c.optionSelectedRaw(n) || !c.isDisabled(n)) {
			return true
		}
	}
	return false
}

// hasOption reports whether any of nodes is or contains an <option>.
func hasOption(nodes []*html.Node) bool {
	for _, n := range nodes {
		if n.Type != html.ElementNode && n.Type != html.DocumentNode {
			continue
		}
		if isTag(n, "option") {
			return true
		}
		if findFirst(n, func(x *html.Node) bool { return isTag(x, "option") }) != nil {
			return true
		}
	}
	return false
}

// selectContaining returns the select whose list of options would include
// an option child of n (n itself when it is a select).
func (c *Context) selectContaining(n *html.Node) *html.Node {
	groups := 0
	for p := n; p != nil && p.Type == html.ElementNode; p = p.Parent {
		if p.Namespace != "" {
			continue
		}
		switch p.Data {
		case "select":
			return p
		case "option", "hr", "datalist":
			return nil
		case "optgroup":
			groups++
			if groups > 1 {
				return nil
			}
		}
	}
	return nil
}

// inputTypeChanged runs the steps for an input whose type attribute
// changed (value mode transitions and sanitization).
func (c *Context) inputTypeChanged(n *html.Node, oldAttr *string) {
	oldType := "text"
	if oldAttr != nil {
		tmp := &html.Node{Type: html.ElementNode, Data: "input"}
		setAttrRaw(tmp, "type", *oldAttr)
		oldType = inputType(tmp)
	}
	newType := inputType(n)
	if oldType == newType {
		return
	}
	oldMode, newMode := valueMode(oldType), valueMode(newType)
	hs := c.hstate()
	before := c.controlValue(n)
	c.hstate().typed.del(n)
	tmp := &html.Node{Type: html.ElementNode, Data: "input"}
	setAttrRaw(tmp, "type", oldType)
	selectable := selectionAPIApplies(tmp)
	if oldMode == "filename" {
		hs.files.del(n)
	}
	switch {
	case oldMode == "value" && (newMode == "default" || newMode == "default/on"):
		v, ok := c.values.lookup(n)
		if !ok {
			v = c.sanitize(n, oldType, attr(n, "value"))
		}
		c.values.del(n)
		hs.cleanValue.del(n)
		if v != "" {
			c.setAttribute(n, "value", v)
		}
	case oldMode != "value" && newMode == "value":
		c.values.del(n)
		hs.cleanValue.del(n)
	case oldMode != "filename" && newMode == "filename":
		c.values.del(n)
		hs.cleanValue.del(n)
	case oldMode == "value" && newMode == "value":
		// The value carries over and is sanitized for the new type.
		v, ok := c.values.lookup(n)
		if !ok {
			v = c.sanitize(n, oldType, attr(n, "value"))
		}
		c.values.set(n, c.sanitize(n, newType, v))
		if !ok {
			hs.cleanValue.set(n, true)
		}
	}
	if !selectable || !selectionAPIApplies(n) || c.controlValue(n) != before {
		// (between two text types whose value stays, the selection does)
		c.selection.del(n)
		hs.selDir.del(n)
	}
	c.lyStateChanged(n)
}
