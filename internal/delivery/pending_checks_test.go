package delivery

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestPendingChecksSettled(t *testing.T) {
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	s := &state{Design: &v1.Design{}}
	for _, outcome := range []string{ranHere, joinedRun, reusedRun} {
		a := &v1.CommandAttempt{
			Execution: outcome, Ended: 1, Schedule: &v1.Schedule{Reuse: true},
			Placement: &v1.ProcessPlacement{Outcome: outcome, Host: "local", Cleaned: outcome == ranHere},
		}
		if err := os.MkdirAll(c.spool(a), dirMode); err != nil {
			t.Fatal(err)
		}
		if err := persist(filepath.Join(c.spool(a), orderFile), &order{}); err != nil {
			t.Fatal(err)
		}
		s.Attempts = append(s.Attempts, a)
	}
	ctx := t.Context()
	allocs := testing.AllocsPerRun(10, func() {
		if c.pendingChecks(s) {
			t.Fatal("settled attempts pending")
		}
		if err := c.advance(ctx, s); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Errorf("rechecking settled attempts allocated %.0f times", allocs)
	}
}

// A replacement may itself join or reuse another run. Neither outcome
// releases the request from paying for the earlier run if it started.
func TestPendingChecksEarlierLaunch(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{joinedRun, reusedRun} {
		c := New(nil, nil, t.TempDir(), "local", nil, nil)
		a := &v1.CommandAttempt{
			Execution: "next", Ended: 1, Schedule: &v1.Schedule{Reuse: true},
			Placement: &v1.ProcessPlacement{Outcome: outcome, Host: "local", Original: "other"},
		}
		s := &state{Design: &v1.Design{Attempts: []*v1.CommandAttempt{a}}}
		for _, dir := range []string{c.spool(a), c.flightDir("old"), c.flightDir("other")} {
			if err := os.MkdirAll(dir, dirMode); err != nil {
				t.Fatal(err)
			}
		}
		if err := persist(filepath.Join(c.spool(a), orderFile), &order{Unconfirmed: []string{"old"}}); err != nil {
			t.Fatal(err)
		}
		other := &flight{
			Bearer:      "another/other",
			Closed:      true,
			Cleaned:     true,
			Reservation: fleet.Reservation{LaunchedAt: c.now(), Host: "local"},
		}
		if err := persist(filepath.Join(c.flightDir("other"), flightFile), other); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(c.flightDir("old"), flightFile)
		old := &flight{Closed: true}
		if err := persist(path, old); err != nil {
			t.Fatal(err)
		}
		if c.pendingChecks(s) {
			t.Fatal("waiting for a lost host", outcome)
		}
		old.Launch = "late"
		old.Reservation = fleet.Reservation{CostMicros: 13}
		if err := persist(path, old); err != nil {
			t.Fatal(err)
		}
		if !c.pendingChecks(s) || a.Placement.Launches != 0 {
			t.Fatal("missed or mutated late charge", a)
		}
		c.showFlight(a)
		if c.pendingChecks(s) || a.Placement.Launches != 1 || a.Placement.CostMicros != 13 {
			t.Fatal(a)
		}
	}
}
