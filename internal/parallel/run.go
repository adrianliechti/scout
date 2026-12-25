// Package parallel runs a bounded group of workers on a shared job.
package parallel

import (
	"fmt"
	"runtime/debug"
	"sync"
)

// Run calls work on n workers, including the caller. If a worker panics,
// let the owner of the job handle it, once nobody else can be using the
// job's buffers any more.
func Run(n int, work func()) {
	if n <= 1 {
		work()
		return
	}
	var wg sync.WaitGroup
	var once sync.Once
	var failure error
	run := func() {
		defer func() {
			if v := recover(); v != nil {
				once.Do(func() { failure = fmt.Errorf("worker panic: %v\n%s", v, debug.Stack()) })
			}
		}()
		work()
	}
	for range n - 1 {
		wg.Go(run)
	}
	run()
	wg.Wait()
	if failure != nil {
		panic(failure)
	}
}
