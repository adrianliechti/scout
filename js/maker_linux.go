package js

import (
	"syscall"
	"time"
)

// sleep is time.Sleep, which takes a millisecond at least if nothing else is
// going on.
func sleep(d time.Duration) {
	ts := syscall.NsecToTimespec(int64(d))
	_ = syscall.Nanosleep(&ts, nil) // (it may well be shorter)
}
