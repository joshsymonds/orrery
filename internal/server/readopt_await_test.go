package server

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestReadoptAwaitsLateHolderSummary checks that a session whose row records its wait for its holder's answer lists that wait as its
// summary, in whatever state it is, with the time the wait began, and that once the wait is cleared it lists its reply again.
func TestReadoptAwaitsLateHolderSummary(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)
	waiting := store.HeadlessRow{
		State: "working", Reason: enginehost.AwaitingHolderReason(since), Reply: "the reply before",
	}
	if got, want := headlessSummary(waiting), "awaiting its holder's answer since 2026-12-07T09:30:00Z"; got != want {
		t.Fatalf("summary of a session that waits = %q, want %q", got, want)
	}
	cleared := store.HeadlessRow{State: "working", Reply: "the reply before"}
	if got := headlessSummary(cleared); got != "the reply before" {
		t.Fatalf("summary once the wait is cleared = %q, want the reply", got)
	}
}
