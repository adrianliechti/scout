package parallel

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWorkerPanic(t *testing.T) {
	var finished atomic.Int32
	defer func() {
		if v := recover(); !strings.Contains(fmt.Sprint(v), "failed job") {
			t.Errorf("caller recovered %v", v)
		}
		if n := finished.Load(); n != 4 {
			t.Errorf("%d workers finished before returning to the caller", n)
		}
	}()
	Run(4, func() {
		defer finished.Add(1)
		panic("failed job")
	})
}
