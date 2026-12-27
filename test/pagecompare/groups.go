package main

import (
	"sort"
	"strings"
)

// A group is a recurring symptom, not an inferred CSS cause. Count all
// boxes before truncating the per-element detail in a large page's JSON.
type group struct {
	Boxes   int    `json:"boxes"`
	Visible int    `json:"visible"`
	Example string `json:"example"`
}

func (d boxDiff) inView() bool {
	return d.e.View && !d.e.Hidden || d.c.View && !d.c.Hidden
}

func (d boxDiff) wraps() bool {
	return d.e.Lines > 0 && d.c.Lines > 0 && d.e.Lines != d.c.Lines
}

func (d boxDiff) groupName() string {
	a, b := d.e, d.c
	switch {
	case a.Hidden && b.Hidden:
		return "Hidden content"
	case a.Style["display"] != b.Style["display"]:
		return "Display"
	case a.Rect[2]*a.Rect[3] == 0 || b.Rect[2]*b.Rect[3] == 0:
		return "Empty box"
	case d.wraps():
		return "Text wrapping"
	}
	switch b.Tag {
	case "input", "textarea", "select", "button":
		return "Form controls"
	case "svg", "path", "rect", "use", "g", "image", "circle":
		return "SVG"
	case "img", "video", "canvas", "iframe":
		return "Images and embedded content"
	}
	switch b.Style["position"] {
	case "fixed", "absolute", "sticky":
		return "Positioned elements"
	}
	switch display := b.Style["display"]; {
	case strings.Contains(display, "grid"):
		return "Grid"
	case strings.Contains(display, "flex"):
		return "Flexbox"
	case strings.Contains(display, "table"):
		return "Tables"
	case display == "inline":
		return "Inline boxes"
	}
	return "Other boxes"
}

func (r *pageResult) classify(ds []boxDiff) {
	r.Groups = make(map[string]*group)
	for _, d := range ds {
		name := d.groupName()
		g := r.Groups[name]
		if g == nil {
			g = &group{Example: d.e.Sel}
			r.Groups[name] = g
		}
		g.Boxes++
		if d.inView() {
			if g.Visible == 0 {
				g.Example = d.e.Sel
			}
			g.Visible++
			r.Visible++
		}
		if d.wraps() {
			r.Wraps++
		}
	}
}

// rankedGroups counts distinct URLs first, even in a file with multiple
// viewport sizes. Break ties by the number of affected boxes.
type rankedGroup struct {
	name, example  string
	sites, visible map[string]bool
	boxes, inView  int
}

func rankedGroups(pages []pageResult) []*rankedGroup {
	var out []*rankedGroup
	groups := map[string]*rankedGroup{}
	for _, p := range pages {
		for name, g := range p.Groups {
			r := groups[name]
			if r == nil {
				r = &rankedGroup{name: name, sites: map[string]bool{}, visible: map[string]bool{}}
				groups[name] = r
				out = append(out, r)
			}
			r.sites[p.Page] = true
			if r.example == "" || r.inView == 0 && g.Visible > 0 {
				r.example = p.Name + " " + g.Example
			}
			if g.Visible > 0 {
				r.visible[p.Page] = true
			}
			r.boxes += g.Boxes
			r.inView += g.Visible
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if len(a.visible) != len(b.visible) {
			return len(a.visible) > len(b.visible)
		}
		if len(a.sites) != len(b.sites) {
			return len(a.sites) > len(b.sites)
		}
		if a.inView != b.inView {
			return a.inView > b.inView
		}
		return a.name < b.name
	})
	return out
}
