package waittest

import (
	"testing"
	"testing/synctest"
	"time"
)

// Compile-time check that the guard takes a *testing.T.
var _ Deadliner = (*testing.T)(nil)

// noDeadline is a Deadliner whose test has no timeout.
type noDeadline struct{}

func (noDeadline) Deadline() (time.Time, bool) { return time.Time{}, false }

func TestHangGuardNoDeadlineNeverFires(t *testing.T) {
	t.Parallel()
	ch, stop := Guard(noDeadline{})
	defer stop()
	if ch != nil {
		t.Fatal("Guard gave a channel for a test with no deadline; a nil channel never receives")
	}
}

func TestHangGuardSharesRemainingTime(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_000_000, 0)
	tests := []struct {
		name     string
		deadline time.Time
		want     time.Duration
	}{
		{"far deadline fires reserve before it", now.Add(time.Hour), time.Hour - GuardReserve},
		{"full reserve fits", now.Add(2 * GuardReserve), GuardReserve},
		{"inside reserve", now.Add(10 * time.Second), 5 * time.Second},
		{"exact reserve", now.Add(GuardReserve), GuardReserve / 2},
		{"deadline now", now, 0},
		{"deadline already past fires at once", now.Add(-time.Minute), 0},
	}
	for _, tc := range tests {
		if got := guardDelay(tc.deadline, now); got != tc.want {
			t.Errorf("%s: guardDelay = %v, want %v", tc.name, got, tc.want)
		}
	}
}

type lateDeadline struct{ at time.Time }

func (d lateDeadline) Deadline() (time.Time, bool) { return d.at, true }

// A new host probe can start after earlier tests spent most of the package
// budget. Give its reply a chance, while leaving room to report a real hang.
func TestHangGuardLateProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		end := lateDeadline{time.Now().Add(GuardReserve / 3)}
		guard, stop := Guard(end)
		defer stop()
		reply := time.After(time.Second)
		select {
		case <-guard:
			t.Fatal("guard reported a stalled host before the healthy reply")
		case <-reply:
		}
		<-guard
		if !time.Now().Before(end.at) {
			t.Fatal("hung probe left no time for diagnostics")
		}
	})
}
