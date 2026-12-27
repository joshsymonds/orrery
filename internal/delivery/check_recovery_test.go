package delivery

import (
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestRecoveryAmendInterrupted(t *testing.T) {
	f := newCheckFixture(t, "exit 0")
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
	t.Parallel()
	for _, variant := range []string{"pending", "running"} {
		t.Run(variant, func(t *testing.T) {
			f := newCheckFixture(t, "exit 1")
			s := f.state(t)
			first := "check/fixed/0"
			s.Candidates[0].Checks = []string{first}
			s.Observations = []*v1.Observation{
				{Id: first, Evidence: &v1.Evidence{Subject: subject(candidateKind, "fixed")}},
			}
			s.record.ChecksRetired = false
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
			f.wantRuns(t, 0)
			if variant == "pending" {
				if len(s.Observations) != 1 || len(s.Attempts) != 0 || s.Candidates[0].RetryCheck != "" {
					t.Fatal(s.Attempts)
				}
			} else if len(s.Observations) != 2 || len(s.Attempts) != 1 || s.Attempts[0].Previous != first || s.Attempts[0].Status.Phase != uncertain {
				t.Fatal(s.Attempts)
			}
		})
	}
}

// The durable dispatch is left behind when the process stops before contacting the host.
func TestCheckBeforeAcceptance(t *testing.T) {
	t.Parallel()
	for _, variant := range []string{"pause", "uncertain", "lost-wake", "before-exec"} {
		t.Run(variant, func(t *testing.T) {
			f := newCheckFixture(t, "exit 0")
			s := f.state(t)
			a := f.newCheck(s, s.Candidates[0], "check/fixed/0", "")
			a.Execution = "example"
			a.Started = f.now().UnixMilli()
			assess(a.Status, running, "dispatch committed", a.Execution, a.Started)
			s.Candidates[0].RunningCheck = a.Id
			if err := f.stage(s, a, s.recordedArgs(a)...); err != nil {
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
			f.wantRuns(t, 0)
			if s.Attempts[0].Status.Phase != superseded || s.Observations[0].GetExitCode() >= 0 {
				t.Fatal(s.Attempts)
			}
		})
	}
}

func TestRetiredWorkCannotRestart(t *testing.T) {
	s, r := blockedCorrection()
	r.Stage = verification
	r.Sealed = 0
	s.task(r, "verify", nil, nil)
	actor := s.invocation(r.Assignments[0])
	actor.State = running
	for _, a := range []*v1.CommandAttempt{
		{Candidate: r.Candidate, Started: 1, Agreement: s.Generation},
		{Origin: workspaceCapture, Actor: actor.Id, Started: 1, Agreement: s.Generation},
	} {
		if !s.obsolete(a) {
			t.Errorf("would let retired command continue: %s", a)
		}
	}
}

// Retiring an obsolete command can make an already accepted Candidate ready
// for handoff. A paused Design must stay untouched until its owner resumes it.
func TestPausedCheckRetirement(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	s.Execution = paused
	s.Changes[0].Phase = blocked
	s.Reviews[0].Conclusion = v1.Conclusion_CONCLUSION_ACCEPTED
	if f.retireChecks(s) || s.record.ChecksRetired || s.Changes[0].Phase != blocked {
		t.Fatal("processed accepted work while paused")
	}
	s.Execution = active
	if !f.retireChecks(s) || s.Changes[0].Phase != accepted || f.retireChecks(s) {
		t.Fatal("expected exactly one handoff on resume")
	}
}
