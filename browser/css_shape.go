package browser

import "strings"

// A shape() command (CSS Shapes §3.1). Keep slices into the arguments
// while reading it. The specified and computed values use the same grammar.
type cssShapeCommand struct {
	kind        string
	by          bool
	end         []cssValue
	controls    [2][]cssValue
	radii       []cssValue
	angle       *cssValue
	sweep, size string
}

func cssReadShapeCommand(args []cssValue) (cssShapeCommand, bool) {
	var cmd cssShapeCommand
	if len(args) == 0 || !args[0].isToken(tkIdent) {
		return cmd, false
	}
	cmd.kind = strings.ToLower(args[0].tok.value)
	if cmd.kind == "close" {
		return cmd, len(args) == 1
	}
	if len(args) < 3 || !args[1].isIdent("to") && !args[1].isIdent("by") {
		return cmd, false
	}
	cmd.by = args[1].isIdent("by")
	cmd.end = args[2:]
	switch cmd.kind {
	case "line", "move", "hline", "vline":
		return cmd, true
	case "curve", "smooth":
		for i := range cmd.end {
			if !cmd.end[i].isIdent("with") {
				continue
			}
			cmd.end, cmd.controls[0] = cmd.end[:i], cmd.end[i+1:]
			for j := range cmd.controls[0] {
				if cmd.controls[0][j].isDelim("/") {
					if cmd.kind == "smooth" || j == 0 || j+1 == len(cmd.controls[0]) {
						return cmd, false
					}
					cmd.controls[0], cmd.controls[1] = cmd.controls[0][:j], cmd.controls[0][j+1:]
					break
				}
			}
			return cmd, len(cmd.controls[0]) > 0
		}
		return cmd, cmd.kind == "smooth"
	case "arc":
		for i, a := range cmd.end {
			if a.isIdent("of") || a.isIdent("cw") || a.isIdent("ccw") || a.isIdent("large") || a.isIdent("small") || a.isIdent("rotate") {
				args, cmd.end = cmd.end[i:], cmd.end[:i]
				ok := cmd.arcOptions(args)
				return cmd, ok
			}
		}
	}
	return cmd, false
}

func (cmd *cssShapeCommand) arcOptions(args []cssValue) bool {
	for len(args) > 0 {
		v := args[0]
		args = args[1:]
		switch {
		case v.isIdent("of") && len(args) > 0 && cmd.radii == nil:
			n := 1
			if len(args) > 1 && !args[1].isToken(tkIdent) {
				n = 2
			}
			cmd.radii, args = args[:n], args[n:]
		case v.isIdent("rotate") && len(args) > 0 && cmd.angle == nil:
			cmd.angle, args = &args[0], args[1:]
		case (v.isIdent("cw") || v.isIdent("ccw")) && cmd.sweep == "":
			cmd.sweep = strings.ToLower(v.tok.value)
		case (v.isIdent("small") || v.isIdent("large")) && cmd.size == "":
			cmd.size = strings.ToLower(v.tok.value)
		default:
			return false
		}
	}
	return cmd.radii != nil
}

func (sh cssShapeParser) commandPoint(vals []cssValue, by bool) (string, bool) {
	if !by {
		return sh.position(vals)
	}
	if len(vals) != 2 {
		return "", false
	}
	x, ok := sh.length(&vals[0], false)
	if !ok {
		return "", false
	}
	y, ok := sh.length(&vals[1], false)
	if !ok {
		return "", false
	}
	return x + " " + y, true
}

func (sh cssShapeParser) commandEnd(cmd cssShapeCommand) (string, bool) {
	if cmd.kind != "hline" && cmd.kind != "vline" {
		return sh.commandPoint(cmd.end, cmd.by)
	}
	if len(cmd.end) != 1 {
		return "", false
	}
	v := &cmd.end[0]
	if cmd.by || !v.isToken(tkIdent) {
		return sh.length(v, false)
	}
	h := cmd.kind == "hline"
	k := strings.ToLower(v.tok.value)
	var pct string
	switch k {
	case "left", "x-start", "right", "x-end":
		if !h {
			return "", false
		}
	case "top", "y-start", "bottom", "y-end":
		if h {
			return "", false
		}
	case "center":
	default:
		return "", false
	}
	if sh.c == nil {
		return k, true
	}
	switch k {
	case "center":
		pct = "50%"
	case "top", "left", "x-start", "y-start":
		pct = "0%"
	default:
		pct = "100%"
	}
	return pct, true
}

// The default origin of a control point follows its command (to or by).
func cssControlOrigin(cp []cssValue) ([]cssValue, string, bool) {
	if len(cp) < 2 || !cp[len(cp)-2].isIdent("from") {
		return cp, "", true
	}
	origin := &cp[len(cp)-1]
	if !origin.isIdent("start") && !origin.isIdent("end") && !origin.isIdent("origin") {
		return nil, "", false
	}
	return cp[:len(cp)-2], strings.ToLower(origin.tok.value), true
}

func (sh cssShapeParser) commandText(out *strings.Builder, cmd cssShapeCommand) bool {
	out.WriteString(cmd.kind)
	if cmd.kind == "close" {
		return true
	}
	if cmd.by {
		out.WriteString(" by ")
	} else {
		out.WriteString(" to ")
	}
	end, ok := sh.commandEnd(cmd)
	if !ok {
		return false
	}
	out.WriteString(end)
	for i, cp := range cmd.controls {
		if len(cp) == 0 {
			break
		}
		pt, origin, ok := cssControlOrigin(cp)
		if !ok {
			return false
		}
		s, ok := sh.commandPoint(pt, cmd.by || origin != "")
		if !ok {
			return false
		}
		if i == 0 {
			out.WriteString(" with ")
		} else {
			out.WriteString(" / ")
		}
		out.WriteString(s)
		if origin != "" && !(origin == "origin" && !cmd.by || origin == "start" && cmd.by) {
			out.WriteString(" from ")
			out.WriteString(origin)
		}
	}
	if cmd.kind != "arc" {
		return true
	}
	out.WriteString(" of ")
	for i := range cmd.radii {
		s, ok := sh.length(&cmd.radii[i], false)
		if !ok {
			return false
		}
		if i > 0 {
			out.WriteByte(' ')
		}
		out.WriteString(s)
	}
	if cmd.sweep == "cw" {
		out.WriteString(" cw")
	}
	if cmd.size == "large" {
		out.WriteString(" large")
	}
	if cmd.angle != nil {
		angle, ok := cssAngleOnly(cmd.angle)
		if !ok {
			return false
		}
		if angle != 0 {
			out.WriteString(" rotate ")
			if sh.c != nil {
				out.WriteString(cssNumberRounded(angle) + "deg")
			} else {
				out.WriteString(cssSerializeValues([]cssValue{*cmd.angle}))
			}
		}
	}
	return true
}

func cssShapeCommands(f *cssValue) ([][]cssValue, bool) {
	parts := cssSplitCommas(cssFilterArgs(f))
	if len(parts) < 2 {
		return nil, false
	}
	head := parts[0]
	even := len(head) > 0 && head[0].isIdent("evenodd")
	if even || len(head) > 0 && head[0].isIdent("nonzero") {
		head = head[1:]
	}
	if len(head) < 2 || !head[0].isIdent("from") {
		return nil, false
	}
	parts[0] = head[1:]
	return parts, even
}

func (sh cssShapeParser) commands(f *cssValue) (string, bool) {
	parts, even := cssShapeCommands(f)
	if parts == nil {
		return "", false
	}
	start, ok := sh.position(parts[0])
	if !ok {
		return "", false
	}
	var out strings.Builder
	out.WriteString("shape(")
	if even {
		out.WriteString("evenodd ")
	}
	out.WriteString("from ")
	out.WriteString(start)
	for _, args := range parts[1:] {
		cmd, ok := cssReadShapeCommand(args)
		if !ok {
			return "", false
		}
		out.WriteString(", ")
		if !sh.commandText(&out, cmd) {
			return "", false
		}
	}
	out.WriteByte(')')
	return out.String(), true
}
