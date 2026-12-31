package remote

import (
	"testing"
	"time"
)

func TestABorrowedLineEndsWhenIdle(t *testing.T) {
	t.Parallel()
	b := &borrowed{}
	b.hold(1)
	if b.idle(0) {
		t.Error("a line with a request on it is idle")
	}
	b.hold(-1)
	if !b.idle(0) || b.idle(time.Minute) {
		t.Error("idle counts from the last answer")
	}
}
