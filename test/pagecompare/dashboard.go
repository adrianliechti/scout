package main

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/test/internal/stability"
)

//go:embed dashboard.html
var dashboardHTML string

// The dashboard embeds the measurements so it also works from file://.
// Keep response bodies, snapshots, exception messages and scripts out.
type measurement struct {
	Pixels                              float64
	Boxes, Visible, Wraps               int
	Requests, DOM, Exceptions, Elements [2]int
	Scout, Chrome                       *stability.Trace
}

func measured(p pageResult) *measurement {
	if p.Error != "" {
		return nil
	}
	return &measurement{Pixels: p.Pixels * 100, Boxes: p.BoxDiffs, Visible: p.Visible, Wraps: p.Wraps,
		Requests: [2]int{int(p.ScoutMiss), int(p.ChromeMiss)}, DOM: [2]int{p.Mismatched, p.Missing}, Elements: [2]int{p.ScoutElems, p.ChromeElems},
		Exceptions: [2]int{len(p.ScoutErrors), len(p.ChromeErrors)}, Scout: p.ScoutLoad, Chrome: p.ChromeLoad}
}

type recordedPhase struct {
	Name    string `json:"name"`
	Skipped string `json:"skipped"`
	stability.Trace
}

type journey struct {
	URL    string          `json:"url"`
	Shifts []recordedPhase `json:"shifts"`
	Frames string          `json:"frames"`
	Misses int             `json:"misses"`
}

type entry struct {
	Page, Category, Viewport, Name, Mode string
	Before, Current                      *measurement
	Examples                             []diffJSON
	Scroll                               *journey
}

type navigation struct {
	Viewport string
	LateFont bool
	Misses   int
	Phases   []recordedPhase
	Shots    []string
}

type dashboardData struct {
	Base       string
	Rows       []entry
	Navigation []navigation
}

func journeys(path string) (map[string]*journey, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]*journey{}
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var r journey
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		out[r.URL] = &r
	}
	return out, sc.Err()
}

// Keep the frame paths relative to the report, even when the capture
// tool wrote an absolute path on a different machine.
func firstFrames(dir, viewport string, lateFont bool) ([]navigation, error) {
	file, shots := "navigation.jsonl", "frames"
	if lateFont {
		file, shots = "late-font.jsonl", "late-font"
	}
	visits, err := journeys(filepath.Join(dir, viewport, file))
	if err != nil {
		return nil, err
	}
	var out []navigation
	for _, v := range visits {
		n := navigation{Viewport: viewport, LateFont: lateFont, Misses: v.Misses, Phases: v.Shifts}
		if v.Frames != "" {
			name := filepath.Base(v.Frames)
			if !filepath.IsLocal(name) || name == "." {
				return nil, fmt.Errorf("invalid frame directory %q", v.Frames)
			}
			folder := filepath.Join(viewport, shots, name)
			frames, err := os.ReadDir(filepath.Join(dir, folder))
			if err != nil {
				return nil, err
			}
			for _, f := range frames {
				if !f.IsDir() && strings.HasSuffix(f.Name(), ".png") {
					n.Shots = append(n.Shots, filepath.ToSlash(filepath.Join(folder, f.Name())))
				}
			}
		}
		out = append(out, n)
	}
	return out, nil
}

func dashboard(w io.Writer, dir, base string) error {
	var data dashboardData
	if base != "" {
		a, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		b, err := filepath.Abs(base)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(a, b)
		if err != nil {
			return err
		}
		data.Base = filepath.ToSlash(relative)
	}
	for _, mode := range []string{"static", "load", "slow"} {
		file := mode + ".jsonl"
		pages, err := readPages(filepath.Join(dir, file))
		if mode == "slow" && os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		before := map[string]pageResult{}
		if base != "" {
			previous, err := readPages(filepath.Join(base, file))
			if err != nil && !(mode == "slow" && os.IsNotExist(err)) {
				return err
			}
			for _, p := range previous {
				before[p.key()] = p
			}
		}
		scroll := map[string]map[string]*journey{}
		for _, p := range pages {
			if !filepath.IsLocal(p.Viewport) || filepath.Base(p.Viewport) != p.Viewport || strings.ContainsAny(p.Viewport, `*?[]\`) {
				return fmt.Errorf("invalid viewport %q", p.Viewport)
			}
			r := entry{Page: p.Page, Category: p.Category, Viewport: p.Viewport, Name: p.Name, Mode: mode, Current: measured(p)}
			if q, ok := before[p.key()]; ok && q.Snapshot == p.Snapshot {
				r.Before = measured(q)
			}
			// Show the first differences in view, then offscreen ones.
			slices.SortStableFunc(p.Diffs, func(a, b diffJSON) int {
				if a.Visible == b.Visible {
					return 0
				}
				if a.Visible {
					return -1
				}
				return 1
			})
			r.Examples = p.Diffs[:min(4, len(p.Diffs))]
			if mode == "load" {
				if _, ok := scroll[p.Viewport]; !ok {
					wd := filepath.Join(dir, p.Viewport)
					scroll[p.Viewport], err = journeys(filepath.Join(wd, "scroll.jsonl"))
					if err != nil {
						return err
					}
					for _, late := range []bool{false, true} {
						nav, err := firstFrames(dir, p.Viewport, late)
						if err != nil {
							return err
						}
						data.Navigation = append(data.Navigation, nav...)
					}
				}
				r.Scroll = scroll[p.Viewport][p.Page]
			}
			data.Rows = append(data.Rows, r)
		}
	}
	t, err := template.New("dashboard").Parse(dashboardHTML)
	if err != nil {
		return err
	}
	return t.Execute(w, data)
}
