package cron_test

import (
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/joshsymonds/orrery/internal/cron"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// TestNextCrossesClockChanges checks that Next returns across the hour a zone skips, midnight included, and finds the
// matches after it. A wall-clock step into the skipped hour once came back to where it began and never ended.
func TestNextCrossesClockChanges(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, zone, expr, after, want string }{
		{"later the same day", "America/New_York", "0 9 * * *", "2027-03-13T20:00:00-05:00", "2027-03-14T09:00:00-04:00"},
		{"inside the skipped hour", "America/New_York", "30 2 * * *", "2027-03-13T20:00:00-05:00", "2027-03-15T02:30:00-04:00"},
		{"skipped midnight", "America/Havana", "0 9 * * *", "2027-03-13T20:00:00-05:00", "2027-03-14T09:00:00-04:00"},
		{"skipped half hour", "Australia/Lord_Howe", "45 2 * * *", "2027-10-02T20:00:00+10:30", "2027-10-03T02:45:00+11:00"},
		{"first repeated hour", "America/New_York", "30 1 * * *", "2027-11-06T20:00:00-04:00", "2027-11-07T01:30:00-04:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			after, err := time.Parse(time.RFC3339, tc.after)
			if err != nil {
				t.Fatal(err)
			}
			sched, err := cron.Parse(tc.expr)
			if err != nil {
				t.Fatal(err)
			}
			found := make(chan time.Time, 1)
			go func() { found <- sched.Next(after.In(loc)) }()
			guard, stop := waittest.Guard(t)
			defer stop()
			select {
			case got := <-found:
				if got.Format(time.RFC3339) != tc.want {
					t.Errorf("Next = %s, want %s", got.Format(time.RFC3339), tc.want)
				}
			case <-guard:
				t.Fatal("Next did not return")
			}
		})
	}
}
