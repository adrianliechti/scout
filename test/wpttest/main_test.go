package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLoadManifestBrowserPages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "MANIFEST.json")
	const manifest = `{"version":9,"items":{
      "testharness":{"x":{"a.any.js":["hash",
        ["x/a.any.html", {"timeout":"long","testdriver":true}],
        ["x/a.any.js", {"jsshell":true}],
        ["x/a.any.shadowrealm.html",{}],
        ["x/a.any.html?wpt_flags=websocket-h3",{}]]}},
      "test262":{"third_party":{"foo.js":["hash",["third_party/foo.test262.html",{}]]}},
      "manual":{"manual.html":["hash",[null,{}]]}
    }}`
	if err := os.WriteFile(path, []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	want := []testCase{{path: "x/a.any.js", url: "/x/a.any.html", long: true, testdrive: true}}
	for _, all := range []bool{false, true} {
		if all {
			want = append([]testCase{{path: "third_party/foo.js", url: "/third_party/foo.test262.html"}}, want...)
		}
		got, err := loadManifest(path, all, false)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("includeTest262=%v got %+v, want %+v", all, got, want)
		}
	}
}

func TestWPTHost(t *testing.T) {
	const host = "web-platform.test"
	for _, h := range []string{host, "www." + host, "www1.not-" + host, "localhost", "127.0.0.1"} {
		if !isWPTHost(h, host) {
			t.Errorf("%s should resolve locally", h)
		}
	}
	for _, h := range []string{"nonexistent." + host, "www.nonexistent.not-" + host, "other-" + host, host + ".example.org"} {
		if isWPTHost(h, host) {
			t.Errorf("%s should fail to resolve", h)
		}
	}
}
