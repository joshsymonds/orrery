package build

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// Already-decided and in-flight rows keep their original schema through a
// binary upgrade. Neither should disappear from the next decision's history.
func TestOrchestratorHistoryBeforeRemeasure(t *testing.T) {
	t.Parallel()
	const original = "ee29bb876f344f905bd407fd3a4740357badf1ec1dd90a9c2bebf53fc17c7f6c"
	if fmt.Sprintf("%x", sha256.Sum256([]byte(beforeRemeasureSchema))) != original {
		t.Fatal("lost the pre-remeasurement schema")
	}
	step := orchDone(plainRerun + `}`)
	step.ID, step.Schema = "old", beforeRemeasureSchema
	rows := []store.StepRow{*step, {ID: "new", Schema: OrchestratorSchema}}
	history := strings.Join(historyOf(rows, store.ChangeTask{Seq: 3}), "\n")
	if !strings.Contains(history, "T3 rerun: a.go:3 answers it") || !strings.Contains(history, "new decided") {
		t.Fatalf("lost the earlier decision: %s", history)
	}
}

// Rewording a diagnostic must not change the receipt used for repeat
// detection. Nor should a diagnostic alone be treated as a receipt.
func TestUnchangedFailureHasTypedIdentity(t *testing.T) {
	t.Parallel()
	view := View{Head: "candidate", unchanged: &retainedFailure{
		check: store.NodeCheck{ID: "failed", Revision: "candidate", Exit: 1},
	}}
	view.Task.Build.Base, view.Task.Build.Stage = "base", StageImplement
	step := &store.StepRow{
		Schema: ImplementerSchema, Result: `{"status":"done"}`, Revision: "base", LoopRound: 1,
		Checks: []store.StepCheck{{Name: "head", OK: true, Revision: "candidate", Round: 1}},
	}
	action := decideDone(view, step)
	if action.Kind != ActFail || unitFailureKind(view, action) != failureGreen {
		t.Fatalf("no retained failure: %+v", action)
	}
	other := spend(view, action.Reason)
	action.Reason = "another rendering"
	if unitFailureKind(view, action) != failureGreen || unitFailureKind(view, other) != "" {
		t.Fatal("the diagnostic decided whether the action reused a receipt")
	}
}
