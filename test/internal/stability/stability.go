// Package stability samples the geometry of visible page elements across
// animation frames. It measures movement in CSS pixels, not a CLS score.
package stability

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/adrianliechti/scout/browser"
)

//go:embed sample.js
var sample string

func Init(selector string) string {
	b, _ := json.Marshal(selector)
	return sample + "(" + string(b) + ")"
}

type Change struct {
	Pixels float64    `json:"px"`
	At     float64    `json:"at"`
	Node   string     `json:"node"`
	From   [4]float64 `json:"from"`
	To     [4]float64 `json:"to"`
}

type Trace struct {
	Pairs        int     `json:"pairs"`
	Frames       int     `json:"frames"`
	Seen         int     `json:"seen"`
	Moves        int     `json:"moves"`
	Resizes      int     `json:"resizes"`
	Move         Change  `json:"move"`
	Resize       Change  `json:"resize"`
	Displacement *Change `json:"displacement,omitempty"`
}

func (t Trace) String() string {
	if t.Pairs == 0 {
		return "insufficient samples"
	}
	if t.Moves == 0 && t.Resizes == 0 && (t.Displacement == nil || t.Displacement.Pixels == 0) {
		return fmt.Sprintf("stable (%d frames)", t.Frames)
	}
	change := func(c Change) string {
		if c.Node == "" {
			return "0px"
		}
		return fmt.Sprintf("%.1fpx %s", c.Pixels, c.Node)
	}
	move := change(t.Move)
	if t.Displacement != nil && t.Displacement.Pixels > t.Move.Pixels {
		move += ", displaced " + change(*t.Displacement) + " from start"
	}
	return fmt.Sprintf("moved %s, resized %s (%d frames)", move, change(t.Resize), t.Frames)
}

// Read collects a summary of the samples and optionally starts a new interval.
func Read(eval func(string) (string, error), keep bool) (*Trace, error) {
	s, err := eval(fmt.Sprintf("window.__scoutLayoutSamples(%t)", keep))
	if err != nil {
		return nil, err
	}
	var t Trace
	if err := json.Unmarshal([]byte(s), &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func Collect(p *browser.Page, keep bool) (*Trace, error) {
	return Read(func(expr string) (string, error) {
		var s string
		var runErr error
		err := p.Do(func(c *browser.Context) {
			if c == nil {
				runErr = fmt.Errorf("no document")
				return
			}
			v, e := c.Evaluate(expr)
			runErr = e
			if e == nil {
				s = v.String()
			}
		})
		if err != nil {
			return "", err
		}
		return s, runErr
	}, keep)
}
