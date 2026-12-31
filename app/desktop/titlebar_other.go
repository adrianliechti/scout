//go:build !darwin

package main

// windowCreated needs no native setup outside macOS.
func windowCreated(uintptr) {}
