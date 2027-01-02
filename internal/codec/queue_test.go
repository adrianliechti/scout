package codec

import (
	"slices"
	"testing"
)

func TestQueueClose(t *testing.T) {
	var q Queue
	var got []int
	started, finish, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	q.Do(func() { got = append(got, 1) })
	q.Do(func() {
		close(started)
		<-finish
		got = append(got, 2)
	})
	<-started
	q.Do(func() { got = append(got, 3) })
	q.Close(func() {
		got = append(got, 4)
		close(done)
	})
	q.Close(func() { t.Error("closed twice") })
	q.Do(func() { t.Error("ran after close") })
	close(finish)
	<-done
	if !slices.Equal(got, []int{1, 2, 4}) {
		t.Errorf("calls = %v", got)
	}
}
