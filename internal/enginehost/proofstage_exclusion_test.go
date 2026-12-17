package enginehost

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// uncertainGap is the batch uncertainty a measured reader exclusion carries when
// discovery ruled out every member: the manifest has no coverage to run.
const uncertainGap = "incomplete tree or coverage"

// exclusionCommit is the base and candidate every member of the stage shares.
const exclusionCommit = "1111111111111111111111111111111111111111"

// The verifier proposes inapplicable for the excluded reader, but leaves the
// batch uncertainty in its answer. That proposal is not a clean exclusion.
const (
	exclusionBatch = `{"status":"done","reason":"inventory","uncertainties":[],"choices":[` +
		`{"index":1,"action":"inapplicable","reason":"measured manifest rules out the reader","observation":"","basis":"measured manifest","uncertainties":["incomplete tree or coverage"]},` +
		`{"index":2,"action":"run","reason":"sibling reader is measured and must run","observation":"","basis":"","uncertainties":[]}]}`
	exclusionFocusedUncertain = `{"status":"done","action":"inapplicable","reason":"still excluded by the manifest","observation":"","basis":"measured manifest","uncertainties":["incomplete tree or coverage"]}`
	exclusionFocusedClean     = `{"status":"done","action":"inapplicable","reason":"measured manifest excludes the reader","observation":"","basis":"measured manifest","uncertainties":[]}`
)

// exclusionScript answers each judgment from its own queue: one batch answer for a
// whole inventory and one answer per single judgment, in order.
type exclusionScript struct {
	*stageProbe
	batch, single []string
}

func (p *exclusionScript) Start(ctx context.Context, start StepStart) (string, error) {
	id, err := p.stageProbe.Start(ctx, start)
	if err != nil {
		return "", err
	}
	queue := &p.single
	if strings.Contains(start.Schema, `"choices"`) {
		queue = &p.batch
	}
	if len(*queue) == 0 {
		return "", proof.ErrUnavailable
	}
	p.answer, *queue = (*queue)[0], (*queue)[1:]
	return id, nil
}

// exclusionFiling records completed stage progress and nothing else.
type exclusionFiling struct {
	proof.StageService
	done []proof.StageProgress
}

func (f *exclusionFiling) CompleteStage(_ context.Context, _ proof.RunAuthority, p proof.StageProgress) error {
	f.done = append(f.done, p)
	return nil
}

type exclusionRig struct {
	replay *proofReplay
	key    proof.StageKey
	in     StageInventory
	model  *exclusionScript
	filing *exclusionFiling
	driver ProofStageDriver
}

func newExclusionRig(t *testing.T, batch, single []string) exclusionRig {
	t.Helper()
	replay := newProofReplay()
	model := &exclusionScript{
		stageProbe: &stageProbe{offers: map[string]proof.RunAuthority{}},
		batch:      batch,
		single:     single,
	}
	replay.host.Services.Model = ProofModel{
		Steps:  model,
		Reader: model,
		Access: replay.auth.Access,
		Start:  StepStart{Epic: "yes", Caller: store.EpicCaller{Session: "session"}},
	}
	activation, err := proof.FreezeActivation(
		proof.ActivationSpec{Actor: "session", Authority: "pin", Change: "yes", Node: "sync", Candidate: "tip"},
	)
	if err != nil {
		t.Fatal(err)
	}
	key := proof.StageKey{Activation: activation, Stage: "sync"}
	excluded := excludedMember(t, replay, "excluded")
	sibling := stageFixture("sibling", replay)
	sibling.Set.Inputs.Receiver.Scope.Base, sibling.Set.Inputs.Receiver.Scope.Candidate = exclusionCommit, exclusionCommit
	in := StageInventory{
		Binding: proof.StageBinding{Stage: key.Stage, Scope: proof.Scope{Phases: []string{"green"}}},
		Members: []StageMember{excluded, sibling},
	}
	if !readerExcluded(replay.auth, in, excluded) {
		t.Fatal("fixture is not a measured reader exclusion")
	}
	filing := &exclusionFiling{}
	return exclusionRig{
		replay: replay,
		key:    key,
		in:     in,
		model:  model,
		filing: filing,
		driver: ProofStageDriver{Runs: replay.host, Scheduler: model, StageService: filing},
	}
}

// excludedMember is a reader the sealed manifest rules out. Discovery found no
// members, so the manifest carries the uncertainty the verifier must confront.
func excludedMember(t *testing.T, replay *proofReplay, id string) StageMember {
	t.Helper()
	commit := exclusionCommit
	ex, result := legacyEmptyReport(t, commit)
	canonical, err := ex.selection(result, result.Manifest.Tree)
	if err != nil {
		t.Fatal(err)
	}
	view := proto.CloneOf(canonical)
	view.Coverage.Kind, view.Coverage.Basis = "green", commit
	view.Coverage.Members = nil
	view.Coverage.Gaps = []string{uncertainGap}
	view.SelectionBases = append(view.SelectionBases, &v1.ProofRecord_Input{
		Name:       "done",
		State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
		Identity:   "not applicable",
		Sha256:     sha256Hex("not applicable"),
		Provenance: "reader exclusion",
	})
	seal(t, view)
	m := stageFixture(id, replay)
	c := m.Set.Inputs.Receiver
	c.Scope.Base, c.Scope.Candidate = commit, commit
	m.Set.Inputs.Actual = view
	m.Set.Inputs.Unknowns = []string{uncertainGap}
	return m
}

// An uncertain exclusion is neither scheduled nor credited. The excluded reader
// is returned as outstanding for the planner, and its sibling still runs.
func TestUncertainReaderExclusionIsNotScheduledOrCredited(t *testing.T) {
	t.Parallel()
	rig := newExclusionRig(t, []string{exclusionBatch}, []string{exclusionFocusedUncertain})
	out, err := rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in)
	if !errors.Is(err, proof.ErrOutstanding) || out[0].Choice != nil || out[0].Gap == "" {
		t.Fatalf("uncertain exclusion not surfaced for the planner: err=%v outcome=%+v", err, out[0])
	}
	if _, scheduled := rig.model.offers["excluded"]; scheduled {
		t.Fatal("scheduled a run for a reader the manifest excludes")
	}
	if len(rig.filing.done) != 0 {
		t.Fatalf("credited an uncertain exclusion: %v", rig.filing.done)
	}
	if rig.replay.filed["excluded/select"] != nil {
		t.Fatal("filed an unsettled selection that a later reassessment would have to reconcile")
	}
	if _, offered := rig.model.offers["sibling"]; !offered || out[1].Choice.GetAction() != "run" ||
		len(out[1].Work) != 1 {
		t.Fatalf("sibling progress lost: %+v", out[1])
	}
	if len(rig.model.prompts) != 2 || !strings.Contains(rig.model.prompts[1], "Focused reassessment") {
		t.Fatalf("want one batch judgment and one focused reassessment, got %d prompts", len(rig.model.prompts))
	}
}

// After an unsettled exclusion, a fresh focused reassessment on a later pass can
// settle it. The sibling is restored from its saved selection and not judged again.
func TestUncertainReaderExclusionSettlesOnFreshReassessment(t *testing.T) {
	t.Parallel()
	rig := newExclusionRig(t, []string{exclusionBatch}, []string{exclusionFocusedUncertain})
	if _, err := rig.driver.Drive(
		t.Context(),
		rig.replay.auth,
		rig.key,
		rig.in,
	); !errors.Is(
		err,
		proof.ErrOutstanding,
	) {
		t.Fatalf("first pass: %v", err)
	}
	rig.model.single = append(rig.model.single, exclusionFocusedClean)
	out, err := rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in)
	if err != nil {
		t.Fatalf("fresh reassessment did not settle: %v", err)
	}
	if out[0].Choice == nil || out[0].Choice.Action != string(proof.Inapplicable) ||
		out[0].Choice.State != v1.ProofRecord_OUTCOME_NOT_APPLICABLE {
		t.Fatalf("exclusion not settled: %+v", out[0].Choice)
	}
	if len(rig.filing.done) != 1 || rig.filing.done[0].Disposition != proof.Inapplicable {
		t.Fatalf("exclusion not credited once: %v", rig.filing.done)
	}
	if _, scheduled := rig.model.offers["excluded"]; scheduled {
		t.Fatal("scheduled a run for the settled exclusion")
	}
	if len(rig.model.prompts) != 3 {
		t.Fatalf("sibling judged again: %d prompts", len(rig.model.prompts))
	}
}

const (
	// The verifier chooses run for the excluded reader itself. No run can satisfy it.
	exclusionBatchRun = `{"status":"done","reason":"inventory","uncertainties":[],"choices":[` +
		`{"index":1,"action":"run","reason":"measured reader must run","observation":"","basis":"","uncertainties":[]},` +
		`{"index":2,"action":"run","reason":"sibling reader is measured and must run","observation":"","basis":"","uncertainties":[]}]}`
	// The answer for the excluded reader has no explained choice, so it is malformed.
	exclusionBatchMalformed = `{"status":"done","reason":"inventory","uncertainties":[],"choices":[` +
		`{"index":1,"action":"inapplicable","reason":"","observation":"","basis":"measured manifest","uncertainties":[]},` +
		`{"index":2,"action":"run","reason":"sibling reader is measured and must run","observation":"","basis":"","uncertainties":[]}]}`
)

// seedLegacyRun files the run an earlier build saved for the excluded reader, the
// state a replay meets for an impossible selection.
func seedLegacyRun(t *testing.T, rig exclusionRig, doubt string) *proof.Record {
	t.Helper()
	member := rig.in.Members[0]
	var out StageOutcome
	p, err := rig.driver.prepareSelection(t.Context(), rig.replay.auth, rig.key, rig.in, member, &out)
	if err != nil {
		t.Fatal(err)
	}
	out.Choice = &v1.ProofRecord_Disposition{
		ObligationId:  member.Obligation.Id,
		Action:        "run",
		State:         v1.ProofRecord_OUTCOME_PENDING,
		Reason:        "legacy run",
		Uncertainties: []string{doubt},
	}
	out.Gap = doubt
	if err := p.driver.fileSelection(t.Context(), member, p.judgment.Request, out); err != nil {
		t.Fatal(err)
	}
	return rig.replay.filed[p.judgment.Request.Id]
}

// An explicit run for a reader the manifest excludes is reassessed, not scheduled.
func TestExplicitRunReaderExclusionIsReassessedNotScheduled(t *testing.T) {
	t.Parallel()
	rig := newExclusionRig(t, []string{exclusionBatchRun}, []string{exclusionFocusedClean})
	out, err := rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in)
	if err != nil {
		t.Fatalf("clean reassessment did not settle: %v", err)
	}
	if _, scheduled := rig.model.offers["excluded"]; scheduled {
		t.Fatal("scheduled a run for a reader the manifest excludes")
	}
	if out[0].Choice.GetAction() != string(proof.Inapplicable) || len(rig.filing.done) != 1 {
		t.Fatalf("exclusion not settled and credited once: %+v credited=%v", out[0].Choice, rig.filing.done)
	}
	if _, offered := rig.model.offers["sibling"]; !offered {
		t.Fatal("sibling run lost")
	}
	if len(rig.model.prompts) != 2 || !strings.Contains(rig.model.prompts[1], "Focused reassessment") {
		t.Fatalf("want one batch judgment and one focused reassessment, got %d prompts", len(rig.model.prompts))
	}
}

// A malformed answer for an excluded reader is never scheduled or credited on its
// own. A clean focused reassessment may still settle it.
func TestMalformedReaderExclusionAnswerIsReassessed(t *testing.T) {
	t.Parallel()
	rig := newExclusionRig(t, []string{exclusionBatchMalformed}, []string{exclusionFocusedClean})
	out, err := rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in)
	if err != nil {
		t.Fatalf("clean reassessment did not settle: %v", err)
	}
	if _, scheduled := rig.model.offers["excluded"]; scheduled {
		t.Fatal("scheduled a run for a malformed exclusion answer")
	}
	if out[0].Choice.GetAction() != string(proof.Inapplicable) || len(rig.filing.done) != 1 {
		t.Fatalf("exclusion not settled and credited once: %+v credited=%v", out[0].Choice, rig.filing.done)
	}
}

// When the reassessment fails, a malformed exclusion answer is neither run nor credited.
func TestMalformedReaderExclusionWithoutReassessmentIsOutstanding(t *testing.T) {
	t.Parallel()
	rig := newExclusionRig(t, []string{exclusionBatchMalformed}, nil)
	out, err := rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in)
	if !errors.Is(err, proof.ErrOutstanding) || out[0].Choice != nil || out[0].Gap == "" {
		t.Fatalf("failed reassessment not surfaced as a gap: err=%v outcome=%+v", err, out[0])
	}
	if _, scheduled := rig.model.offers["excluded"]; scheduled {
		t.Fatal("scheduled a run after a failed reassessment")
	}
	if len(rig.filing.done) != 0 || rig.replay.filed["excluded/select"] != nil {
		t.Fatalf("credited or filed an unsettled exclusion: done=%v", rig.filing.done)
	}
}

// A run saved for an excluded reader is never offered again. The reader is judged
// under a new ID derived from the saved selection, which stays unchanged.
func TestSavedRunForExcludedReaderIsRejudgedNotOffered(t *testing.T) {
	t.Parallel()
	rig := newExclusionRig(t, nil, []string{exclusionFocusedClean})
	rig.in.Members = rig.in.Members[:1]
	legacy := seedLegacyRun(t, rig, "legacy doubt")
	before := proto.CloneOf(legacy)
	out, err := rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in)
	if err != nil {
		t.Fatalf("rejudgement did not settle: %v", err)
	}
	if _, offered := rig.model.offers["excluded"]; offered {
		t.Fatal("offered the saved run for a reader the manifest excludes")
	}
	if out[0].Choice.GetAction() != string(proof.Inapplicable) || len(rig.filing.done) != 1 {
		t.Fatalf("rejudged exclusion not credited once: %+v credited=%v", out[0].Choice, rig.filing.done)
	}
	if !proto.Equal(rig.replay.filed["excluded/select"], before) {
		t.Fatal("the saved selection was changed")
	}
	fresh := rig.replay.filed["excluded/select/exclusion"]
	if fresh == nil || fresh.Id != "excluded/select/exclusion/decision/result" ||
		fresh.RequestId != "excluded/select/exclusion" || len(fresh.SupersedesIds) != 0 {
		t.Fatalf("fresh selection not linked to its own request: %v", fresh)
	}
	if len(rig.model.prompts) != 1 || !strings.Contains(rig.model.prompts[0], "legacy doubt") {
		t.Fatalf("prior doubt not given to the rejudgement: %d prompts", len(rig.model.prompts))
	}
}

// Replaying a settled rejudgement reuses its saved decision: no new judgment, no
// second selection and no offer.
func TestRejudgedExclusionIsNotDuplicatedOnReplay(t *testing.T) {
	t.Parallel()
	rig := newExclusionRig(t, nil, []string{exclusionFocusedClean})
	rig.in.Members = rig.in.Members[:1]
	seedLegacyRun(t, rig, "legacy doubt")
	if _, err := rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in); err != nil {
		t.Fatalf("first pass: %v", err)
	}
	prompts := len(rig.model.prompts)
	out, err := rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if len(rig.model.prompts) != prompts {
		t.Fatalf("replay judged again: %d prompts, want %d", len(rig.model.prompts), prompts)
	}
	if out[0].Choice.GetAction() != string(proof.Inapplicable) {
		t.Fatalf("replay lost the settled exclusion: %+v", out[0].Choice)
	}
	if _, offered := rig.model.offers["excluded"]; offered {
		t.Fatal("replay offered a run for the excluded reader")
	}
}

// A rejudgement that stays uncertain keeps its gap, files nothing and leaves the
// saved run unoffered.
func TestSavedRunForExcludedReaderKeepsGapWhenUnsettled(t *testing.T) {
	t.Parallel()
	rig := newExclusionRig(t, nil, []string{exclusionFocusedUncertain})
	rig.in.Members = rig.in.Members[:1]
	legacy := seedLegacyRun(t, rig, "legacy doubt")
	before := proto.CloneOf(legacy)
	out, err := rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in)
	if !errors.Is(err, proof.ErrOutstanding) || out[0].Choice != nil || out[0].Gap == "" {
		t.Fatalf("unsettled rejudgement not surfaced as a gap: err=%v outcome=%+v", err, out[0])
	}
	if _, offered := rig.model.offers["excluded"]; offered {
		t.Fatal("offered the saved run after an unsettled rejudgement")
	}
	if len(rig.filing.done) != 0 || rig.replay.filed["excluded/select/exclusion"] != nil {
		t.Fatalf("filed or credited an unsettled rejudgement: %v", rig.filing.done)
	}
	if !proto.Equal(rig.replay.filed["excluded/select"], before) {
		t.Fatal("the saved selection was changed")
	}
}

// The project still reports a runnable selector. Its implementation is not
// in the sync, so a reviewer must explicitly assess scope before any launch.
func TestUnstartedClaim(t *testing.T) {
	t.Parallel()
	rig := newExclusionRig(t, nil, []string{exclusionFocusedClean})
	r := rig.replay
	m := stageFixture("claim", r)
	c := m.Set.Inputs.Receiver
	c.Phase, c.Task, c.Requirement = "claim", "", ""
	c.Scope.Base, c.Scope.Candidate = exclusionCommit, exclusionCommit
	ex, result := legacyEmptyReport(t, exclusionCommit)
	view, err := ex.selection(result, result.Manifest.Tree)
	if err != nil {
		t.Fatal(err)
	}
	view.Coverage.Kind = c.Phase
	view.Coverage.Members = []string{m.Expectation.GetExpectation().Member}
	seal(t, view)
	m.Set.Inputs.Actual = view
	m.Set.Inputs.Unknowns = nil
	original := proto.CloneOf(view)
	spec := proof.ActivationSpec{
		Actor: "reader", Authority: "pin", Change: c.Scope.Change, Node: "sync",
		Candidate: c.Scope.Candidate, Repository: c.Scope.Repository,
		AgreementBase: c.Scope.Base, ExecutionBase: c.Scope.Base, InputDigest: "task inventory",
		DeclarationDigest: view.DeclarationSha256,
		Composition:       &proof.Composition{PendingRecipes: []string{view.Recipe}},
	}
	var inventory StageInventory
	check := func(stage string, want bool) {
		t.Helper()
		activation, err := proof.FreezeActivation(spec)
		if err != nil {
			t.Fatal(err)
		}
		r.auth.Access.Stage = proof.StageKey{Activation: activation, Stage: stage}
		if readerExcluded(r.auth, inventory, m) != want {
			t.Errorf(
				"wrong scope for %s, composition %+v, member %s, gaps %q",
				stage,
				spec.Composition,
				view.Coverage.Members,
				proof.InputGaps(view),
			)
		}
	}
	check("take_main", true)
	inventory.Binding = proof.StageBinding{
		Stage: "take_main",
		Scope: proof.Scope{Phases: []string{"claim"}, Required: true},
	}
	inventory.Members = []StageMember{m}
	out, err := rig.driver.Drive(t.Context(), r.auth, r.auth.Access.Stage, inventory)
	if err != nil || len(out) != 1 || out[0].Choice.GetAction() != string(proof.Inapplicable) ||
		len(rig.model.offers) != 0 || len(rig.filing.done) != 1 || len(rig.model.prompts) != 1 ||
		!strings.Contains(rig.model.prompts[0], "No final claim is discharged") {
		t.Fatalf("expected a filed decision with no run, outcome %+v err %v", out, err)
	}
	if !proto.Equal(original, view) {
		t.Fatal("altered the measured inventory")
	}
	check("release", false)
	check("fulfillment", false)
	inventory.Binding.Scope.Fresh = true
	check("take_main", false)
	inventory.Binding.Scope.Fresh = false
	view.Coverage.Gaps = []string{"unknown input"}
	m.Set.Inputs.Unknowns = view.Coverage.Gaps
	seal(t, view)
	check("take_main", false)
	m.Set.Inputs.Unknowns = nil
	m.Set.Inputs.Actual = original
	spec.Composition.Tasks = []int64{1}
	check("take_main", false)
	spec.Composition = nil
	check("take_main", false)
}
