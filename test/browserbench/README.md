# Browser benchmarks

`browserbench` runs [Speedometer 3.1](https://browserbench.org/Speedometer3.1/)
and [JetStream 3](https://browserbench.org/JetStream3.0/) in scout as the
desktop app runs pages, and compares two builds. The benchmarks come from a
local copy, so that runs measure the browser and not the network.

```sh
# copy the benchmarks, once: what a run needs is fetched and kept
go run ./test/browserbench -dir /tmp/bench -record -iterations 1 speedometer
go run ./test/browserbench -dir /tmp/bench -record -iterations 1 -params worstCaseCount=1 jetstream

# measure, and keep the results
go build -o /tmp/before ./test/browserbench
/tmp/before -dir /tmp/bench -json before.json speedometer

# measure again after a change, and compare
go run ./test/browserbench -dir /tmp/bench -base before.json speedometer

# one test, with a profile for go tool pprof
/tmp/before -dir /tmp/bench -cpuprofile cpu.out jetstream richards
```

Without names after the benchmark, all its tests run. Each runs in a process
of its own, `-n` times (the median counts), and the last line has the
geometric mean, which is how both benchmarks make their score. It is close to
what the page shows but not the same: there one test after another runs in
one process.

`-iterations` is for a quick look. JetStream scores the first iteration, the
worst ones and the average, so that fewer iterations give a lower score:
compare runs with the same number. (JetStream wants more iterations than
`worstCaseCount`, 4 by default.) `-j` runs several tests at once, `-params`
adds to the page's address, and `-v` prints what the page logs.

A run on a computer that does something else is worth little.
