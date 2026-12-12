package main

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic names and values only. The controller's one epic has a Done gate that exits non-zero and a reviewer that
// reads its output, so its cost run measures the gate at base and records its failure in the ledger.
const (
	passCostEpic   = "orrery-9a8b7c6/pass-cost-controller"
	passCostModule = "example.com/synthetic/cost-check"
	passCostGate   = "cost_gate"
	passCostPath   = "cost"
)

// passCostPool is the project's pool the cost gate takes its member from: one member of it, on the controller, whose
// wake, status and admit commands all succeed. The project file is committed to the repository, so the pool the gate
// takes is the same on every machine, whatever machine pool file it has.
const passCostPool = "cost_slot"

// buildPassCostRepo makes a scratch repository whose one commit names passCostModule in its go.mod and declares
// passCostPool on the controller, and returns its path and that commit.
func buildPassCostRepo(t *testing.T) (string, string) {
	t.Helper()
	repo, _ := buildWiringRepo(t)
	gomod := []byte("module " + passCostModule + "\n\ngo 1.22\n")
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), gomod, 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".orrery"), 0o700); err != nil {
		t.Fatalf("make .orrery: %v", err)
	}
	// Each probe is a shell that exits 0, so its member is awake and admitted.
	probe := `["/bin/sh", "-c", "exit 0"]`
	pool := fmt.Sprintf("[pools.%s]\nhost = %q\ncap = 1\nmembers = [\"cost-slot\"]\n"+
		"wake = %s\nwake_limit = 60\nstatus = %s\nstatus_limit = 60\n"+
		"admit = %s\nadmit_limit = 60\n", passCostPool, passWiringController, probe, probe, probe)
	if err := os.WriteFile(filepath.Join(repo, ".orrery", "project.toml"), []byte(pool), 0o600); err != nil {
		t.Fatalf("write project pools: %v", err)
	}
	buildWiringGit(t, repo, "add", "go.mod", ".orrery/project.toml")
	buildWiringGit(t, repo, "commit", "-q", "-m", "name a module and a pool")
	return repo, buildWiringGit(t, repo, "rev-parse", "HEAD")
}

// createPassCostEpic stores the accepted controller epic passCostEpic over repo at base. Its Done gate is a command
// that exits 1, and its one enabled reviewer is given the gate's output, so the epic's cost run measures the gate.
func createPassCostEpic(t *testing.T, st *store.Store, repo, base string, created time.Time) {
	t.Helper()
	if err := st.CreateEpic(t.Context(), store.ChangeRow{
		ID:          passCostEpic,
		Host:        passWiringController,
		Repository:  repo,
		Base:        base,
		Title:       "Run the flow",
		Approved:    "approved text",
		Intent:      "plan the next tasks",
		Care:        "serious",
		Approach:    "one planner turn",
		ReleaseThen: "release it",
		Checks:      "just check",
		Phase:       "accepted",
		Created:     created,
		Changed:     created,
		Gates: []store.EpicGate{{
			Name: passCostGate, Argv: []string{"/bin/sh", "-c", "echo gate failed; exit 1"}, Limit: 60,
			Needs: []store.EpicGateNeed{{Pool: passCostPool, Count: 1}},
		}},
		DoneGates: []string{passCostGate},
		Reviewers: []reviewers.Reviewer{{
			Name: "gate_reader", Enabled: true, Stage: []string{reviewers.StageEpic}, Agent: "reviewer", Limit: 60,
			Must: []string{"the gate passes"}, GateOutput: true,
		}},
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: "the flow runs", Evidence: "wiring test", Kind: "test"},
		},
	}); err != nil {
		t.Fatalf("create epic %s: %v", passCostEpic, err)
	}
}

// startPassCostRig stores the controller epic passCostEpic, then starts the controller over the guarded Hosts of
// startSessions, with the pass's host calls recorded, and its guard's log kept. It has no remote host, and its Keeper
// hears only the controller, whose node answers its Works (controllerNodeFleet), so the only host is the controller's.
// Its clock never fires, so no node wait runs on a real clock. Its epic is
// stored before the sessions start, so the start passes it.
func startPassCostRig(t *testing.T) *passRig {
	t.Helper()
	// The store and the state directory are short, since the gate's holder socket lies under the state directory.
	st, getenv, _ := openEventWakeStore(t)
	repo, base := buildPassCostRepo(t)
	createPassCostEpic(t, st, repo, base, time.Unix(passWiringStamp, 0))

	rig := &passRig{
		st: st, logs: &logBuffer{}, recorder: &passCallRecorder{}, controllers: []string{passCostEpic},
	}
	opts := options{
		socket:    filepath.Join(t.TempDir(), "orreryd.sock"),
		nodeClock: newRestartClock(make(chan struct{}, 1)),
		hostWrap:  rig.recorder.wrap,
	}
	rig.wake = passWake(t, st, &opts)
	opts.fleet = controllerNodeFleet(t, st, passWiringController, opts, getenv)
	logger := slog.New(slog.NewTextHandler(rig.logs, nil))
	host, err := startSessions(t.Context(), opts, passWiringController, st, &recordingRouter{}, logger, getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	rig.host = host
	rig.stop = sync.OnceValue(host.stop)
	t.Cleanup(func() {
		if err := rig.stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	})
	return rig
}

// passCostOccurrences returns the failure ledger's occurrences of the repository of epic, which the epic's cost run
// records at its base.
func passCostOccurrences(t *testing.T, st *store.Store, epic string) []store.FailureOccurrence {
	t.Helper()
	ctx := t.Context()
	repository, err := st.LedgerRepository(ctx, epic)
	if err != nil {
		t.Fatalf("ledger repository of %s: %v", epic, err)
	}
	items, err := st.FailureItems(ctx, store.FailureFilter{Repository: repository})
	if err != nil {
		t.Fatalf("failure items of %s: %v", repository, err)
	}
	var occurrences []store.FailureOccurrence
	for _, item := range items {
		_, found, err := st.FailureItemOccurrences(ctx, item.ID)
		if err != nil {
			t.Fatalf("occurrences of failure item %d: %v", item.ID, err)
		}
		occurrences = append(occurrences, found...)
	}
	return occurrences
}

// TestPassNoHostCallCostFailureModule checks that a cost run's failed check records its occurrence without the pass
// reading the repository's go.mod. The check stores the module its repository names when it ends, the occurrence is
// recorded from that check, and the pass makes no host call: the guard logs none, and the recorder sees none, ReadFile
// included.
func TestPassNoHostCallCostFailureModule(t *testing.T) {
	t.Parallel()
	rig := startPassCostRig(t)
	awaitPassWiring(t, rig, "the cost run of "+passCostEpic+" to pass",
		func() bool { return passedRun(rig.state(t, passCostEpic).runs, passCostPath) })
	awaitPassWiring(t, rig, "the failure ledger to record the cost run's occurrence",
		func() bool { return len(passCostOccurrences(t, rig.st, passCostEpic)) > 0 })

	checks, err := rig.st.NodeChecks(t.Context(), passCostEpic)
	if err != nil {
		t.Fatalf("node checks of %s: %v", passCostEpic, err)
	}
	var cost store.NodeCheck
	for _, check := range checks {
		if check.Path == passCostPath {
			cost = check
		}
	}
	if cost.ID == "" {
		t.Fatalf("epic %s has no cost check among %+v", passCostEpic, checks)
	}
	if cost.Module != passCostModule {
		t.Errorf("stored cost check module = %q, want the go.mod's module %q", cost.Module, passCostModule)
	}
	occurrences := passCostOccurrences(t, rig.st, passCostEpic)
	if !slices.ContainsFunc(occurrences, func(o store.FailureOccurrence) bool { return o.Source == cost.ID }) {
		t.Errorf("failure ledger occurrences %+v hold none recorded from cost check %s", occurrences, cost.ID)
	}
	rig.assertNoPassCall(t)
}
