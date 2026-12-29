package office

import (
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
)

const maxSlides = 2000

func (d *Document) openSlides(main string) error {
	x := d.pack.xml(main)
	if x == nil {
		return d.pack.fail()
	}
	w, h := emu(x.child("sldSz").num("cx", 9144000)), emu(x.child("sldSz").num("cy", 6858000))
	if w < 10 || h < 10 || w > 20000 || h > 20000 {
		return ErrFormat
	}
	rels := d.pack.relations(main)
	var parts []string
	number := map[string]int{}
	for _, s := range x.child("sldIdLst").list("sldId") {
		if r, ok := rels[s.attr("r:id")]; ok && !r.external && len(parts) < maxSlides {
			parts = append(parts, r.target)
			number[r.target] = len(parts)
			d.Pages = append(d.Pages, Page{Width: w, Height: h})
		}
	}
	first := int(x.num("firstSlideNum", 1))
	tables := d.pack.xml(d.pack.related(main, "tableStyles"))
	themes := map[string]*theme{}
	parsed := map[string]*elem{} // layouts and masters
	part := func(name string) *elem {
		e, ok := parsed[name]
		if !ok {
			e = d.pack.xml(name)
			parsed[name] = e
		}
		return e
	}
	d.jump = func(target string) string {
		if n := number[target]; n > 0 {
			return "#page=" + strconv.Itoa(n)
		}
		return ""
	}
	d.load = func(i int) []*html.Node {
		slide := d.pack.xml(parts[i])
		if slide == nil {
			return nil
		}
		layoutPart := d.pack.related(parts[i], "slideLayout")
		masterPart := d.pack.related(layoutPart, "slideMaster")
		layout, master := part(layoutPart), part(masterPart)
		th := themes[masterPart]
		if th == nil {
			th = d.pack.theme(d.pack.related(masterPart, "theme"))
			themes[masterPart] = th
		}
		remap := map[string]string{}
		for _, a := range master.child("clrMap").children2() {
			remap[a.name] = a.val
		}
		for _, e := range []*elem{layout, slide} {
			for _, a := range e.at("clrMapOvr/overrideClrMapping").children2() {
				remap[a.name] = a.val
			}
		}
		pal := &palette{theme: th, remap: remap}
		u := func(px float64) string { return f(100*px/w) + "cqw" }
		styles := func(ph *elem) []*elem {
			out := []*elem{x.child("defaultTextStyle")}
			if ph == nil {
				return out
			}
			t := master.child("txStyles")
			switch slot(ph) {
			case "title":
				return append(out, t.child("titleStyle"))
			case "body":
				return append(out, t.child("bodyStyle"))
			}
			return append(out, t.child("otherStyle"))
		}
		fields := func(typ, s string) string {
			if typ == "slidenum" {
				return strconv.Itoa(first + i)
			}
			return s
		}
		on := func(part string) *canvas {
			return &canvas{doc: d, part: part, pal: pal, u: u, styles: styles, tables: tables, fields: fields}
		}
		inherit := func(ph *elem) []*elem {
			if ph == nil {
				return nil
			}
			var out []*elem
			l := placeholder(layout, ph, true)
			from := ph
			if l != nil {
				from = l.phOf()
			}
			if m := placeholder(master, from, false); m != nil {
				out = append(out, m)
			}
			if l != nil {
				out = append(out, l)
			}
			return out
		}
		var out []*html.Node
		for _, s := range []struct {
			e    *elem
			part string
		}{{slide, parts[i]}, {layout, layoutPart}, {master, masterPart}} {
			bg := s.e.at("cSld/bg")
			if bg == nil {
				continue
			}
			c := on(s.part)
			fill := source{fillIn(bg.child("bgPr")), pal}
			if r := bg.child("bgRef"); r != nil {
				fill = c.styled(r, "fillStyleLst")
			}
			g := presetShape("rect", nil, w, h)
			out = append(out, c.shape(g, look{fill: fill}, w, h, "")...)
			break
		}
		if truth(slide.attr("showMasterSp"), true) {
			if truth(layout.attr("showMasterSp"), true) {
				out = append(out, on(masterPart).tree(decoration(master), group{}, nil)...)
			}
			out = append(out, on(layoutPart).tree(decoration(layout), group{}, nil)...)
		}
		return append(out, on(parts[i]).tree(slide.at("cSld/spTree"), group{}, inherit)...)
	}
	return nil
}

// children2 returns the attributes of an element that may be nil.
func (e *elem) children2() []attr {
	if e == nil {
		return nil
	}
	return e.attrs
}

func (e *elem) phOf() *elem {
	for _, k := range e.children() {
		if strings.HasPrefix(k.name, "nv") {
			return k.at("nvPr/ph")
		}
	}
	return nil
}

// decoration is a layout or master without its placeholders.
func decoration(x *elem) *elem {
	t := &elem{name: "spTree"}
	for _, e := range x.at("cSld/spTree").children() {
		if e.phOf() == nil {
			t.kids = append(t.kids, e)
		}
	}
	return t
}

// slot is the kind of placeholder of a master that a placeholder is based
// on.
func slot(ph *elem) string {
	switch t := ph.attr("type"); t {
	case "title", "ctrTitle":
		return "title"
	case "", "body", "subTitle", "obj", "tbl", "chart", "dgm", "media", "clipArt", "pic":
		return "body"
	default:
		return t
	}
}

func placeholder(x, ph *elem, byIndex bool) *elem {
	idx := ph.attr("idx")
	var match *elem
	for _, e := range x.at("cSld/spTree").children() {
		p := e.phOf()
		if p == nil {
			continue
		}
		if byIndex && idx != "" && p.attr("idx") == idx {
			return e
		}
		if match == nil && slot(p) == slot(ph) && (!byIndex || idx == "" || p.attr("idx") == "") {
			match = e
		}
	}
	return match
}
