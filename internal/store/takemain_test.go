package store

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
)

// The commits the take main tests move claimEpic between: the merge of origin's commit into the stored base, and
// origin's commit.
const (
	takeMerge  = "5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d"
	takeOrigin = "6e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6e"
)

// mainTakesOf returns the take main requests of claimEpic, failing the test on error.
func mainTakesOf(t *testing.T, s *Store) []MainTake {
	t.Helper()
	takes, err := s.MainTakes(context.Background(), claimEpic)
	if err != nil {
		t.Fatalf("MainTakes: %v", err)
	}
	return takes
}

// takingMain reports whether claimEpic holds a take main request that is not settled, failing the test on error.
func takingMain(t *testing.T, s *Store) bool {
	t.Helper()
	taking, err := s.EpicsTakingMain(context.Background())
	if err != nil {
		t.Fatalf("EpicsTakingMain: %v", err)
	}
	return taking[claimEpic]
}

// startTakeMainRun asks claimEpic to take main as the owner and starts the run of the request, at attempt 0.
func startTakeMainRun(t *testing.T, s *Store) MainTake {
	t.Helper()
	ctx := context.Background()
	err := s.TakeMain(ctx, claimEpic, "main holds the new gate script", Maker{By: MakerOwner}, claimedAt())
	if err != nil {
		t.Fatalf("TakeMain: %v", err)
	}
	takes := mainTakesOf(t, s)
	take := takes[len(takes)-1]
	runs := []NodeRun{{Path: take.Path, ID: "id-take-main", Node: TakeMainKind, Kind: TakeMainKind}}
	if err := s.StartNodes(ctx, claimEpic, runs, nil, claimedAt()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	return take
}

func TestTakeMainRecordsTheRequestAndADecisionByItsMaker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	maker := Maker{By: MakerConversation, Session: "session-take-main"}

	if err := s.TakeMain(ctx, claimEpic, "main holds the new gate script", maker, claimedAt()); err != nil {
		t.Fatalf("TakeMain: %v", err)
	}

	want := []MainTake{{Seq: 1, Path: "M1/take_main", Created: claimedAt()}}
	if got := mainTakesOf(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("take main requests = %+v, want %+v", got, want)
	}
	epic := closeRow(t, s, claimEpic)
	last := epic.Decisions[len(epic.Decisions)-1]
	if last.ID != "take-main:1" || last.Text != "take main: main holds the new gate script" || last.Maker != maker {
		t.Errorf("decision = %+v, want take-main:1 with the reason, made by %+v", last, maker)
	}
	if !takingMain(t, s) {
		t.Error("EpicsTakingMain does not list the epic, whose request has no run yet")
	}
	flow, err := s.EpicFlow(ctx, claimEpic)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	if !reflect.DeepEqual(flow.Takes, want) {
		t.Errorf("EpicFlow takes = %+v, want %+v", flow.Takes, want)
	}
}

func TestTakeMainRefusesFinalAndReleasePhasesAndWritesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	refusals := map[string]string{
		"released":         "a final phase",
		"done":             "a final phase",
		"closed_abandoned": "a final phase",
		"releasing":        "its release merges origin's default branch into its candidate itself",
		"stopped":          "its release merges origin's default branch into its candidate itself",
		"verifying":        "its release merges origin's default branch into its candidate itself",
	}
	for phase, want := range refusals {
		if _, err := s.fixtureExec(ctx, `UPDATE epics SET phase = $1 WHERE id = $2`, phase, claimEpic); err != nil {
			t.Fatalf("set phase %s: %v", phase, err)
		}
		before := kickRows(t, s)
		err := s.TakeMain(ctx, claimEpic, "main moved", Maker{By: MakerOwner}, claimedAt())
		var refusal RefusalError
		if !errors.As(err, &refusal) || !strings.Contains(string(refusal), want) ||
			!strings.Contains(string(refusal), "is "+phase) {
			t.Errorf("TakeMain in phase %s err = %v, want a refusal that names the phase and says %q", phase, err, want)
		}
		if got := kickRows(t, s); !reflect.DeepEqual(got, before) {
			t.Errorf("rows after TakeMain refused in phase %s = %v, want %v", phase, got, before)
		}
		if got := mainTakesOf(t, s); len(got) != 0 {
			t.Errorf("take main requests after a refusal in phase %s = %+v, want none", phase, got)
		}
	}
}

func TestPlannerTakeMainActionRecordsTheRequest(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))

	answerPark(t, s, EpicActionInput{Kind: ActionTakeMain, Reason: "main holds the new gate script"})

	if got := mainTakesOf(t, s); len(got) != 1 || got[0].Path != TakeMainPath(1) {
		t.Errorf("take main requests = %+v, want one at %s", got, TakeMainPath(1))
	}
	epic := closeRow(t, s, claimEpic)
	last := epic.Decisions[len(epic.Decisions)-1]
	if last.Text != "planner take main: main holds the new gate script" || last.Maker.By != MakerOrreryd {
		t.Errorf("decision = %+v, want the planner's take main with its reason, made by orreryd", last)
	}
}

func TestEndTakeMainMovesTheBaseAndTheStoredBaseInOneWrite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	take := startTakeMainRun(t, s)
	from := closeRow(t, s, claimEpic).StoredBase

	end := TakeMainEnd{
		Path: take.Path, Outcome: "passed", Output: "merged", From: from, Merge: takeMerge, Origin: takeOrigin,
		Trigger: &NodeTrigger{ID: "workflow:took-main", Cause: "take main passed: merged"},
		Tell:    "take main passed: merged",
	}
	if err := s.EndTakeMain(ctx, claimEpic, end, completedAt()); err != nil {
		t.Fatalf("EndTakeMain: %v", err)
	}

	epic := closeRow(t, s, claimEpic)
	if epic.Base != takeOrigin || epic.StoredBase != takeMerge || epic.Candidate != "" {
		t.Errorf("epic base %q stored base %q candidate %q, want base %s, stored base %s and no candidate",
			epic.Base, epic.StoredBase, epic.Candidate, takeOrigin, takeMerge)
	}
	if takingMain(t, s) {
		t.Error("EpicsTakingMain lists the epic after its run ended")
	}
	if got := pendingCauses(t, s); !slices.Contains(got, "take main passed: merged") {
		t.Errorf("pending triggers = %v, want the take main trigger among them", got)
	}
	tells := rowsOf(t, s.db.DB, "epic_tells")
	if len(tells) != 1 || !slices.Contains(tells[0], any("take main passed: merged")) ||
		!slices.Contains(tells[0], any(string(TellSteerer))) {
		t.Errorf("tells = %v, want the take main tell for the steerer", tells)
	}
	// A repeat of the end changes nothing: the run is no longer running.
	end.Merge, end.Origin = takeOrigin, takeMerge
	if err := s.EndTakeMain(ctx, claimEpic, end, completedAt()); err != nil {
		t.Fatalf("EndTakeMain again: %v", err)
	}
	if again := closeRow(t, s, claimEpic); again.Base != takeOrigin || again.StoredBase != takeMerge {
		t.Errorf("a repeated end moved the epic to base %q stored base %q", again.Base, again.StoredBase)
	}
}

func TestEndTakeMainFailedMovesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	take := startTakeMainRun(t, s)
	before := closeRow(t, s, claimEpic)

	end := TakeMainEnd{
		Path: take.Path, Outcome: "failed", Output: "Done gate check failed", From: before.StoredBase,
		Merge: takeMerge, Origin: takeOrigin,
		Trigger: &NodeTrigger{ID: "workflow:took-main", Cause: "take main failed: Done gate check failed"},
	}
	if err := s.EndTakeMain(ctx, claimEpic, end, completedAt()); err != nil {
		t.Fatalf("EndTakeMain: %v", err)
	}

	epic := closeRow(t, s, claimEpic)
	if epic.Base != before.Base || epic.StoredBase != before.StoredBase {
		t.Errorf("epic base %q stored base %q after a failed end, want %q and %q unmoved",
			epic.Base, epic.StoredBase, before.Base, before.StoredBase)
	}
	if takingMain(t, s) {
		t.Error("EpicsTakingMain lists the epic after its run ended failed")
	}
	if got := pendingCauses(t, s); !slices.Contains(got, "take main failed: Done gate check failed") {
		t.Errorf("pending triggers = %v, want the failure among them", got)
	}
}

// A sibling that changes after the merge registered its proof gives the attempt inputs it cannot register. The
// attempt's own registration is still found, still inspectable under its own key, and belongs to no other attempt or
// merge.
func TestTakeMainProofReturnsTheAttemptsRegistration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f, auth, spec, binding := stageFixture(t)
	spec.Task, spec.Slot, spec.TaskVersion, spec.Try = "", nil, 0, 0
	spec.Node, spec.Attempt, spec.Round, spec.Generation, spec.Provisional = TakeMainPath(1), 2, 3, 4, true
	spec.Candidate = takeMerge
	proofExec(t, f.store, `INSERT INTO epic_node_runs(epic,path,id,node,kind,state,attempt,round,mark,revision)
 VALUES ($1,$2,'id',$3,$3,'running',2,3,4,$4)`, spec.Change, spec.Node, TakeMainKind, spec.Candidate)
	if _, err := f.store.TakeMainProof(ctx, spec); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("TakeMainProof before any registration err = %v, want stale", err)
	}
	key, err := f.store.PrepareStage(ctx, auth, spec, binding)
	if err != nil {
		t.Fatal(err)
	}

	changed := spec
	changed.InputDigest = "a sibling task was accepted"
	if _, err = f.store.PrepareStage(ctx, auth, changed, binding); !errors.Is(err, ErrStageRegistrationConflict) {
		t.Fatalf("PrepareStage with changed inputs err = %v, want the registration conflict", err)
	}
	held, err := f.store.TakeMainProof(ctx, changed)
	if err != nil || !reflect.DeepEqual(held, spec) {
		t.Fatalf("TakeMainProof = %+v, %v, want the registered %+v", held, err, spec)
	}
	if again, prepErr := f.store.PrepareStage(ctx, auth, held, binding); prepErr != nil || again != key {
		t.Errorf("PrepareStage of the held registration = %v, %v, want its own key", again, prepErr)
	}
	if _, err = f.store.InspectDelivery(ctx, auth, key.Activation); err != nil {
		t.Errorf("InspectDelivery of the held registration: %v", err)
	}

	for name, mutate := range map[string]func(*proof.ActivationSpec){
		"attempt":    func(s *proof.ActivationSpec) { s.Attempt++ },
		"merge":      func(s *proof.ActivationSpec) { s.Candidate = takeOrigin },
		"request":    func(s *proof.ActivationSpec) { s.Node = TakeMainPath(2) },
		"agreement":  func(s *proof.ActivationSpec) { s.Effective.Version++ },
		"actor":      func(s *proof.ActivationSpec) { s.Actor += "2" },
		"authority":  func(s *proof.ActivationSpec) { s.Authority += "2" },
		"resolution": func(s *proof.ActivationSpec) { s.ResolutionDigest += "2" },
		"policy":     func(s *proof.ActivationSpec) { s.PolicyDigest += "2" },
		"base":       func(s *proof.ActivationSpec) { s.ExecutionBase = takeOrigin },
		"repository": func(s *proof.ActivationSpec) { s.Repository += "2" },
		"scope":      func(s *proof.ActivationSpec) { s.Composition = &proof.Composition{Tasks: []int64{23}} },
	} {
		other := changed
		mutate(&other)
		if _, err = f.store.TakeMainProof(ctx, other); !errors.Is(err, proof.ErrStale) {
			t.Errorf("TakeMainProof of another %s err = %v, want stale", name, err)
		}
	}
	if err = f.store.InvalidateStage(ctx, auth, key.Activation, "withdrawn"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.TakeMainProof(ctx, changed); !errors.Is(err, proof.ErrStale) {
		t.Errorf("TakeMainProof of a retired registration err = %v, want stale", err)
	}
}

func TestEndTakeMainOnAMovedStoredBaseWritesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	take := startTakeMainRun(t, s)
	before := closeRow(t, s, claimEpic)

	end := TakeMainEnd{
		Path: take.Path, Outcome: "passed", Output: "merged", From: takeOrigin, Merge: takeMerge, Origin: takeOrigin,
	}
	err := s.EndTakeMain(ctx, claimEpic, end, completedAt())
	if err == nil || !strings.Contains(err.Error(), "is no longer "+takeOrigin) {
		t.Fatalf("EndTakeMain from a stored base the epic does not hold err = %v, want it to say so", err)
	}
	epic := closeRow(t, s, claimEpic)
	if epic.Base != before.Base || epic.StoredBase != before.StoredBase {
		t.Errorf("epic base %q stored base %q, want %q and %q unmoved", epic.Base, epic.StoredBase, before.Base,
			before.StoredBase)
	}
	if !takingMain(t, s) {
		t.Error("the run ended although its write was refused")
	}
}
