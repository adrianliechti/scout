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

Requests for documents, scripts, workers and prefetches use the complete URL, including
the query string. Record again if an older recording lacks those responses.
Other resources can still use a fallback for changing timestamps.

`-cpuprofile`, `-memprofile` and `-heapprofile` write profiles of one page
for `go tool pprof`.

A recording holds the responses as sites sent them, cookies included: keep it
out of the repository.
