package waittest

import (
	"testing"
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

func TestHangGuardDelayIsReserveBeforeDeadline(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_000_000, 0)
	tests := []struct {
		name     string
		deadline time.Time
		want     time.Duration
	}{
		{"far deadline fires reserve before it", now.Add(time.Hour), time.Hour - GuardReserve},
		{"deadline inside the reserve fires at once", now.Add(10 * time.Second), 0},
		{"deadline just at the reserve fires at once", now.Add(GuardReserve), 0},
		{"deadline already past fires at once", now.Add(-time.Minute), 0},
	}
	for _, tc := range tests {
		if got := guardDelay(tc.deadline, now); got != tc.want {
			t.Errorf("%s: guardDelay = %v, want %v", tc.name, got, tc.want)
		}
	}
}
