//go:build !linux

package js

import "time"

func sleep(d time.Duration) { time.Sleep(d) }
