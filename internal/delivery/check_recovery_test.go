package delivery

import (
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestRecoveryAmendInterrupted(t *testing.T) {
	f := newCheckFixture(t, "exit 0", nil)
	s := f.state(t)
	// Stopped controller left a started check. The owner has since amended the agreement.
	s.Candidates[0].RunningCheck = "check/fixed/0"
	s.History = append(s.History, &v1.HistoryEntry{Cause: checkStarted, Detail: "check/fixed/0", Generation: 1})
	command := s.agreement().Checks[0]
	s.Generation = 2
	s.Execution = paused
	s.Agreements = append(
		s.Agreements,
		&v1.AgreeRequest{
			DesignId:           s.id,
			Repository:         s.agreement().Repository,
			Base:               s.agreement().Base,
			ExpectedGeneration: 1,
		},
	)
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	s = f.state(t)
	if err := f.stopWork(t.Context(), s, "check/fixed/0"); err != nil {
		t.Fatal(err)
	}
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	f.settle(t)
	f.settle(t)
	f.wantRuns(t, 0)
	o := f.outcome(t)
	if o.Generation != 1 || len(o.Argv) != 3 || o.Argv[2] != command || o.GetExitCode() >= 0 {
		t.Fatal("incorrect interrupted outcome", o)
	}
}

// Reproduce the pre-upgrade snapshot shape at the persistence boundary.
func TestLegacyCheckUpgrade(t *testing.T) {
	for _, variant := range []string{"pending", "running"} {
		t.Run(variant, func(t *testing.T) {
			f := newCheckFixture(t, "exit 1", nil)
			f.settle(t)
			s := f.state(t)
			first := s.Candidates[0].Checks[0]
			s.Attempts = nil
			s.Candidates[0].RetryCheck = first
			if variant == "running" {
				s.Candidates[0].RunningCheck = first + "/retry"
			}
			if err := f.save(t.Context(), s); err != nil {
				t.Fatal(err)
			}
			f.settle(t)
			f.settle(t)
			s = f.state(t)
			if len(s.Observations) != 2 || len(s.Attempts) != 1 || s.Attempts[0].Previous != first ||
				s.Candidates[0].Checks[0] == first ||
				s.checksPassed(s.Candidates[0]) {
				t.Fatal(s.Candidates, s.Observations, s.Attempts)
			}
			if variant == "pending" {
				f.wantRuns(t, 2)
				if !s.Attempts[0].Status.Condition.GetValue() || s.Attempts[0].Status.Phase != failed {
					t.Fatal(s.Attempts)
				}
			} else {
				f.wantRuns(t, 1)
				if s.Attempts[0].Status.Condition.Value != nil || s.Attempts[0].Status.Phase != uncertain {
					t.Fatal(s.Attempts)
				}
			}
		})
	}
}

// The durable dispatch is left behind when the process stops before contacting the host.
func TestCheckBeforeAcceptance(t *testing.T) {
	for _, variant := range []string{"pause", "uncertain", "lost-wake", "before-exec"} {
		t.Run(variant, func(t *testing.T) {
			f := newCheckFixture(t, "exit 0", nil)
			s := f.state(t)
			a := f.newCheck(s, s.Candidates[0], "check/fixed/0", "")
			a.Execution = "example"
			a.Started = f.now().UnixMilli()
			assess(a.Status, running, "dispatch committed", a.Execution, a.Started)
			s.Candidates[0].RunningCheck = a.Id
			if err := f.stage(s, a); err != nil {
				t.Fatal(err)
			}
			if variant == "pause" {
				s.Execution = paused
			}
			if variant == "before-exec" {
				if err := mark(f.spool(a), "offered"); err != nil {
					t.Fatal(err)
				}
			}
			if variant == "uncertain" {
				if err := mark(f.spool(a), "accepted"); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.save(t.Context(), s); err != nil {
				t.Fatal(err)
			}
			f.settle(t)
			if variant == "pause" {
				f.wantRuns(t, 0)
				s = f.state(t)
				s.Execution = active
				if err := f.save(t.Context(), s); err != nil {
					t.Fatal(err)
				}
			}
			f.settle(t)
			f.settle(t)
			s = f.state(t)
			if len(s.Attempts) != 1 || len(s.Observations) != 1 {
				t.Fatal(s.Attempts)
			}
			if variant == "uncertain" {
				f.wantRuns(t, 0)
				if s.Attempts[0].Status.Phase != uncertain {
					t.Fatal(s.Attempts)
				}
			} else {
				f.wantRuns(t, 1)
				if !s.checksPassed(s.Candidates[0]) {
					t.Fatal(s.Attempts)
				}
			}
		})
	}
}
