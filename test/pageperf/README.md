# Page performance

`pageperf` measures what a page costs scout as the desktop app runs it: the
time to its first frame, `DOMContentLoaded` and `load`, how long frames take
while it scrolls, and the CPU time and memory of all that. Pages load from
recorded responses, so that two builds can be compared on the same content.

```sh
# record the responses of a page, once
go run ./test/pageperf -record -n 1 -dir /tmp/rec https://www.bbc.com/news

# measure, and keep the results
go run ./test/pageperf -dir /tmp/rec -json before.json https://www.bbc.com/news

# measure again after a change, and compare
go run ./test/pageperf -dir /tmp/rec -base before.json https://www.bbc.com/news
```

`-list FILE` takes the pages from a file, one per line. Each run is a process
of its own (its memory is the page's alone) and the medians of `-n` runs
count.

| Column | |
|---|---|
| `frame`, `dcl`, `load` | ms from the navigation to the first frame with content, and the two events |
| `cpu` | CPU ms until the page settled (`-settle` after its load event) |
| `scr50`, `scrmax` | ms a scroll step waited for its frame: median and worst (5 s: none came) |
| `scrcpu` | CPU ms of the scrolling (`-scroll` steps) |
| `at rest` | with `-idle`, a line of its own: the CPU the settled page takes, in percent of a core |
| `resize` | with `-resize`, a line of its own: ms till the frame of each size, and the CPU ms of all |
| `alloc`, `live` | MB allocated in all, and live after a collection |
| `rss`, `rest` | MB the process had resident at most, and has once the page rests (Linux) |
| `gcs` | garbage collections |
| `miss` | requests the recording has no answer for: they fail |

A page still behaves differently from run to run: `Math.random` has a fixed
seed (`-seed`), but the time does not, and scripts request what no recording
has. Compare runs with a similar `miss` count, more than one of each, and on a
machine that does nothing else.

Documents, scripts, workers and prefetches use the full request URL,
including the query string. A fragment such as `#theme=dark` stays on the
document and shares the same recorded response as `#theme=light`.
Record again if an older recording lacks those responses.
Other resources can still use a fallback for changing timestamps.

`-cpuprofile`, `-memprofile` and `-heapprofile` write profiles of one page
for `go tool pprof`.

A recording holds the responses as sites sent them, cookies included: keep it
out of the repository.

## Loading stability

Use the same recorded responses for each build. Record the reload and any
history visits you want to replay. A script may change the current URL and
the reload then needs a different document. The following example works
with either viewport of the [layout comparison](../pagecompare/README.md#compare-layout-and-loading-across-builds).

```sh
dir="$work/corpus/1280x850/rec"
article=$(awk '/^https:\/\/www\.blick\.ch\// {print $1; exit}' test/pagecompare/layout.txt)
go run ./test/pageperf -systemfonts -w 1280 -h 850 -dir "$dir" -n 1 \
    -scroll 3 -settle 600ms -reload -via https://www.blick.ch/ \
    -watch 'header,main,h1,h2,article p,h1 ~ *' -frames "$work/frames" \
    -delay 25ms -style-delay 30ms -font-delay 40ms -image-delay 125ms \
    -json "$work/trace.jsonl" "$article"
```

- `-shifts` tracks a sample of visible landmarks, text, media and controls
  in the main document on consecutive animation frames. `-watch` supplies
  a CSS selector instead. A movement or resize must exceed 2 CSS pixels on
  either axis. Scrolling starts a new pair of samples. A stage with no
  comparable pair reports insufficient samples. A page with no scroll
  movement reports that it skipped that stage.
- `-reload` keeps a memory cache in the tab. `-via URL` then navigates
  to another document, back and forward. Both flags enable sampling.
  Each navigation waits for the new loader's load event and the settle
  period. A timeout, failed navigation or HTTP error fails that run.
- `-delay` and the three resource-specific delays add together on replay.
  They apply per response. A cache hit incurs no artificial network delay.
- `-frames DIR` saves up to 24 composited frames from the initial load,
  starting with the first content. The saved images have a 128 MiB budget.
  By default the frames are consecutive. Add `-frame-interval 100ms` to
  spread them out when testing delayed resources. All compositor patches
  still apply between samples. If there is space, the final update is
  saved even if it arrives sooner. Each run gets a directory.
  The filenames show elapsed milliseconds. PNG encoding happens outside
  the timed load. The frame strip can reveal an early paint that the
  animation-frame sampler missed.
- The JSON `shifts` array includes the phase, frames, paired samples, counts
  of moving or resizing frames and the largest change with the element,
  time and rectangles. The rectangle order is x, y, width and height.
  `move` and `resize` compare consecutive frames. `displacement` compares
  an element with its first visible position, so small steps can add up.
  It resets when the element leaves view or the viewport scrolls. With
  several runs the summary uses the run with the median peak movement for
  each phase. Use `-n 1` to pair each trace with its own frames.

These measurements include animations, and they only see tracked elements.
They do not compute a CLS score. Sampling and capturing frames add work.
Leave those flags off for an ordinary performance benchmark.
