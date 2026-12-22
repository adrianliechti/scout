//go:build !darwin && !windows

package main

// (Scout has no window on other systems.)

func systemMemory() int64       { return 0 }
func platformVersion() string   { return "" }
func systemLanguages() []string { return nil }
