package enginehost

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// commandResumeWait is the shell script a resume test's command runs: it waits until the file RELEASE names exists, then
// prints done and exits 3.
const commandResumeWait = `while [ ! -e "$RELEASE" ]; do sleep 0.05; done; echo done; exit 3`

// TestCommandRunResumeReadoptsLaunchedRunWithItsExit checks that a run a restart left running under its holder is re-adopted from
// its stored grant and holder, and ends with the exit its gate gives. The first instance detaches the run's gate once it runs,
// as a restart does, and the restarted instance re-adopts it and waits for its end.
func TestCommandRunResumeReadoptsLaunchedRunWithItsExit(t *testing.T) {
	t.Parallel()
	pools := &fakeGatePools{}
	f := newCommandFixture(t, pools, "")
	release := filepath.Join(t.TempDir(), "release")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	argv := []string{"/bin/sh", "-c", commandResumeWait}
	run := f.add(slices.Concat([]string{"/usr/bin/env", "RELEASE=" + release}, argv), argv, t.TempDir(), "")

	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	launched := make(chan error, 1)
	go func() {
		launched <- f.runs.launch(ctx, run)
	}()
	if got := f.next(); got.ev.Running == nil {
		t.Fatalf("first event = %+v, want the run running", got.ev)
	}
	cancel(errGateDetach)
	if err := <-launched; err != nil {
		t.Fatalf("launch of the detached run: %v", err)
	}
	stored := f.stored(run)
	if stored.State != store.CommandRunning || stored.Grant == "" || stored.Holder == "" {
		t.Fatalf("stored run after the detach = state %s grant %q holder %q, want running with its grant and holder",
			stored.State, stored.Grant, stored.Holder)
	}

	restarted := NewCommandRuns(f.runs.cfg)
	if err := restarted.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	gateWaitRequests(t, pools, 2, nil)
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatalf("release the gate: %v", err)
	}
	ended := f.next()
	if ended.ev.Ended == nil || ended.ev.Ended.State != commandExited || ended.ev.Ended.Exit != 3 {
		t.Fatalf("event = %+v, want the re-adopted run ended exited with exit 3", ended.ev)
	}
	end := f.stored(run)
	if end.State != store.CommandEnded || end.End.State != commandExited || end.End.Exit != 3 ||
		string(end.End.Stdout) != "done\n" {
		t.Fatalf("stored run = state %s end %+v, want ended exited 3 with stdout done", end.State, end.End)
	}
	requests := pools.requested()
	if len(requests) != 2 || requests[1].GrantID != stored.Grant || requests[1].Holder != stored.Holder {
		t.Fatalf("requests = %+v, want the launch then one reclaim of grant %q for holder %q",
			requests, stored.Grant, stored.Holder)
	}
}

// TestCommandRunResumeEndsRunWithoutHolderLostAtRestart checks that a launched run whose holder cannot be re-adopted ends lost
// at restart, and that nothing is requested for it: a run with no holder recorded, and a run whose holder is gone.
func TestCommandRunResumeEndsRunWithoutHolderLostAtRestart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		holder func(t *testing.T) string
	}{
		{name: "no holder recorded", holder: func(*testing.T) string { return "" }},
		{name: "holder gone", holder: func(t *testing.T) string {
			t.Helper()
			return filepath.Join(t.TempDir(), "gone")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pools := &fakeGatePools{}
			f := newCommandFixture(t, pools, "")
			argv := []string{"/bin/sh", "-c", "exit 0"}
			run := f.add(argv, argv, t.TempDir(), "")
			if err := f.st.RecordCommandLaunch(
				t.Context(), run.ID, commandHostName, "grant-lost", tc.holder(t), commandTestTime(),
			); err != nil {
				t.Fatalf("RecordCommandLaunch: %v", err)
			}

			restarted := NewCommandRuns(f.runs.cfg)
			if err := restarted.Resume(t.Context()); err != nil {
				t.Fatalf("Resume: %v", err)
			}
			got := f.next()
			if got.ev.Ended == nil || got.ev.Ended.State != commandLost || got.ev.Ended.Reason != commandLostAtRestart {
				t.Fatalf("event = %+v, want the run ended lost at restart", got.ev)
			}
			end := f.stored(run)
			if end.State != store.CommandEnded || end.End.State != commandLost ||
				end.End.Reason != commandLostAtRestart {
				t.Fatalf("stored run = state %s end %+v, want ended lost at restart", end.State, end.End)
			}
			if n := len(pools.requested()); n != 0 {
				t.Fatalf("Acquire was called %d times, want none for a run that is lost", n)
			}
		})
	}
}

// TestCommandRunResumeStartsRunThatNeverLaunched checks that a run the store holds queued, which never launched, is started
// by Resume.
func TestCommandRunResumeStartsRunThatNeverLaunched(t *testing.T) {
	t.Parallel()
	f := newCommandFixture(t, &fakeGatePools{}, "")
	argv := []string{"/bin/sh", "-c", "exit 0"}
	run := f.add(argv, argv, t.TempDir(), "")

	restarted := NewCommandRuns(f.runs.cfg)
	started := make(chan store.CommandRun, 2)
	restarted.launchRun = func(_ context.Context, got store.CommandRun) error {
		started <- got
		return nil
	}
	if err := restarted.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	select {
	case got := <-started:
		if got.ID != run.ID {
			t.Fatalf("started run %d, want %d", got.ID, run.ID)
		}
	case <-t.Context().Done():
		t.Fatal("the queued run was never started")
	}
}
