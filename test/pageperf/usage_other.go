//go:build !unix

package main

import "time"

// Without getrusage, CPU time and resident memory are not measured.
func cpuTime() time.Duration { return 0 }
func peakRSS() float64       { return 0 }

func rss() float64 { return 0 }
