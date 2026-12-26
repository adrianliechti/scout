# Browser benchmarks

`browserbench` runs [Speedometer 3.1](https://browserbench.org/Speedometer3.1/),
[JetStream 3](https://browserbench.org/JetStream3.0/) and
[MotionMark 1.3.2](https://browserbench.org/MotionMark1.3.2/) in scout as the
desktop app runs pages, and compares two builds. The benchmarks come from a
local copy, so that runs measure the browser and not the network.

```sh
# copy the benchmarks, once: what a run needs is fetched and kept
go run ./test/browserbench -dir /tmp/bench -record -iterations 1 speedometer
go run ./test/browserbench -dir /tmp/bench -record -iterations 1 -params worstCaseCount=1 jetstream
go run ./test/browserbench -dir /tmp/bench -record -params test-interval=6 motionmark

# measure, and keep the results
go build -o /tmp/before ./test/browserbench
/tmp/before -dir /tmp/bench -json before.json speedometer

# measure again after a change, and compare
go run ./test/browserbench -dir /tmp/bench -base before.json speedometer

# one test, with profiles for go tool pprof
/tmp/before -dir /tmp/bench -cpuprofile cpu.out jetstream richards
/tmp/before -dir /tmp/bench -cpuprofile arcs.cpu -memprofile arcs.mem motionmark "Canvas Arcs"
go tool pprof -top arcs.cpu
go tool pprof -top -sample_index=alloc_objects arcs.mem
go tool pprof -top -sample_index=alloc_space arcs.mem

# run two scenes on the same page at a high device scale
/tmp/before -dir /tmp/bench -width 1920 -height 1080 -scale 2 -together motionmark Multiply "Canvas Arcs"
```

Without names after the benchmark, all its tests run. Each runs in a process
of its own, `-n` times (the median counts), and the last line has the
geometric mean, which is how the benchmarks make their score. The benchmark
pages run their tests sequentially in a shared process.

`-iterations` is for a quick look. JetStream scores the first iteration, the
worst ones and the average, so that fewer iterations give a lower score:
compare runs with the same number. (JetStream wants more iterations than
`worstCaseCount`, 4 by default.) `-j` runs several tests at once, `-params`
adds to the page's address, and `-v` prints what the page logs.

The default viewport is 1440 × 900 CSS pixels at device scale 1. Set
`-width`, `-height` and `-scale` to match the window being investigated.
MotionMark picks its stage size from media queries. Doubling the device
scale alone quadruples the number of pixels to paint. Report the geometry
and the measured target frame rate when comparing scores. The headless
view measures the desktop engine through rasterization and compositing.
It omits native display submission.

For MotionMark, `-together` runs the selected scenes in benchmark order
on the same page. The score comes from that page and the parts include
the per-scene scores. Use `-together -timeout 10m motionmark` for the full
suite. For a quick smoke test, `-params test-interval=6` shortens each
scene from 30 seconds.

Measure scores with profiling off and the machine idle. MotionMark adjusts
the workload to the speed of the browser, so profiles of two builds can
cover different amounts of work. To compare time and allocations for the
same number of shapes or pixels, run the fixed-size benchmarks as well.

```sh
go test ./browser -run '^$' -bench '^BenchmarkCanvasAnimation$' -benchmem -count 3
go test ./paint -run '^$' -bench '^BenchmarkSVGGradientPaths$' -benchmem -count 3
go test ./paint -run '^$' -bench '^BenchmarkScaleBilinear$/2x' -benchmem -count 3
```
