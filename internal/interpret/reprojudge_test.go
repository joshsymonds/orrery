package interpret

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

const judgeDone = "done"

// reproJudgeStdout is the go test -v output a reproduction that exited 0 printed: its one test passed.
const reproJudgeStdout = "=== RUN   TestRunner\n--- PASS: TestRunner (0.00s)\nPASS\nok  \tinternal/a\t0.01s\n"

// judgeReturn returns the return of a judge step whose one assertion has result, with evidenceText as its evidence
// and, for a fails result, one finding that cites the assertion with claim and evidenceText.
func judgeReturn(result, evidenceText, claim string) map[string]any {
	findings := []any{}
	if result == evidence.VerdictFails {
		findings = append(findings, map[string]any{"citation": "a", "claim": claim, "evidence": evidenceText})
	}
	return map[string]any{
		"status":   "done",
		"results":  []any{map[string]any{"assertion": "a", "kind": "must", "result": result, "evidence": evidenceText}},
		"findings": findings,
	}
}

// rulingsOf returns the rulings on the reproductions of the test epic.
func rulingsOf(t *testing.T, s *store.Store) []store.ReproRuling {
	t.Helper()
	rulings, err := s.ReproRulings(context.Background(), runEpic)
	if err != nil {
		t.Fatalf("ReproRulings: %v", err)
	}
	return rulings
}

// flows is the epic reader of a ReadoptGate test: the flow of each epic by its id.
type flows map[string]store.EpicFlow

// EpicFlow returns the flow of epic id, or an error when it has none.
func (f flows) EpicFlow(_ context.Context, id string) (store.EpicFlow, error) {
	flow, ok := f[id]
	if !ok {
		return store.EpicFlow{}, fmt.Errorf("epic %s: %w", id, store.ErrNoEpic)
	}
	return flow, nil
}

func TestReadoptGateRebuildsReproductionJudgeGates(t *testing.T) {
	t.Parallel()
	run := store.NodeRun{ID: "int-run", Path: reproBuiltBatch, Kind: kindIntegrate, Attempt: 2}
	r2 := evidence.Item{Kind: evidence.KindTest, Judge: "sonnet-high"}
	epics := flows{runEpic: {
		Epic: store.ChangeRow{
			ID: runEpic,
			Requirements: []store.ChangeRequirement{
				{ID: "R1", Item: evidence.Item{Kind: evidence.KindTest, Judge: "haiku-high"}}, {ID: "R2", Item: r2},
			},
			Amendments: []store.EvidenceAmendment{
				{Seq: 3, Requirement: "R1", Item: evidence.Item{Kind: evidence.KindTest, Judge: "opus-ro"}},
			},
		},
		Runs: []store.NodeRun{run},
	}}
	readopt := ReadoptGate(epics)
	row := func(id, task string) store.StepRow {
		return store.StepRow{
			ID: id, Epic: runEpic, Task: task, ReadOnly: true, GateName: enginehost.ReproJudgeGateName,
		}
	}
	for _, tc := range []struct {
		name  string
		row   store.StepRow
		judge string
	}{
		{"an amendment's judge", row("amend-judge", "amendment A3"), "opus-ro"},
	} {
		gate, err := readopt(context.Background(), tc.row)
		if want := enginehost.ReproJudgeGate(tc.judge); err != nil || gate == nil || !reflect.DeepEqual(*gate, want) {
			t.Errorf("ReadoptGate(%s) = %+v, %v; want %+v", tc.name, gate, err, want)
		}
	}
	for name, bad := range map[string]store.StepRow{
		"an amendment the epic does not hold": row("amend-judge", "amendment A4"),
	} {
		if _, err := readopt(context.Background(), bad); err == nil {
			t.Errorf("ReadoptGate(%s) = nil error, want one", name)
		}
	}
	other := row("other", reproBuiltBatch)
	other.GateName = "review"
	for name, none := range map[string]store.StepRow{
		"a batch delegates to independent review": row("batch", reproBuiltBatch),
		"a row of another gate":                   other,
		"a task's judge labeled with T<n>":        row("task-judge", "T1"),
	} {
		if gate, err := readopt(context.Background(), none); err != nil || gate != nil {
			t.Errorf("ReadoptGate(%s) = %+v, %v; want no gate and no error", name, gate, err)
		}
	}
}
