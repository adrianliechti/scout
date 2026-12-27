package engine

import (
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// loadPage never runs out of tasks, each of which takes a while, and changes
// a large layout: from its tasks, or from an animation frame.
const loadPage = `<!doctype html><style>
.row { display: flex }
.cell { width: 60px; padding: 2px; border: 1px solid #ccc; overflow: hidden }
</style><title>load</title><div id=count>0</div><div id=table></div><script>
const rows = %d, task = %d, frames = %t
let html = ""
for (let i = 0; i < rows; i++) {
	html += "<div class=row>"
	for (let j = 0; j < 12; j++) html += "<div class=cell>cell " + i + " " + j + "</div>"
	html += "</div>"
}
table.innerHTML = html
let ran = 0, drawn = 0
const change = n => { count.textContent = n; table.style.width = 900 + n %% 7 + "px" }
const queue = new MessageChannel
queue.port1.onmessage = () => {
	for (const end = performance.now() + task; performance.now() < end;);
	ran++
	if (!frames) change(ran)
	queue.port2.postMessage(0)
}
const frame = () => { change(++drawn); requestAnimationFrame(frame) }
function start() {
	for (let i = 0; i < 4; i++) queue.port2.postMessage(0)
	if (frames) requestAnimationFrame(frame)
}
</script>`

// BenchmarkFramesUnderLoad reports how far apart the frames are that the
// window gets of a page that always has tasks queued, and how much of the
// time its tasks have.
func BenchmarkFramesUnderLoad(b *testing.B) {
	for _, bc := range []struct {
		rows, task int
		frames     bool
	}{{300, 5, true}, {1500, 5, true}, {1500, 20, true}, {1500, 5, false}, {1500, 20, false}} {
		b.Run(fmt.Sprintf("rows=%d/task=%dms/raf=%t", bc.rows, bc.task, bc.frames), func(b *testing.B) {
			br := browser.New(browser.Options{})
			defer br.Close()
			v := newTestView()
			tab := NewTab(br, v, browser.Window{}, 1440, 900, 1, false, dataURL(fmt.Sprintf(loadPage, bc.rows, bc.task, bc.frames)))
			defer tab.Close()
			for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				v.mu.Lock()
				ready := v.loc.Title == "load" && !v.loc.Loading
				v.mu.Unlock()
				if ready {
					break
				}
				if time.Now().After(end) {
					b.Fatal("the page did not load")
				}
			}
			eval := func(src string) (out float64) {
				_ = tab.page.Do(func(c *browser.Context) {
					if v, err := c.Evaluate(src); err == nil {
						out, _ = strconv.ParseFloat(v.String(), 64)
					}
				})
				return out
			}
			eval("start()")
			time.Sleep(200 * time.Millisecond)
			var gaps []time.Duration
			var last time.Time
			before, start := eval("ran"), time.Now()
			seen := 0
			v.mu.Lock()
			seen = len(v.frames)
			v.mu.Unlock()
			b.ResetTimer()
			for len(gaps) < b.N {
				<-v.ch
				now := time.Now()
				v.mu.Lock()
				n := len(v.frames)
				v.mu.Unlock()
				if n == seen {
					continue // (the location changed)
				}
				seen = n
				if !last.IsZero() {
					gaps = append(gaps, now.Sub(last))
				}
				last = now
			}
			b.StopTimer()
			took := time.Since(start)
			ran := eval("ran") - before
			slices.Sort(gaps)
			ms := func(f float64) float64 {
				return float64(gaps[int(f*float64(len(gaps)-1))]) / float64(time.Millisecond)
			}
			b.ReportMetric(ms(.5), "p50-ms")
			b.ReportMetric(ms(.95), "p95-ms")
			b.ReportMetric(ms(1), "max-ms")
			b.ReportMetric(100*ran*float64(bc.task)/float64(took/time.Millisecond), "%tasks")
			b.ReportMetric(0, "ns/op")
		})
	}
}
