package interpret

import (
	"reflect"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

const supportTestFile = "internal/a/support_test.go"

// assignedWith accepts the world's epic as a Change directly assigned to one Engineer, whose task holds R1's test and
// support.
func assignedWith(support evidence.Item) integrateOption {
	return func(o *integrateOptions) {
		o.create = func(t *testing.T, s *store.Store, row store.ChangeRow) {
			t.Helper()
			row.Workflow = planBuildPin()
			// The pinned policy proves at release only, so integration owes no composition proof.
			pin, err := proof.Resolve(t.Context(), releaseDeclaration{}, proof.ResolveRequest{
				Repository: row.Repository, Base: row.Base, Authority: "reviewed",
			})
			if err != nil {
				t.Fatal(err)
			}
			stages, err := proof.PinStages(pin, "policy",
				[]byte("version=1\n[[bindings]]\nstage='release'\nscope={phases=['candidate'],required=true}\n"))
			if err != nil {
				t.Fatal(err)
			}
			row.ProofPin, row.ProofStages = pin, stages
			spec := &enginev1.EpicContract{
				Id: row.ID, Title: row.Title, Repository: row.Repository,
				Assignment: &enginev1.EngineerAssignment{
					Writer: "implementer", WriterReason: "One small change.", Gate: "check",
					Files:              []string{reproTestFile, supportTestFile},
					AdditionalEvidence: []*enginev1.EvidenceItem{testItemMessage(support)},
				},
			}
			for _, requirement := range row.Requirements {
				spec.Requirements = append(spec.Requirements, &enginev1.EpicRequirement{
					Id: requirement.ID, Text: requirement.Text, Item: testItemMessage(requirement.Item),
				})
			}
			body, err := protojson.Marshal(spec)
			if err != nil {
				t.Fatal(err)
			}
			beginDelivery(t, s, `[{"id":"R1","text":"Runner"}]`, &v1.DeliveryPlan{Changes: []*v1.DeliveryChange{{
				Id: row.ID, Title: row.Title, Repository: row.Repository, Base: row.Base, Target: "main",
				Workflow: row.Workflow.Name, Owns: []string{"R1"}, Reason: "Ships alone", Specification: string(body),
			}}}, []store.ChangeRow{row})
		}
	}
}

// testItemMessage is the specification's form of a test item.
func testItemMessage(item evidence.Item) *enginev1.EvidenceItem {
	return &enginev1.EvidenceItem{
		Kind: string(item.Kind), Capture: item.Capture, Limit: item.Limit, Judge: item.Judge,
		Conclusion: item.Conclusion, Tests: item.Tests,
	}
}

// requireWitness fails unless the evidence of the one comparison task reads the outputs of the run at path in order.
func (w *integrateWorld) requireWitness(path string, outputs ...string) {
	w.t.Helper()
	flow, err := w.s.EpicFlow(w.t.Context(), runEpic)
	if err != nil {
		w.t.Fatal(err)
	}
	witness, err := kinds.OrdinaryWitness(flowRows(flow))
	if err != nil {
		w.t.Fatal(err)
	}
	tasks := witness.Tasks
	if len(tasks) != 1 {
		w.t.Fatalf("comparison tasks = %+v, want T1", tasks)
	}
	for pos, output := range outputs {
		got, witnessErr := witness.ComparisonWitness(tasks[0], pos)
		if witnessErr != nil || got.Stderr != output || got.Path != path {
			w.t.Errorf("%s position %d = %+v, %v; want the output %q", path, pos, got, witnessErr, output)
		}
	}
}

// TestSupplementaryReproductionUsesItsOwnOverlay: a directly assigned task's supporting test runs on an overlay that
// takes only its own test file from the candidate, at the epic's base for the batch and at the incoming base for a merge.
func TestSupplementaryReproductionUsesItsOwnOverlay(t *testing.T) {
	t.Parallel()
	support := reproRequirements()[0].Item
	support.Capture, support.Tests, support.Limit = []string{"scripts/support"}, []string{supportTestFile}, 30
	world := newReproWorld(t, assignedWith(support))
	w := takeWorld{integrateWorld: world, origin: mergeRemote(t, world.repo)}
	w.mergeIdentity()
	w.runner.stateDir = t.TempDir()
	if epic := epicOf(t, w.s); !epic.DirectAssignment() || len(epic.Turns) != 0 {
		t.Fatalf("accepted tasks %+v and turns %+v, want only the direct assignment", epic.Tasks, epic.Turns)
	}
	built := w.commit(w.commit(w.base, reproTestFile, "one\n"), supportTestFile, "two\n")
	w.pass()
	w.accept(1, w.base, built)
	w.pass()

	reproduced := func(path, base, files string) {
		t.Helper()
		w.endGate(path, 0, "")
		ran := len(w.fakes.checks.calls)
		w.pass()
		if got := len(w.fakes.checks.calls) - ran; got != 2 {
			t.Fatalf("%s ran %d checks, want R1's and the supporting test's", path, got)
		}
		check := w.fakes.checks.calls[ran+1]
		want := store.NodeCheck{
			ID: workID(t, w.s, path, "repro T1 evidence 1"), Epic: runEpic, Path: path, Revision: check.Revision,
			Argv: support.Capture, Limit: support.Limit,
		}
		if !reflect.DeepEqual(check, want) {
			t.Errorf("supporting check = %+v, want %+v", check, want)
		}
		if parent := w.git("rev-parse", check.Revision+"^"); parent != base {
			t.Errorf("overlay parent = %s, want %s", parent, base)
		}
		if got := w.git("ls-tree", "-r", "--name-only", check.Revision); got != files {
			t.Errorf("overlay files = %q, want %q", got, files)
		}
		nodeEndCheck(t, w.s, workID(t, w.s, path, "repro R1"), 1, "primary at "+path)
		nodeEndCheck(t, w.s, check.ID, 1, "supporting at "+path)
		w.pass()
		w.requireWitness(path, "primary at "+path, "supporting at "+path)
	}
	reproduced("plan/candidate/integrate", w.base, "README\n"+supportTestFile)
	origin := mergeOriginCommit(t, w.origin, "main.go")
	w.ask()
	w.pass()
	reproduced(takePath, origin, "README\n"+supportTestFile+"\nmain.go")
}
