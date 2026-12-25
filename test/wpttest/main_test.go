package main

import "testing"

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
