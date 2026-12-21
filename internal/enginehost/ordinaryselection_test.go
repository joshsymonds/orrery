package enginehost

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
)

func ordinarySelectionInventory() (StageInventory, pendingSelection, *proofReplay) {
	p := newProofReplay()
	m := cleanSharedMember("ob", "test", p, &v1.ProofRecord_Manifest{Recipe: "go", Digest: "measured"}, false)
	m.Obligation.GetObligation().Required = true
	in := StageInventory{
		Binding: proof.StageBinding{Stage: "release", Scope: proof.Scope{Required: true, Phases: []string{"green"}}},
		Members: []StageMember{m},
	}
	return in, pendingSelection{member: m}, p
}

func TestOrdinarySelection(t *testing.T) {
	t.Parallel()
	in, pending, p := ordinarySelectionInventory()
	got := pending.onlyExecution(in)
	if got.GetAction() != string(kinds.ActRun) || got.GetState() != v1.ProofRecord_OUTCOME_PENDING ||
		got.GetObligationId() != "ob" {
		t.Fatalf("expected a mandatory measurement with no credit, got %v", got)
	}
	// The controller, not a model, made this choice. Say so in the filed record.
	if got.GetCoverage().GetBasis() != forcedExecutionBasis ||
		!strings.HasPrefix(strings.ToLower(got.GetReason()), forcedExecutionBasis) {
		t.Errorf("forced execution is not labeled as the controller's: %v", got)
	}
	// Forcing the run asserts no doubt, gap or sample policy of its own.
	if len(got.GetUncertainties()) != 0 || len(got.GetCoverage().GetGaps()) != 0 || got.SeparateSample != nil {
		t.Errorf("forced execution changed the sampling basis: %v", got)
	}
	for label, edit := range map[string]func(*pendingSelection){
		"prior":        func(p *pendingSelection) { p.member.Prior = []proof.RecordedObservation{{}} },
		"producer":     func(p *pendingSelection) { p.member.producer.Stage = "task" },
		"excluded":     func(p *pendingSelection) { p.excluded = true },
		"reassessment": func(p *pendingSelection) { p.focused = true },
		"unresolved":   func(p *pendingSelection) { p.member.Set.Inputs.Unknowns = []string{"unknown toolchain"} },
		"saved":        func(p *pendingSelection) { p.saved = true },
		"superseded":   func(p *pendingSelection) { p.member.Supersedes = "earlier-selection" },
		"later generation": func(p *pendingSelection) {
			ex := proto.CloneOf(p.member.Set.Execution)
			ex.Generation = 2
			p.member.Set.Execution = ex
		},
		"no execution": func(p *pendingSelection) { p.member.Set.Execution = nil },
		"empty digest": func(p *pendingSelection) {
			actual := proto.CloneOf(p.member.Set.Inputs.Actual)
			actual.Digest = ""
			p.member.Set.Inputs.Actual = actual
		},
		"unmeasured": func(p *pendingSelection) { p.member.Set.Inputs.Actual = nil },
		"optional obligation": func(p *pendingSelection) {
			p.member.Obligation = proto.CloneOf(p.member.Obligation)
			p.member.Obligation.GetObligation().Required = false
		},
		"no obligation": func(p *pendingSelection) { p.member.Obligation = nil },
		"receiver outside phase": func(p *pendingSelection) {
			receiver := proto.CloneOf(p.member.Set.Inputs.Receiver)
			receiver.Phase = "red"
			p.member.Set.Inputs.Receiver = receiver
		},
	} {
		edited := pending
		edit(&edited)
		if edited.onlyExecution(in) != nil {
			t.Errorf("took choice from model for %s", label)
		}
	}
	for label, edit := range map[string]func(*StageInventory){
		"optional binding":      func(in *StageInventory) { in.Binding.Scope.Required = false },
		"binding outside phase": func(in *StageInventory) { in.Binding.Scope.Phases = []string{"check", "claim"} },
		"binding with no phase": func(in *StageInventory) { in.Binding.Scope.Phases = nil },
	} {
		edited := in
		edit(&edited)
		if pending.onlyExecution(edited) != nil {
			t.Errorf("took choice from model for %s", label)
		}
	}
	// An optional sibling can still change whether these two share a run.
	in.Members = append(in.Members, cleanSharedMember("second", "other", p, pending.member.Set.Inputs.Actual, false))
	o := offers{d: ProofStageDriver{Runs: p.host, Scheduler: &setRecorder{}}, in: in, auth: p.auth,
		key: proof.StageKey{Stage: in.Binding.Stage}, out: make([]StageOutcome, 2), errs: make([]error, 2)}
	choices := o.prepareSelections(t.Context())
	o.wg.Wait()
	if len(choices) != 1 || choices[0].index != 1 || len(p.filed) != 1 || len(o.batch) != 1 {
		t.Error("file the forced row, hold its launch for the optional sibling")
	}
}

// TestOrdinarySelectionSampling: a forced run keeps every mandatory sampling requirement of its floor, obligation and
// binding. Only a model's explicit choice could relax one, and none is made here.
func TestOrdinarySelectionSampling(t *testing.T) {
	t.Parallel()
	for label, edit := range map[string]func(*StageInventory, *pendingSelection){
		"fresh binding": func(in *StageInventory, _ *pendingSelection) { in.Binding.Scope.Fresh = true },
		"fresh obligation": func(_ *StageInventory, p *pendingSelection) {
			p.member.Obligation = proto.CloneOf(p.member.Obligation)
			p.member.Obligation.GetObligation().Fresh = true
		},
		"independent floor": func(in *StageInventory, _ *pendingSelection) {
			in.Floor.Independent = []string{"ob"}
		},
	} {
		in, pending, p := ordinarySelectionInventory()
		edit(&in, &pending)
		in.Members[0] = pending.member
		got := pending.onlyExecution(in)
		if got == nil {
			t.Errorf("%s: a mandatory sample was left to a model", label)
			continue
		}
		auth := in.authority(p.auth, proof.StageKey{Stage: "release"}, pending.member, got)
		if !auth.Fresh || label == "independent floor" && !auth.Independent {
			t.Errorf("%s: forced execution dropped mandatory sampling: %+v", label, auth)
		}
	}
}

func TestWriterPriorFenceInDecision(t *testing.T) {
	t.Parallel()
	in, _, p := ordinarySelectionInventory()
	in.Binding.Checks = []proof.BoundCheck{{Phase: "green"}}
	p.host.Ledger = unavailableWriterRegistration{p}
	d := ProofStageDriver{Runs: p.host}
	if err := d.populatePriors(t.Context(), p.auth, in, nil); err != nil {
		t.Fatal(err)
	}
	row := pendingSelection{member: in.Members[0]}
	if got := row.onlyExecution(in); got.GetAction() != string(kinds.ActRun) ||
		!strings.Contains(got.GetReason(), "unreadable registration") {
		t.Fatalf("missing fresh run and reason: %v", got)
	}
	row.member.Obligation.GetObligation().Required = false
	choice := d.selection(p.auth, p.auth.Access.Stage, in, row.member, "optional", "", &StageOutcome{})
	if !slices.Contains(choice.judgment.Request.GetRequest().GetSelection().Risks, "unreadable registration") {
		t.Fatal("selection judge was not told why earlier evidence is unavailable")
	}
}

type unavailableWriterRegistration struct{ ProofRunLedger }

func (unavailableWriterRegistration) StagePriors(
	ctx context.Context,
	_ proof.RunAuthority,
	_ map[string]proof.ResolvedInputs,
	_ []proof.StageProgress,
	_ map[string]proof.CheckProducer,
) (proof.PriorOffers, error) {
	return proof.PriorOffers{Unavailable: "unreadable registration"}, ctx.Err()
}
