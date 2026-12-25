package main

import "testing"

func TestFrontmatterLineEndings(t *testing.T) {
	for _, eol := range []string{"\n", "\r", "\r\n"} {
		m := parseMeta("/*---" + eol + "includes: [a.js]" + eol + "flags: [onlyStrict]" + eol + "---*/")
		if len(m.includes) != 1 || m.includes[0] != "a.js" || !m.flags["onlyStrict"] {
			t.Fatalf("line ending %q: %+v", eol, m)
		}
	}
}

func TestFileTotals(t *testing.T) {
	files := [][]Result{
		{{Mode: "sloppy", Status: "pass"}, {Mode: "strict", Status: "pass"}},
		{{Mode: "module", Status: "pass"}},
		{{Mode: "sloppy", Status: "fail"}, {Mode: "strict", Status: "pass"}},
		{{Mode: "sloppy", Status: "pass"}, {Mode: "strict", Status: "fail"}},
		{{Status: "skip"}},
		{{Status: "skip"}, {Status: "pass"}},
		{{Status: "crash"}},
		{{Status: "timeout"}},
		{{Status: "skip"}, {Status: "error"}},
		nil,
	}
	pass, fail, skip := fileTotals(files)
	if pass != 2 || fail != 6 || skip != 2 {
		t.Errorf("got %d passes, %d failures, %d skips", pass, fail, skip)
	}
}

func TestPassRate(t *testing.T) {
	for _, tc := range []struct {
		pass, total int
		want        string
	}{
		{0, 0, "n/a"}, {0, 1, "0%"}, {1, 1, "100%"}, {2, 3, "66.667%"}, {98919, 98927, "99.992%"},
		{999999, 1000000, ">99.999%"}, {1, 1000000, "<0.001%"},
	} {
		if got := passRate(tc.pass, tc.total); got != tc.want {
			t.Errorf("passRate(%d, %d) = %s, want %s", tc.pass, tc.total, got, tc.want)
		}
	}
}
