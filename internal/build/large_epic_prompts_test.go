package build

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/largeepictest"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// largeEpicKnown returns the known failures an implementer of task in epic is shown over the large epic's ledger,
// read from a store that holds the epic and the ledger under its repository.
func largeEpicKnown(t *testing.T, epic store.EpicRow, task store.EpicTask) store.LedgerSlice {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	s, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	created := time.Unix(1_765_000_000, 0)
	if err = s.CreateEpic(ctx, store.EpicRow{
		ID: epic.ID, Repository: epic.Repository, Title: "The large epic", Phase: "accepted",
		Created: created, Changed: created,
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	largeepictest.RecordLedger(t, s, epic.ID, epic.Repository)
	known, err := s.KnownFailures(ctx, knownFailureQuery(epic, task))
	if err != nil {
		t.Fatalf("KnownFailures: %v", err)
	}
	if want := largeepictest.LedgerInPackage + largeepictest.LedgerReported; len(known.Items) != want {
		t.Fatalf("known failures = %d listed, want %d", len(known.Items), want)
	}
	return known
}

// TestLargeEpicPromptsImplementerBrief starts the implementer of a task of the large epic whose files are in the
// failing package, at a red run whose stdout and stderr logs are longer than the brief keeps. Its brief lists the 200
// open items of that package and the 20 the epic reported whole, and the prompt stays under 256 KiB, counted in bytes.
func TestLargeEpicPromptsImplementerBrief(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t, readoptCommandGate("check"))
	epic := largeepictest.Grow(setup.epic)
	task := startTask(setup.base)
	task.Files, task.Requirements = largeepictest.Task(1).Files, []string{largeepictest.RequirementID(1)}
	task.Red.StderrHash = "stderrhash"
	stdout, stderr, _ := largeepictest.GateOutput()
	steps := &startSteps{}
	runner := New(Config{
		Store: &knownFailureStore{known: largeEpicKnown(t, epic, task)}, Steps: steps,
		Evidence: &startEvidence{log: []byte(stdout), stderr: []byte(stderr)}, Getenv: setup.getenv,
		StateDir: setup.stateDir,
	})
	id := StepID(epic.ID, task.Seq, StageImplement, task.Build.Attempt, task.Build.Rerun, 0, 0)
	if _, err := runner.startStep(context.Background(), epic, View{Task: task},
		Action{Kind: ActStartStep, Unit: StageImplement, ID: id}); err != nil {
		t.Fatalf("startStep(implement) = %v, want nil", err)
	}
	largeepictest.CheckSize(t, "implementer brief", onlyStart(t, steps).Prompt)
}

// TestLargeEpicPromptsOrchestrator renders the orchestrator's prompt of T1 of the large epic: 300 decisions, 40 turns,
// its Requirements and tasks. The prompt stays under 256 KiB, counted in bytes.
func TestLargeEpicPromptsOrchestrator(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	epic := largeepictest.Grow(f.epic())
	prompt, err := f.runner.orchestratorPrompt(context.Background(), hostexec.NewLocal(), epic,
		View{Task: f.task()}, nil)
	if err != nil {
		t.Fatalf("orchestratorPrompt: %v", err)
	}
	largeepictest.CheckSize(t, "orchestrator", prompt)
}
