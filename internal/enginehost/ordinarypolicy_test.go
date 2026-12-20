package enginehost

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// ordinaryFixtureBlobs serves the private Journey project's reviewed files at any commit.
type ordinaryFixtureBlobs map[string]string

func (f ordinaryFixtureBlobs) ReadProofBlob(_ context.Context, _, _, _, path string) (string, []byte, bool, error) {
	data, ok := f[path]
	if !ok {
		return "", nil, false, nil
	}
	return "blob " + path, []byte(data), true, nil
}

// ordinaryFixture is the private Journey's own agreement and reviewed policy, read as the epic service reads them:
// the Director's proposed contract, the declaration pinned from the project files and the checked stage policy.
func ordinaryFixture(t *testing.T) (store.ChangeRow, []proof.StageBinding) {
	t.Helper()
	var body []byte
	captured := errors.New("agreement captured")
	call := func(input []byte, argv ...string) ([]byte, error) {
		if len(argv) > 0 && argv[0] == "tee" {
			body = slices.Clone(input)
			return nil, captured
		}
		return nil, nil
	}
	proposeErr := director.Propose(t.Context(), call, "repo", "host", time.Unix(0, 0))
	if body == nil {
		t.Fatalf("the private Director proposed no agreement: %v", proposeErr)
	}
	var contract enginev1.EpicContract
	if err := protojson.Unmarshal(body, &contract); err != nil {
		t.Fatalf("decode the private agreement: %v", err)
	}
	row := epicRowOf(&contract, nil, "base", store.EpicWorkflow{}, time.Unix(0, 0))
	files := ordinaryFixtureBlobs(project.Files())
	pin, err := proof.Resolve(t.Context(), files, proof.ResolveRequest{
		Repository: "repo", Host: "host", Base: "base", Authority: "reviewed execution contract " + row.ID,
	})
	if err != nil || pin == nil {
		t.Fatalf("pin the private declaration: %v", err)
	}
	stages, err := proof.PinStages(pin, "blob "+proof.StagePolicyPath, []byte(files[proof.StagePolicyPath]))
	if err != nil {
		t.Fatalf("pin the private stage policy: %v", err)
	}
	policy, err := stages.Policy(pin)
	if err != nil {
		t.Fatalf("check the private stage policy: %v", err)
	}
	row.ProofPin, row.ProofStages = pin, stages
	if len(row.Requirements) != 1 {
		t.Fatalf("the private agreement has %d requirements, want 1", len(row.Requirements))
	}
	return row, policy.Bindings
}

// ordinaryCopy lets a case edit requirements and obligations without touching the fixture.
func ordinaryCopy(row store.ChangeRow) store.ChangeRow {
	row.Requirements = slices.Clone(row.Requirements)
	if row.ProofPin != nil {
		pin := *row.ProofPin
		pin.Effective.Obligations = slices.Clone(pin.Effective.Obligations)
		row.ProofPin = &pin
	}
	return row
}

func ordinaryBinding(t *testing.T, bindings []proof.StageBinding, stage string) int {
	t.Helper()
	i := slices.IndexFunc(bindings, func(b proof.StageBinding) bool { return b.Stage == stage })
	if i < 0 {
		t.Fatalf("the private policy binds no %s stage", stage)
	}
	return i
}

func ordinaryObligation(t *testing.T, row store.ChangeRow, phase string) int {
	t.Helper()
	i := slices.IndexFunc(row.ProofPin.Effective.Obligations, func(o proof.Obligation) bool {
		return slices.Contains(o.Scope.Phases, phase)
	})
	if i < 0 {
		t.Fatalf("the private declaration has no %s obligation", phase)
	}
	return i
}

func ordinaryCovered(row store.ChangeRow, bindings []proof.StageBinding) bool {
	return validateCoverage(row, bindings) == nil
}

// TestOrdinaryPolicy: the private Journey's own agreement and reviewed policy are supported.
func TestOrdinaryPolicy(t *testing.T) {
	t.Parallel()
	row, bindings := ordinaryFixture(t)
	if !ordinaryCovered(row, bindings) {
		t.Fatal("refused the private Journey's own agreement and reviewed policy")
	}
	second := ordinaryCopy(row)
	extra := second.Requirements[0]
	extra.ID = "R2"
	second.Requirements = append(second.Requirements, extra)
	if !ordinaryCovered(second, bindings) {
		t.Error("refused a second pre-release verifier test")
	}
	none := ordinaryCopy(row)
	none.Requirements = nil
	if ordinaryCovered(none, bindings) {
		t.Error("accepted an agreement with no requirement")
	}
	unpinned := ordinaryCopy(row)
	unpinned.ProofPin = nil
	if ordinaryCovered(unpinned, bindings) {
		t.Error("accepted an agreement with no pinned declaration")
	}
}

func TestNamedDeliveryArtifacts(t *testing.T) {
	t.Parallel()
	row, _ := ordinaryFixture(t)
	item := &row.Requirements[0].Item
	item.Artifacts = []string{"out/report.txt", "card.png"}
	for _, kind := range []evidence.Kind{evidence.KindTest, evidence.KindCapture} {
		item.Kind = kind
		if kind == evidence.KindCapture {
			item.Tests = nil
		}
		if err := ValidateDeliveryPolicy(row); err != nil {
			t.Errorf("refused reviewed %s with named outputs: %v", kind, err)
		}
	}
}

// A verifier must have a runnable command and an inspectable result before release.
func TestOrdinaryPolicyRequirements(t *testing.T) {
	t.Parallel()
	row, bindings := ordinaryFixture(t)
	for label, edit := range map[string]func(*evidence.Item){
		"missing capture": func(i *evidence.Item) { i.Capture = nil },
		"missing tests":   func(i *evidence.Item) { i.Tests = nil },
		"capture kind":    func(i *evidence.Item) { i.Kind, i.Tests = evidence.KindCapture, nil },
		"supplied kind": func(i *evidence.Item) {
			i.Kind, i.Capture, i.Limit, i.Tests = evidence.KindSupplied, nil, 0, nil
			i.Supplied = []string{"notes.md"}
		},
		"no kind":       func(i *evidence.Item) { i.Kind = "" },
		"after release": func(i *evidence.Item) { i.AfterRelease = true },
		"named judge":   func(i *evidence.Item) { i.Judge = "judge" },
		"no judge":      func(i *evidence.Item) { i.Judge = "" },
		"escape":        func(i *evidence.Item) { i.Artifacts = []string{"../out"} },
		"duplicate":     func(i *evidence.Item) { i.Artifacts = []string{"out", "out"} },
		"supplied file": func(i *evidence.Item) { i.Supplied = []string{"notes.md"} },
	} {
		changed := ordinaryCopy(row)
		edit(&changed.Requirements[0].Item)
		if ordinaryCovered(changed, bindings) {
			t.Errorf("accepted a requirement with %s", label)
		}
	}
	mixed := ordinaryCopy(row)
	other := mixed.Requirements[0]
	other.ID, other.Item.Judge = "R2", "judge"
	mixed.Requirements = append(mixed.Requirements, other)
	if ordinaryCovered(mixed, bindings) {
		t.Error("accepted a second requirement with its own named judge")
	}
}

// TestOrdinaryPolicyObligations: before publication and at fulfillment the reviewer judges a required claim and a
// required check, and every other required obligation is judged where the controller drives it.
func TestOrdinaryPolicyObligations(t *testing.T) {
	t.Parallel()
	row, bindings := ordinaryFixture(t)
	for _, phase := range []string{"claim", "check"} {
		for label, edit := range map[string]func(*store.ChangeRow, int){
			"optional": func(r *store.ChangeRow, i int) {
				r.ProofPin.Effective.Obligations[i].Scope.Required = false
			},
			"after release": func(r *store.ChangeRow, i int) {
				r.ProofPin.Effective.Obligations[i].Scope.AfterRelease = true
			},
			"missing": func(r *store.ChangeRow, i int) {
				r.ProofPin.Effective.Obligations = slices.Delete(r.ProofPin.Effective.Obligations, i, i+1)
			},
		} {
			changed := ordinaryCopy(row)
			edit(&changed, ordinaryObligation(t, changed, phase))
			if ordinaryCovered(changed, bindings) {
				t.Errorf("accepted a %s %s obligation", label, phase)
			}
		}
	}
	// A binding selects an obligation's first phase it names, so this claim would be judged only as a check.
	combined := ordinaryCopy(row)
	claim := ordinaryObligation(t, combined, "claim")
	combined.ProofPin.Effective.Obligations[claim].Scope.Phases = []string{"check", "claim"}
	if ordinaryCovered(combined, bindings) {
		t.Error("accepted a claim judged only as a check")
	}
	lint := proof.Obligation{
		ID: "lint", Recipe: "greeting", Scope: proof.Scope{Required: true, Phases: []string{"lint"}},
	}
	with := func(ob proof.Obligation) store.ChangeRow {
		changed := ordinaryCopy(row)
		changed.ProofPin.Effective.Obligations = append(changed.ProofPin.Effective.Obligations, ob)
		return changed
	}
	lintAt := func(stages ...string) []proof.StageBinding {
		out := slices.Clone(bindings)
		for i := range out {
			if slices.Contains(stages, out[i].Stage) {
				out[i].Scope.Phases = append(slices.Clone(out[i].Scope.Phases), "lint")
			}
		}
		return out
	}
	if ordinaryCovered(with(lint), bindings) {
		t.Error("accepted a required obligation no delivery boundary judges")
	}
	if ordinaryCovered(with(lint), lintAt(fulfillmentStage)) {
		t.Error("accepted a pre-release obligation judged only after publication")
	}
	if !ordinaryCovered(with(lint), lintAt("release", fulfillmentStage)) {
		t.Error("refused a required obligation judged at both boundaries")
	}
	later := lint
	later.Scope.AfterRelease = true
	if !ordinaryCovered(with(later), lintAt(fulfillmentStage)) {
		t.Error("refused an after-release obligation judged at fulfillment")
	}
	if ordinaryCovered(with(later), bindings) {
		t.Error("accepted an after-release obligation never judged at fulfillment")
	}
	optional := lint
	optional.Scope.Required = false
	if !ordinaryCovered(with(optional), bindings) {
		t.Error("refused an optional obligation the policy leaves unbound")
	}
}

// TestOrdinaryPolicyBindings requires separate candidate and fulfillment judgments, even with task checks.
func TestOrdinaryPolicyBindings(t *testing.T) {
	t.Parallel()
	row, bindings := ordinaryFixture(t)
	release := bindings[ordinaryBinding(t, bindings, "release")]
	fulfillment := bindings[ordinaryBinding(t, bindings, fulfillmentStage)]
	task := proof.StageBinding{
		Stage: "task", Gate: "check", Scope: proof.Scope{Required: true, Phases: []string{"check", "claim"}},
	}
	for label, set := range map[string][]proof.StageBinding{
		"no binding":           nil,
		"release only":         {release},
		"fulfillment only":     {fulfillment},
		"two releases":         {release, release},
		"repeated fulfillment": {release, fulfillment, fulfillment},
		"undriven stage":       {release, fulfillment, task},
	} {
		if ordinaryCovered(row, set) {
			t.Errorf("accepted %s", label)
		}
	}
	for label, edit := range map[string]func(*proof.StageBinding){
		"optional":    func(b *proof.StageBinding) { b.Scope.Required = false },
		"claims only": func(b *proof.StageBinding) { b.Scope.Phases = []string{"claim"} },
		"checks only": func(b *proof.StageBinding) { b.Scope.Phases = []string{"check"} },
		"gated":       func(b *proof.StageBinding) { b.Gate = "check" },
		"composition check": func(b *proof.StageBinding) {
			b.Checks = []proof.BoundCheck{{Name: "check", Phase: "check", Argv: []string{"scripts/check"}, Limit: 60}}
		},
	} {
		for _, stage := range []string{"release", fulfillmentStage} {
			changed := slices.Clone(bindings)
			edit(&changed[ordinaryBinding(t, changed, stage)])
			if ordinaryCovered(row, changed) {
				t.Errorf("accepted %s %s binding", label, stage)
			}
		}
	}
	deferred := slices.Clone(bindings)
	deferred[ordinaryBinding(t, deferred, "release")].Scope.AfterRelease = true
	if ordinaryCovered(row, deferred) {
		t.Error("accepted release review deferred past publication")
	}
}

func TestNamedOutputsNeedClaimDiscovery(t *testing.T) {
	t.Parallel()
	row, bindings := ordinaryFixture(t)
	row.Requirements[0].Item.Artifacts = []string{"card.png"}
	ob := ordinaryObligation(t, row, "claim")
	row.ProofPin.Effective.Obligations[ob].Recipe = row.ProofPin.Effective.Obligations[ordinaryObligation(t, row, "check")].Recipe
	if ordinaryCovered(row, bindings) {
		t.Fatal("accepted check-only reporter for a required capture")
	}
}
