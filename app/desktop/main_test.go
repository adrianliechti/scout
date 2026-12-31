package main

import (
	"os"
	"testing"
)

// runTests is replaced by the tests with a native window (live_darwin_test.go).
var runTests = (*testing.M).Run

// The tests keep off the user's profile and HTTP cache: the windows they
// open get a profile of their own, which goes with the test run.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "scout-profile-")
	if err != nil {
		panic(err)
	}
	os.Setenv("SCOUT_PROFILE", dir)
	os.Setenv("SCOUT_CACHE", "off")
	code := runTests(m)
	os.RemoveAll(dir)
	os.Exit(code)
}
