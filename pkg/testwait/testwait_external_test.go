package testwait_test

import (
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// A package other than testwait waits in a bubble through the exported API alone: a timer of an
// hour fires at once in virtual time.
func TestBubbleFromOutside(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		start := time.Now()
		<-time.After(time.Hour)
		if got := time.Since(start); got != time.Hour {
			t.Errorf("an hour's timer took %v of virtual time", got)
		}
	})
}
