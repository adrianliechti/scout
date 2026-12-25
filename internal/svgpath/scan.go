// Package svgpath reads SVG path commands without building a token list.
// SVG painting uses the valid prefix, while CSS requires the entire path.
package svgpath

import "strconv"

// Scanner reads the commands of a path or path fragment. Callers that
// require a complete path must check that the first command is M or m.
type Scanner struct {
	data     string
	Cmd      byte
	Implicit bool
	Args     [7]float64
	N        int
}

// New returns a scanner positioned before the first command.
func New(data string) Scanner { return Scanner{data: data} }

// Complete reports whether Next consumed all input and at least one command.
func (s *Scanner) Complete() bool { return len(s.data) == 0 && s.Cmd != 0 }

func space(d string) string {
	for len(d) > 0 {
		switch d[0] {
		case ' ', '\t', '\n', '\r', '\f':
			d = d[1:]
		default:
			return d
		}
	}
	return d
}

// Next reads one command (including an implicit repeated command) into
// Cmd and Args[:N]. It stops before the first incomplete or invalid command.
func (s *Scanner) Next() bool {
	d := space(s.data)
	if len(d) == 0 {
		s.data = ""
		return false
	}
	cmd := d[0]
	s.Implicit = false
	if cmd >= 'a' && cmd <= 'z' || cmd >= 'A' && cmd <= 'Z' {
		d = space(d[1:])
	} else {
		cmd = s.Cmd
		s.Implicit = true
		switch cmd | 0x20 {
		case 'm':
			cmd = cmd - 'm' + 'l'
		case 'z':
			return false
		}
	}
	var n int
	switch cmd | 0x20 {
	case 'z':
	case 'h', 'v':
		n = 1
	case 'm', 'l', 't':
		n = 2
	case 'q', 's':
		n = 4
	case 'c':
		n = 6
	case 'a':
		n = 7
	default:
		return false
	}
	for i := range n {
		if len(d) == 0 {
			return false
		}
		// Arc flags consume exactly one digit, even when adjacent to
		// another flag or coordinate (e.g. a1 1 0 001.03 1.71).
		if n == 7 && (i == 3 || i == 4) {
			if d[0] != '0' && d[0] != '1' {
				return false
			}
			s.Args[i] = float64(d[0] - '0')
			d = d[1:]
		} else {
			end := NumberEnd(d, 0)
			if end == 0 || d[end-1] == '.' {
				return false
			}
			f, err := strconv.ParseFloat(d[:end], 64)
			if err != nil {
				return false
			}
			s.Args[i] = f
			d = d[end:]
		}
		d = space(d)
		if len(d) > 0 && d[0] == ',' {
			d = space(d[1:])
		}
	}
	s.data, s.Cmd, s.N = d, cmd, n
	return true
}

// NumberEnd returns the end of the number at d[i:], i if there is none.
func NumberEnd(d string, i int) int {
	j := i
	if j < len(d) && (d[j] == '+' || d[j] == '-') {
		j++
	}
	dot, digits := false, false
	for ; j < len(d); j++ {
		if c := d[j]; c >= '0' && c <= '9' {
			digits = true
		} else if c == '.' && !dot {
			dot = true
		} else {
			break
		}
	}
	if !digits {
		return i
	}
	if j < len(d) && (d[j] == 'e' || d[j] == 'E') {
		k := j + 1
		if k < len(d) && (d[k] == '+' || d[k] == '-') {
			k++
		}
		if k < len(d) && d[k] >= '0' && d[k] <= '9' {
			for j = k; j < len(d) && d[j] >= '0' && d[j] <= '9'; {
				j++
			}
		}
	}
	return j
}
