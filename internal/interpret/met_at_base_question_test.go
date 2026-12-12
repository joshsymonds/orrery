package interpret

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// metFlow is a flow of an evidence node at base, which both Requirements of the met-at-base tests run under, followed by
// a gate at base. The gate starts only once the evidence node has passed, so it shows that the walk went on.
const metFlow = `name: met
nodes:
  - id: red
    kind: evidence
    at: base
  - id: lint
    kind: gate
    gate: lint
    at: base
`

// metRequirements are the Requirements of the met-at-base tests: R1 and R2, each with a capture item.
func metRequirements() []store.ChangeRequirement {
	item := func(conclusion string) evidence.Item {
		return evidence.Item{
			Capture: []string{"scripts/check"}, Limit: 60, Artifacts: []string{}, Supplied: []string{},
			Conclusion: conclusion, Judge: "a judge",
		}
	}
	return []store.ChangeRequirement{
		{ID: "R1", Text: "the runner runs", Item: item("the runner runs")},
		{ID: "R2", Text: "the parser reads", Item: item("the parser reads")},
	}
}

// metWorld is a met-at-base test's world: a store with the test epic stored at its base, pinned to metFlow, and a runner
// over the check, evidence and step fakes. Its logger keeps what a pass logs, so a pass that logs an error fails the test.
type metWorld struct {
	t      *testing.T
	s      *store.Store
	path   string
	base   string
	fakes  nodeFakes
	runner *Runner
	logs   *bytes.Buffer
}

// newMetWorld returns a world with the test epic stored at its base, and no run started.
func newMetWorld(t *testing.T) *metWorld {
	t.Helper()
	ctx := context.Background()
	s, path := openNodeStore(t)
	repo, base := nodeRepo(t)
	pinned, err := workflow.Load("met", func(string) ([]byte, bool, error) { return []byte(metFlow), true, nil })
	if err != nil {
		t.Fatalf("Load met: %v", err)
	}
	if err = s.CreateEpic(ctx, store.ChangeRow{
		ID: runEpic, Repository: repo, Base: base, Title: "Met at base", Phase: runPhase, Created: runClock(),
		Changed: runClock(), Gates: nodeGates(), Requirements: metRequirements(),
		Workflow: store.EpicWorkflow{
			Name: pinned.Name, Text: pinned.Text, SHA256: pinned.SHA256, Nodes: pinnedNodes(pinned.Workflow.Nodes, ""),
		},
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	fakes := newNodeFakes(s)
	logs := &bytes.Buffer{}
	runner := runNodes(s, fakes)
	runner.logger = slog.New(slog.NewTextHandler(logs, nil))
	return &metWorld{t: t, s: s, path: path, base: base, fakes: fakes, runner: runner, logs: logs}
}

// pass runs one Runner.Pass over the test epic and fails the test on any logged error.
func (w *metWorld) pass() {
	w.t.Helper()
	w.runner.passSettled(context.Background())
	if w.logs.Len() > 0 {
		w.t.Fatalf("pass logged an error: %s", w.logs.String())
	}
}

// judge ends the red run id as its judge of verdict holds it, with step as the judge step. Its capture is taken first, as
// a capture that ran is.
func (w *metWorld) judge(id, verdict, step string) {
	w.t.Helper()
	ctx := context.Background()
	if err := w.s.RecordEvidenceCapture(ctx, id, store.EvidenceCapture{At: runClock()}); err != nil {
		w.t.Fatalf("RecordEvidenceCapture %s: %v", id, err)
	}
	if err := w.s.SetEvidenceJudge(ctx, id, step); err != nil {
		w.t.Fatalf("SetEvidenceJudge %s: %v", id, err)
	}
	verdicts := store.EvidenceVerdict{
		Verdict: verdict, Passed: evidence.Passed(evidence.PhaseRed, "", verdict), At: runClock(),
	}
	if err := w.s.RecordEvidenceVerdict(ctx, id, verdicts); err != nil {
		w.t.Fatalf("RecordEvidenceVerdict %s: %v", id, err)
	}
}

// metContinueTell returns the tell the red run of the test epic writes when R1 is judged holding at the base and the
// epic goes on.
func (w *metWorld) metContinueTell() string {
	return fmt.Sprintf(
		"workflow node red: R1 met at the epic's base %s, recorded as met there, and the epic goes on", w.base,
	)
}

// TestMetAtBaseRedContinuesRedJudgedHoldsEndsPassedWithATell checks that a red run judged holding at the base is
// recorded as met at the base with a tell, that the red run ends passed, and that the epic goes on to its next node
// with no park and no question. R4: it used to park the run and the epic with a question that offered retry, drop and
// end.
func TestMetAtBaseRedContinuesRedJudgedHoldsEndsPassedWithATell(t *testing.T) {
	t.Parallel()
	w := newMetWorld(t)
	w.pass()
	first := workID(t, w.s, "red", "R1")
	w.judge(first, evidence.VerdictHolds, "judge-1")
	w.judge(workID(t, w.s, "red", "R2"), evidence.VerdictFails, "judge-1")
	w.pass()

	if run := runAt(t, w.s, "red"); run.State != store.NodeEnded || run.Outcome != outcomePassed {
		t.Errorf("red run = %+v, want ended passed", run)
	}
	if run := runAt(t, w.s, "lint"); run.State != store.NodeRunning {
		t.Errorf("gate run after the evidence node = %+v, want it running", run)
	}
	epic := epicOf(t, w.s)
	if epic.Parked != "" || epic.Phase != runPhase {
		t.Errorf("parked and phase = %q and %q, want none and %s", epic.Parked, epic.Phase, runPhase)
	}
	open, err := w.s.OpenQuestions(context.Background(), runEpic)
	if err != nil {
		t.Fatalf("OpenQuestions: %v", err)
	}
	if len(open) != 0 {
		t.Errorf("open questions = %+v, want none: a met-at-base red asks the owner nothing", open)
	}
	if tells := nodeTells(t, w.path); !reflect.DeepEqual(tells, []string{w.metContinueTell()}) {
		t.Errorf("tells = %q, want the met-at-base tell once", tells)
	}
}
