package server_test

import (
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepEndsStart is the unix second the step-end tests start their steps at, and stepEndsEnd the second they end them at,
// a minute later. Both come from the store's own clock, so no test reads the wall clock.
const (
	stepEndsStart int64 = 1_700_000_400
	stepEndsEnd   int64 = stepEndsStart + 60
)

// stepEndsDesignTitle is the title of the invented designs the step-end tests seed.
const stepEndsDesignTitle = "Synthetic step ends"

// stepEndsStep is a step a step-end test stores on its design. Kind is its kind and result the return it keeps, empty
// for none. reads lists the contracts it read at version 1, and it ends with end, status and reason, or does not end
// when end is empty.
type stepEndsStep struct {
	id, kind, result string
	reads            []string
	end, status      string
	reason           string
}

// seedStepEndsDesign creates the design id in st, invented, with no contracts and no questions.
func seedStepEndsDesign(t *testing.T, st *store.Store, id string) {
	t.Helper()
	if err := st.CreateDesign(t.Context(), store.Design{
		ID: id, Title: stepEndsDesignTitle, Conversation: designSession, Created: time.Unix(stepEndsStart, 0),
	}); err != nil {
		t.Fatalf("CreateDesign %s: %v", id, err)
	}
}

// seedStepEndsStep stores step on design in st: the step started at stepEndsStart, its design step row, the reads it
// made, and, when it ends, its return and its end at stepEndsEnd.
func seedStepEndsStep(t *testing.T, st *store.Store, design string, step stepEndsStep) {
	t.Helper()
	ctx := t.Context()
	started := time.Unix(stepEndsStart, 0)
	if err := st.ApplyEngine(ctx, []store.EngineOp{store.StepAdd{
		ID: step.id, Agent: "synthetic-agent", Prompt: "work the packet", Workspace: "/synthetic/repo",
		ReadOnly: true, DoneValue: "done",
	}}, started); err != nil {
		t.Fatalf("ApplyEngine add %s: %v", step.id, err)
	}
	if err := st.AddDesignStep(ctx, store.DesignStep{
		Step: step.id, Design: design, Kind: step.kind, Subject: "synthetic subject",
		Repository: "/synthetic/repo", Revision: "abc1234", Created: started,
	}); err != nil {
		t.Fatalf("AddDesignStep %s: %v", step.id, err)
	}
	reads := make([]store.StepRead, 0, len(step.reads))
	for _, contract := range step.reads {
		reads = append(reads, store.StepRead{Step: step.id, Contract: contract, Version: 1})
	}
	if err := st.RecordStepReads(ctx, reads); err != nil {
		t.Fatalf("RecordStepReads %s: %v", step.id, err)
	}
	if step.end == "" {
		return
	}
	var ops []store.EngineOp
	if step.result != "" {
		ops = append(ops, store.StepReturn{ID: step.id, Result: step.result})
	}
	ops = append(ops, store.StepEnd{ID: step.id, End: step.end, Status: step.status, Reason: step.reason})
	if err := st.ApplyEngine(ctx, ops, time.Unix(stepEndsEnd, 0)); err != nil {
		t.Fatalf("ApplyEngine end %s: %v", step.id, err)
	}
}

// stepEndsStepOf serves st's stage on a loopback listener, and returns the one step Designs.Get answers for design,
// which must hold exactly one.
func stepEndsStepOf(t *testing.T, st *store.Store, path, design string) *orreryv1.DesignStep {
	t.Helper()
	client := designsClient(t, designsAnswerHandler(t, store.NewReader(path), serveStageEngine(t, st)))
	get, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.DesignsGetRequest{Id: design}))
	if err != nil {
		t.Fatalf("Get %s: %v", design, err)
	}
	steps := get.Msg.GetStage().GetSteps()
	if len(steps) != 1 {
		t.Fatalf("Get %s steps = %v, want exactly one", design, steps)
	}
	return steps[0]
}

// TestDesignStepEndsGetServesReturnedStepEndWithNoReason checks that Designs.Get serves the time a returned step ended,
// with no reason, since a step that kept its return says nothing of why it ended, and no reads for a research step that
// read none.
func TestDesignStepEndsGetServesReturnedStepEndWithNoReason(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	const design = "synthetic-step-ends-returned"
	seedStepEndsDesign(t, st, design)
	seedStepEndsStep(t, st, design, stepEndsStep{
		id: "step-returned", kind: store.StepResearch, result: designStageResearchReport,
		end: "returned", status: "done",
	})

	got := stepEndsStepOf(t, st, path, design)
	if got.GetStatus() != "done" || got.GetEnded() != stepEndsEnd || got.GetReason() != "" || len(got.GetReads()) != 0 {
		t.Fatalf("step = %v, want status done, ended %d, no reason and no reads", got, stepEndsEnd)
	}
}

// TestDesignStepEndsGetServesFailedStepEndAndReason checks that Designs.Get serves the time a failed step ended and the
// reason the store kept for the failure.
func TestDesignStepEndsGetServesFailedStepEndAndReason(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	const design = "synthetic-step-ends-failed"
	const reason = "checks failed: the synthetic check exited 2"
	seedStepEndsDesign(t, st, design)
	seedStepEndsStep(t, st, design, stepEndsStep{
		id: "step-failed", kind: store.StepResearch, end: "failed", status: "failed", reason: reason,
	})

	got := stepEndsStepOf(t, st, path, design)
	if got.GetStatus() != "failed" || got.GetEnded() != stepEndsEnd || got.GetReason() != reason {
		t.Fatalf("step = %v, want status failed, ended %d and reason %q", got, stepEndsEnd, reason)
	}
}

// TestDesignStepEndsGetServesReturnlessStepEndAndReason checks that Designs.Get serves a step that ended with no return
// and no stored reason its end time and its end value as the reason, so it says why it ended.
func TestDesignStepEndsGetServesReturnlessStepEndAndReason(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	const design = "synthetic-step-ends-returnless"
	seedStepEndsDesign(t, st, design)
	seedStepEndsStep(t, st, design, stepEndsStep{id: "step-returnless", kind: store.StepResearch, end: "stopped"})

	got := stepEndsStepOf(t, st, path, design)
	if got.GetEnded() != stepEndsEnd || got.GetReason() != "stopped" || got.GetReport() != "" {
		t.Fatalf("step = %v, want ended %d, reason stopped and no report", got, stepEndsEnd)
	}
}

// TestDesignStepEndsGetServesSteelmanReadsOnceEnded checks that Designs.Get serves a steelman pass's reads once it has
// ended: each contract and draft its packet held, at the version it read, ordered by contract.
func TestDesignStepEndsGetServesSteelmanReadsOnceEnded(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	const design = "synthetic-step-ends-steelman"
	seedStepEndsDesign(t, st, design)
	seedStepEndsStep(t, st, design, stepEndsStep{
		id: "step-steelman", kind: store.StepDiscovery, result: designStageDiscoveryReturn,
		reads: []string{"synthetic-repo/first", "synthetic-draft"}, end: "returned", status: "done",
	})

	got := stepEndsStepOf(t, st, path, design)
	if got.GetEnded() != stepEndsEnd || got.GetReason() != "" {
		t.Fatalf("step = %v, want ended %d with no reason", got, stepEndsEnd)
	}
	want := []*orreryv1.DesignStepRead{
		{Contract: "synthetic-draft", Version: 1},
		{Contract: "synthetic-repo/first", Version: 1},
	}
	if !reflect.DeepEqual(got.GetReads(), want) {
		t.Fatalf("Reads = %v, want %v", got.GetReads(), want)
	}
}

// TestDesignStepEndsGetServesRunningStepNone checks that Designs.Get serves a running step no end time, no reason and
// no reads, though a steelman pass records the reads of its packet when it starts.
func TestDesignStepEndsGetServesRunningStepNone(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	const design = "synthetic-step-ends-running"
	seedStepEndsDesign(t, st, design)
	seedStepEndsStep(t, st, design, stepEndsStep{
		id: "step-running", kind: store.StepDiscovery, reads: []string{"synthetic-repo/first"},
	})

	got := stepEndsStepOf(t, st, path, design)
	if got.GetStatus() != "running" {
		t.Fatalf("Status = %q, want running", got.GetStatus())
	}
	if got.GetEnded() != 0 || got.GetReason() != "" || len(got.GetReads()) != 0 {
		t.Fatalf("running step has Ended %d, Reason %q, Reads %v, want none of them",
			got.GetEnded(), got.GetReason(), got.GetReads())
	}
}
