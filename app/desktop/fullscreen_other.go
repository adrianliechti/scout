//go:build !darwin && !windows

package main

func enterWindowFullscreen(window string) func() { return func() {} }
