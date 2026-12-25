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
