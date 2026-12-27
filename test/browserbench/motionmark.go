package main

import (
	"encoding/json/v2"
	"fmt"
	"strings"
)

const motionMark = "MotionMark1.3.2"

func listMotionMark(o options) ([]string, error) {
	p, closePage := page(o, address(motionMark, o, nil))
	defer closePage()
	s, err := wait(p, o.timeout, `Suites.flatMap(s => s.tests.map(t => t.name)).join()`)
	return strings.Split(s, ","), err
}

func runMotionMark(o options, test string) result {
	tests := []string{test}
	if o.together {
		tests = strings.Split(test, ", ")
	}
	names, err := json.Marshal(tests)
	if err != nil {
		return result{Name: test, Error: err.Error()}
	}
	start := fmt.Sprintf(`(() => {
		try {
			const names = %s;
			for (const name of names)
				if (!Suites.some(s => s.tests.some(t => t.name === name)))
					throw new Error("unknown MotionMark test: " + name);
			for (const suite of Suites)
				suite.tests = suite.tests.filter(t => names.includes(t.name));
			benchmarkRunnerClient.iterationCount = %d;
			const interval = new URLSearchParams(location.search).get("test-interval");
			if (interval !== null) {
				if (!Number.isFinite(+interval) || +interval <= 0)
					throw new Error("test-interval must be a positive number of seconds");
				benchmarkController.benchmarkDefaultParameters["test-interval"] = +interval;
			}
			void benchmarkController.startBenchmark().catch(e => { globalThis.failed = String(e?.stack ?? e) });
		} catch (e) {
			globalThis.failed = String(e?.stack ?? e);
		}
	})()`, names, max(1, o.iterations))
	return run(o, test, address(motionMark, o, nil),
		`typeof BenchmarkRunner === "function" && benchmarkController._startButton && !benchmarkController._startButton.disabled ? "yes" : ""`,
		start,
		`globalThis.failed ? JSON.stringify({error: globalThis.failed}) :
		document.querySelector("#results.selected") ? (d => {
			const parts = [
				{name: "low", value: d.scoreLowerBound}, {name: "high", value: d.scoreUpperBound},
				{name: "fps", value: d.options["frame-rate"]}
			];
			const runs = d.results;
			for (const [suite, tests] of Object.entries(runs[0].testsResults))
				if (Object.keys(tests).length > 1)
					for (const name of Object.keys(tests)) {
						const sum = runs.reduce((s, it) => s + it.testsResults[suite][name].score, 0);
						parts.push({name, value: sum / runs.length});
					}
			return JSON.stringify({score: d.score, parts});
		})(benchmarkRunnerClient.results) : ""`)
}
