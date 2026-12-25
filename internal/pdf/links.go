package pdf

import "github.com/adrianliechti/scout/layout"

type targetPage struct {
	number int
	matrix layout.Xform
	height float64
}

func (in *interpreter) annotations(o object) {
	for _, a := range in.array(o) {
		in.annotationCount++
		if in.annotationCount > maxLines {
			in.err = ErrLimit
			return
		}
		d := in.dict(a)
		if d["Subtype"] != name("Link") || in.number(d["F"])&(1|2|32) != 0 {
			continue
		}
		r := in.rectangle(d["Rect"])
		if r == nil {
			continue
		}
		link := Link{Rect: in.state.ctm.Rect(box(*r)).Intersect(in.page.bounds())}
		if link.Rect.Empty() {
			continue
		}
		dest := d["Dest"]
		if action := in.dict(d["A"]); action != nil {
			switch action["S"] {
			case name("URI"):
				link.URI = in.textString(action["URI"])
				in.text += len(link.URI)
				if in.text > maxText {
					in.err = ErrLimit
					return
				}
			case name("GoTo"):
				dest = action["D"]
			default:
				continue
			}
		}
		if dest != nil && link.URI == "" {
			link.Page, link.Top = in.destination(dest)
		}
		if link.URI != "" || link.Page > 0 {
			in.page.Links = append(in.page.Links, link)
			if len(in.page.Links) >= 4096 {
				break
			}
		}
	}
}

// A local destination is an explicit array, an entry from the old
// catalog dictionary, or a string in the document's destination tree.
func (d *decoder) destination(o object) (int, float64) {
	dst := d.resolve(o)
	switch k := dst.(type) {
	case name:
		dst = d.dict(d.catalog["Dests"])[k]
	case pdfString:
		if d.named == nil {
			d.named = make(dict)
			d.readDestinations(d.dict(d.catalog["Names"])["Dests"], make(map[ref]bool), 0)
		}
		dst = d.named[name(k)]
	}
	if entry := d.dict(dst); entry != nil {
		dst = entry["D"]
	}
	a := d.array(dst)
	if len(a) < 1 {
		return 0, 0
	}
	r, ok := a[0].(ref)
	if !ok {
		return 0, 0
	}
	target := d.targets[r]
	var x, y float64
	var positioned bool
	if len(a) > 2 {
		switch d.name(a[1]) {
		case "XYZ":
			if len(a) > 3 {
				x, _ = numeric(d.resolve(a[2]))
				y, positioned = numeric(d.resolve(a[3]))
			}
		case "FitH", "FitBH":
			y, positioned = numeric(d.resolve(a[2]))
		case "FitR":
			if len(a) > 5 {
				x, _ = numeric(d.resolve(a[2]))
				y, positioned = numeric(d.resolve(a[5]))
			}
		}
	}
	if positioned {
		if _, top := target.matrix.Point(x, y); top > 0 && top < target.height {
			return target.number, top
		}
	}
	return target.number, 0
}

func (d *decoder) readDestinations(o object, seen map[ref]bool, depth int) {
	if o == nil || depth >= 64 || d.err != nil {
		return
	}
	if key, ok := o.(ref); ok {
		if seen[key] {
			return
		}
		seen[key] = true
	}
	node := d.dict(o)
	a := d.array(node["Names"])
	kids := d.array(node["Kids"])
	if !d.reserveMappings(len(a) + len(kids)) {
		return
	}
	for len(a) >= 2 {
		if s, ok := a[0].(pdfString); ok && len(s) <= 4096 {
			d.named[name(s)] = a[1]
		}
		a = a[2:]
	}
	for _, child := range kids {
		d.readDestinations(child, seen, depth+1)
	}
}
