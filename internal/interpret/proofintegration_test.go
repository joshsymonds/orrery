package interpret

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type compositionFixture struct {
	Store
	proof.UnavailableStages
	authorities       []proof.RunAuthority
	epic              store.ChangeRow
	spec              proof.ActivationSpec
	key, prior        proof.StageKey
	prepareErr        error
	retireErr         error
	retired           string
	mode              string
	batch             store.BatchEnd
	batchTrigger      *store.NodeTrigger
	syncEnd           store.TakeMainEnd
	woken             *store.NodeTrigger
	composed, failure string
	signature         string
}

func newComposition(t *testing.T) (*compositionFixture, Action) {
	t.Helper()
	repo, _ := nodeRepo(t)
	var policy strings.Builder
	policy.WriteString("version=1\n")
	for _, stage := range []string{"integrate", "round", "take_main"} {
		fmt.Fprintf(&policy, "[[bindings]]\nstage=%q\ngate='check'\n[bindings.scope]\nphases=['check']\n", stage)
	}
	nodeWrite(t, repo, proof.StagePolicyPath, policy.String())
	nodeGit(t, repo, "add", proof.StagePolicyPath)
	nodeGit(t, repo, "commit", "-qm", "policy")
	base := nodeGit(t, repo, "rev-parse", "HEAD")
	nodeGit(t, repo, "branch", nodeBranchName, base)
	nodeGit(t, repo, "commit", "--allow-empty", "-qm", "composition")
	head := nodeGit(t, repo, "rev-parse", "HEAD")
	scope := proof.Scope{Required: true, Phases: []string{"check"}}
	pin := &proof.Pin{
		Repository: repo,
		Base:       base,
		Authority:  "reviewed",
		SHA256:     "declaration",
		Effective: proof.Declaration{
			Obligations: []proof.Obligation{{ID: "regression", Scope: scope}, {ID: "solution", Scope: scope},
				{ID: "optional", Scope: proof.Scope{Phases: scope.Phases}},
				{ID: "published", Scope: proof.Scope{AfterRelease: true, Phases: scope.Phases}}}},
	}
	data, found, err := enginehost.ReadStagePolicy(t.Context(), nil, pin)
	if err != nil || !found {
		t.Fatal(found, err)
	}
	stages, err := proof.PinStages(pin, nodeGit(t, repo, "rev-parse", base+":"+proof.StagePolicyPath), data)
	if err != nil {
		t.Fatal(err)
	}
	f := &compositionFixture{
		epic: store.ChangeRow{ID: runEpic, Repository: repo, Base: base, StoredBase: base, ProofPin: pin,
			ProofStages: stages,
			Tasks:       []store.ChangeTask{{Seq: 1, Requirements: []string{"A"}, Contributes: []string{"B"}}}},
	}
	run := store.NodeRun{Path: "compose", ID: "run", Attempt: 1, Revision: head,
		Result: fmt.Sprintf(`{"base":%q,"composed":[{"task":1,"commit":%q}]}`, base, head)}
	return f, Action{Run: run, Path: run.Path, Output: "checks passed"}
}

func (f *compositionFixture) runner() *Runner { return New(Config{Store: f, ProofStages: f}) }
func (f *compositionFixture) Epic(context.Context, string) (store.ChangeRow, error) {
	return f.epic, nil
}
func (f *compositionFixture) EpicFlow(context.Context, string) (store.EpicFlow, error) {
	return store.EpicFlow{Epic: f.epic}, nil
}
func (*compositionFixture) LabelledSteps(context.Context, string, string) ([]store.StepRow, error) {
	return nil, nil
}
func (f *compositionFixture) Delivery(_ context.Context, req *v1.DeliveryGetRequest) (*v1.DeliveryRecord, error) {
	if req.Change != f.epic.ID {
		return nil, proof.ErrForbidden
	}
	return &v1.DeliveryRecord{
		Contract:  "contract",
		Version:   2,
		Snapshot:  "snapshot",
		Design:    "design",
		Decisions: []*v1.DeliveryDecision{{Action: "begin", Version: 1, Plan: 1}},
		Plan: &v1.DeliveryPlan{
			Revision: 2,
			Changes:  []*v1.DeliveryChange{{Id: runEpic, AuthorizedVersion: 1, AuthorizedPlan: 1, Target: "main"}},
		},
	}, nil
}
func (*compositionFixture) DesignConversation(context.Context, string) (string, error) {
	return "actor", nil
}

func (f *compositionFixture) EndBatch(
	_ context.Context,
	_ string,
	end store.BatchEnd,
	trigger *store.NodeTrigger,
	_ time.Time,
) error {
	f.batch, f.batchTrigger = end, trigger
	return nil
}
func (f *compositionFixture) StartNodes(
	_ context.Context, _ string, _ []store.NodeRun, trigger *store.NodeTrigger, _ time.Time,
) error {
	f.woken = trigger
	return nil
}

func (f *compositionFixture) EndTakeMain(_ context.Context, _ string, end store.TakeMainEnd, _ time.Time) error {
	f.syncEnd = end
	return nil
}

func (f *compositionFixture) ComposeIntegrateRound(
	_ context.Context,
	_, _ string,
	_, _, _ int64,
	_, result string,
	_ time.Time,
) error {
	f.composed = result
	return nil
}

func (f *compositionFixture) FailIntegrateRound(
	_ context.Context,
	_, _ string,
	_, _, _ int64,
	failure, signature string,
	_ time.Time,
) error {
	f.failure, f.signature = failure, signature
	return nil
}

func (f *compositionFixture) PrepareStage(
	_ context.Context,
	auth proof.RunAuthority,
	spec proof.ActivationSpec,
	b proof.StageBinding,
) (proof.StageKey, error) {
	a, err := proof.FreezeActivation(spec)
	if err != nil {
		return proof.StageKey{}, err
	}
	f.authorities = append(f.authorities, auth)
	f.spec = spec
	f.key = proof.StageKey{Activation: a, Stage: b.Stage, Gate: b.Gate}
	if f.mode == "wrong key" {
		return f.prior, f.prepareErr
	}
	return f.key, f.prepareErr
}

func (f *compositionFixture) InvalidateStage(
	_ context.Context,
	auth proof.RunAuthority,
	a proof.Activation,
	reason string,
) error {
	if a != f.key.Activation || auth.Access.Principal.ID != "actor" {
		return proof.ErrStale
	}
	if f.retireErr == nil {
		f.retired = reason
	}
	return f.retireErr
}

func (f *compositionFixture) InspectDelivery(
	_ context.Context,
	_ proof.RunAuthority,
	a proof.Activation,
) ([]proof.StageProgress, error) {
	if a != f.key.Activation {
		return nil, proof.ErrStale
	}
	key := f.key
	if f.mode == "stale" {
		key = f.prior
	}
	success := &v1.ProofRecord_Verdict{Outcome: v1.ProofRecord_OUTCOME_SUCCEEDED}
	control := proof.StageProgress{
		Key:            key,
		Obligation:     "regression",
		Revision:       1,
		Disposition:    proof.Settled,
		RequestID:      "request",
		ApplicationID:  "run",
		VerdictID:      "review",
		RevalidationID: "carried",
		Verdicts:       &v1.ProofRecord_Verdicts{Execution: success, Assertion: success},
	}
	solution := control
	solution.Verdicts = &v1.ProofRecord_Verdicts{Execution: success, Assertion: success}
	solution.Obligation, solution.RevalidationID = "solution", ""
	optional := solution
	optional.Obligation = "optional"
	switch f.mode {
	case "omit":
		return []proof.StageProgress{control, optional}, nil
	case "waiting":
		solution.Disposition = proof.Outstanding
	case "scope":
		optional.Disposition, optional.DecisionID, optional.Explanation = proof.Inapplicable, "scope", "unaffected by origin"
	case "red":
		solution.Verdicts.Assertion = &v1.ProofRecord_Verdict{Outcome: v1.ProofRecord_OUTCOME_FAILED}
	case "rejected prior":
		control.Verdicts.Assertion = &v1.ProofRecord_Verdict{Outcome: v1.ProofRecord_OUTCOME_FAILED}
	}
	return []proof.StageProgress{control, solution, optional}, nil
}

func TestCompositionRejectsPriorWithFailedAssertion(t *testing.T) {
	t.Parallel()
	f, act := newComposition(t)
	f.mode = "rejected prior"
	if err := f.runner().advance(t.Context(), f.epic, act, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if f.batch.Outcome != outcomeFailed ||
		!strings.Contains(f.batch.Output, "regression missing or unsuccessful evidence") ||
		!strings.Contains(f.batch.Output, "revalidation=carried") {
		t.Fatalf("expected failed batch with the receiving review: %+v", f.batch)
	}
}

func TestProofIntegrationStages(t *testing.T) {
	t.Parallel()
	f, act := newComposition(t)
	r := f.runner()
	ctx := t.Context()
	round := act
	round.Tasks = []int64{2}
	round.Items = []string{"compose", "1", "edited"}
	if err := r.composeTaskRound(ctx, f.epic, round, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if f.key.Stage != "round" || f.spec.Candidate != "edited" || f.spec.ExecutionBase != f.epic.StoredBase ||
		!strings.Contains(f.composed, "revalidation=carried") {
		t.Fatalf("round %+v %s", f.spec, f.composed)
	}
	changed := round
	changed.Run.Revision = "different parent"
	target := compositionTarget{stage: proofRound, commit: "edited", task: 2, round: 1}
	spec, err := r.compositionSpec(ctx, f.epic, changed, target)
	if err != nil || spec.ResolutionDigest == f.spec.ResolutionDigest {
		t.Fatal("round parent missing from proof identity", err)
	}
	f.prior, f.mode = f.key, "stale"
	round.Items[1] = "2"
	if err := r.composeTaskRound(ctx, f.epic, round, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.failure, "missing") || f.spec.Round != 2 {
		t.Fatalf("prior round credited: %s", f.failure)
	}
	if err := r.advance(ctx, f.epic, act, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if f.batch.Outcome != outcomeFailed || f.key.Stage != "integrate" {
		t.Fatalf("stale batch %+v", f.batch)
	}
	old := f.key
	act.Run.Attempt++
	f.mode = "omit"
	if err := r.advance(ctx, f.epic, act, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if f.key == old || f.batch.Outcome != outcomeFailed || !strings.Contains(f.batch.Output, "solution missing") {
		t.Fatalf("omission %+v", f.batch)
	}
	old = f.key
	f.epic.Tasks[0].Contributes = []string{"C"}
	f.mode = ""
	if err := r.advance(ctx, f.epic, act, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if f.key == old || f.batch.Outcome != outcomePassed || f.batch.Over != act.Run.Revision ||
		!strings.Contains(
			f.batch.Output,
			"application=run",
		) || !strings.Contains(f.batch.Output, "published due after release") {
		t.Fatalf("batch %+v", f.batch)
	}
}

func TestCompositionFailureHandback(t *testing.T) {
	t.Parallel()
	f, act := newComposition(t)
	r := f.runner()
	ctx := t.Context()
	f.prepareErr = errors.New("recover integrate: physical cleanup failed")
	if err := r.advance(ctx, f.epic, act, time.Time{}); err != nil {
		t.Errorf("batch error escaped the drive: %v", err)
	} else if f.batch.Outcome != outcomeFailed || f.batch.Candidate != act.Run.Revision ||
		!strings.Contains(f.batch.Output, f.prepareErr.Error()) || f.batchTrigger == nil ||
		!strings.Contains(f.batchTrigger.Cause, f.prepareErr.Error()) {
		t.Errorf("batch lost the candidate or cause: %+v trigger %+v", f.batch, f.batchTrigger)
	}

	round := act
	round.Tasks = []int64{2}
	round.Items = []string{"compose", "1", "edited"}
	f.prepareErr = fmt.Errorf("drive binding: %w", context.DeadlineExceeded)
	if err := r.composeTaskRound(ctx, f.epic, round, time.Time{}); err != nil {
		t.Errorf("round error escaped the drive: %v", err)
	} else if f.composed != "" || !strings.Contains(f.failure, f.prepareErr.Error()) || f.signature != "composition proof" {
		t.Errorf("round composed %q, failure %q, signature %q", f.composed, f.failure, f.signature)
	}

	act.Run.Kind = kindTakeMain
	act.Path, act.Run.Path = "M1/take_main", "M1/take_main"
	f.prepareErr = errors.New("drive binding: verifier unavailable")
	if err := r.advanceTakeMain(ctx, f.epic, act, time.Time{}); err != nil {
		t.Errorf("merge error escaped the drive: %v", err)
	} else if end := f.syncEnd; end.Outcome != outcomeFailed || end.Merge != "" || end.Trigger == nil ||
		!strings.Contains(
			end.Trigger.Cause,
			f.prepareErr.Error(),
		) || !strings.Contains(end.Tell, f.prepareErr.Error()) ||
		f.retired != "" {
		t.Errorf("merge lost the failure or retired proof: %+v, retired %q", end, f.retired)
	}
	if got := nodeGit(t, f.epic.Repository, "rev-parse", nodeBranchName); got != f.epic.StoredBase {
		t.Fatal("branch moved without proof")
	}
}

func TestCompositionPendingOrCanceled(t *testing.T) {
	t.Parallel()
	f, act := newComposition(t)
	r := f.runner()
	round := act
	round.Tasks = []int64{2}
	round.Items = []string{"compose", "1", "edited"}
	merge := act
	merge.Run.Kind = kindTakeMain
	merge.Path, merge.Run.Path = "M1/take_main", "M1/take_main"
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	f.mode = "red"
	for _, tc := range []struct {
		ctx         context.Context
		cause, want error
	}{
		{t.Context(), proof.ErrCheckRunning, nil},
		{t.Context(), proof.ErrForbidden, proof.ErrForbidden},
		{t.Context(), proof.ErrStale, proof.ErrStale},
		{canceled, context.Canceled, context.Canceled},
		{canceled, nil, context.Canceled},
	} {
		f.prepareErr = tc.cause
		for stage, err := range map[string]error{
			kindIntegrate: r.advance(tc.ctx, f.epic, act, time.Time{}),
			proofRound:    r.composeTaskRound(tc.ctx, f.epic, round, time.Time{}),
			kindTakeMain:  r.advanceTakeMain(tc.ctx, f.epic, merge, time.Time{}),
		} {
			if !errors.Is(err, tc.want) {
				t.Errorf("%s for %v: got %v, want %v", stage, tc.cause, err, tc.want)
			}
		}
		if f.batch.Outcome != "" || f.syncEnd.Outcome != "" || f.composed != "" || f.failure != "" || f.retired != "" {
			t.Fatalf("settled composition on %v", tc.cause)
		}
	}
}

func TestTakeMainProofRegistration(t *testing.T) {
	t.Parallel()
	f, act := newComposition(t)
	f.epic.Host = "origin"
	r := New(Config{Store: f, ProofStages: f, Hosts: hostexec.Map{"origin": hostexec.NewLocal()}})
	ctx := t.Context()
	act.Run.Kind = kindTakeMain
	act.Path, act.Run.Path = "M1/take_main", "M1/take_main"
	f.prepareErr = proof.ErrStale
	err := r.advanceTakeMain(ctx, f.epic, act, time.Time{})
	if !errors.Is(err, proof.ErrStale) || f.syncEnd.Outcome != "" {
		t.Fatalf("ordinary stale read closed the node: %v", err)
	}
	f.prepareErr = store.ErrStageRegistrationConflict
	if err := r.advanceTakeMain(ctx, f.epic, act, time.Time{}); err != nil {
		t.Fatalf("input drift left the same merge retrying: %v", err)
	}
	end := f.syncEnd
	if end.Outcome != outcomeFailed || end.Merge != "" || end.Attempt != act.Run.Attempt || end.Path != act.Path {
		t.Fatalf("unexpected merge outcome: %+v", end)
	}
	if end.Trigger == nil || !strings.Contains(end.Trigger.Cause, "proof") || end.Tell == "" {
		t.Fatalf("missing planner handoff: %+v", end)
	}
	if got := nodeGit(t, f.epic.Repository, "rev-parse", nodeBranchName); got != f.epic.StoredBase {
		t.Fatal("branch moved without proof")
	}
	f.syncEnd = store.TakeMainEnd{}
	nodeGit(t, f.epic.Repository, "branch", "-f", nodeBranchName, act.Run.Revision)
	if err := r.advanceTakeMain(ctx, f.epic, act, time.Time{}); err == nil || f.syncEnd.Outcome != "" {
		t.Fatal("reported an unmoved branch after an interrupted advance")
	}
	f.prepareErr = errors.New("recover take_main: physical cleanup failed")
	if err := r.advanceTakeMain(
		ctx,
		f.epic,
		act,
		time.Time{},
	); !errors.Is(err, f.prepareErr) ||
		f.syncEnd.Outcome != "" {
		t.Fatalf("lost an interrupted advance on proof failure: %v", err)
	}
}

func TestCompositionTasks(t *testing.T) {
	t.Parallel()
	f, act := newComposition(t)
	r := f.runner()
	ctx := t.Context()
	kind := compositionTarget{stage: kindIntegrate, commit: act.Run.Revision}
	spec, err := r.compositionSpec(ctx, f.epic, act, kind)
	if err != nil || spec.Composition == nil || fmt.Sprint(spec.Composition.Tasks) != "[1]" {
		t.Fatalf("batch lacks its actual contribution: %v %v", spec.Composition, err)
	}
	kind.stage = kindTakeMain
	f.epic.ProofPin.Effective.Recipes = []proof.Recipe{
		{ID: "claims", Discovery: []proof.Discovery{{Kind: "claim"}}},
		{ID: "tests", Discovery: []proof.Discovery{{Kind: "probe"}}},
	}
	spec, err = r.compositionSpec(ctx, f.epic, act, kind)
	if err != nil || spec.Composition == nil || len(spec.Composition.Tasks) != 0 ||
		fmt.Sprint(spec.Composition.PendingRecipes) != "[claims]" {
		t.Fatalf("first sync is not a release: %v %v", spec.Composition, err)
	}
	kind.stage, kind.task, kind.round = proofRound, 2, 1
	spec, err = r.compositionSpec(ctx, f.epic, act, kind)
	if err != nil || spec.Composition == nil || fmt.Sprint(spec.Composition.Tasks) != "[1 2]" {
		t.Fatalf("resolution target missing: %v %v", spec.Composition, err)
	}
}

func TestCompositionTasksUseActualAncestry(t *testing.T) {
	t.Parallel()
	f, act := newComposition(t)
	f.epic.Host = "origin"
	r := New(Config{Hosts: hostexec.Map{"origin": hostexec.NewLocal()}})
	act.Run.Kind, act.Run.Started = kindIntegrate, time.Unix(12, 0)
	flow := store.EpicFlow{Epic: f.epic, Runs: []store.NodeRun{act.Run}}
	check := func(commit, want string) {
		t.Helper()
		scope, err := r.carriedTasks(t.Context(), flow, "sync", commit)
		if err != nil || fmt.Sprint(scope.Tasks) != want {
			t.Fatalf("expected tasks %s at %s, got %v %v", want, commit, scope, err)
		}
	}
	check(f.epic.StoredBase, "[]")
	check(act.Run.Revision, "[1]")
	flow.Epic.Tasks[0].Versions = []store.TaskVersion{{Source: store.SourceSendBack, Created: time.Unix(13, 0)}}
	check(act.Run.Revision, "[]")
}

func TestCompositionFreshnessIsPerBinding(t *testing.T) {
	t.Parallel()
	f, act := newComposition(t)
	r := f.runner()
	spec, err := r.compositionSpec(
		t.Context(),
		f.epic,
		act,
		compositionTarget{stage: kindIntegrate, commit: act.Run.Revision},
	)
	if err != nil {
		t.Fatal(err)
	}
	bindings := []proof.StageBinding{
		{Stage: kindIntegrate, Gate: "ordinary", Scope: proof.Scope{Phases: []string{"check"}}},
		{Stage: kindIntegrate, Gate: "independent", Scope: proof.Scope{Fresh: true, Phases: []string{"check"}}},
		{Stage: kindIntegrate, Gate: "following", Scope: proof.Scope{Phases: []string{"check"}}},
	}
	if _, inspectErr := r.inspectComposition(
		t.Context(),
		spec,
		bindings,
		f.epic.ProofPin.Effective.Obligations,
	); inspectErr != nil {
		t.Fatal(inspectErr)
	}
	if len(f.authorities) != len(bindings) {
		t.Fatalf("prepared %d bindings", len(f.authorities))
	}
	for i, b := range bindings {
		auth := f.authorities[i]
		var want string
		if b.Scope.Fresh {
			want = (proof.StageKey{Activation: f.key.Activation, Stage: b.Stage, Gate: b.Gate}).Key()
		}
		if auth.Fresh != b.Scope.Fresh || auth.FreshnessID != want {
			t.Errorf(
				"%s fresh=%t id=%q, want fresh=%t id=%q",
				b.Gate,
				auth.Fresh,
				auth.FreshnessID,
				b.Scope.Fresh,
				want,
			)
		}
	}
}

func TestTakeMainUnstartableProof(t *testing.T) {
	t.Parallel()
	f, act := newComposition(t)
	f.epic.Host = "origin"
	r := New(Config{Store: f, ProofStages: f, Hosts: hostexec.Map{"origin": hostexec.NewLocal()}})
	act.Run.Kind = kindTakeMain
	act.Path, act.Run.Path = "M1/take_main", "M1/take_main"
	f.prepareErr = fmt.Errorf("expected member missing: fixture: %w", proof.ErrInvalid)
	err := r.advanceTakeMain(t.Context(), f.epic, act, time.Time{})
	if !errors.Is(err, proof.ErrInvalid) || f.syncEnd.Outcome != "" {
		t.Fatalf("untyped failure settled the merge: %v", err)
	}
	invalid := f.prepareErr
	f.mode = "wrong key"
	f.prepareErr = &enginehost.UnstartableMergeError{
		Member: "fixture",
		Gaps:   []string{"uncovered path: scripts/fixture"},
	}
	err = r.advanceTakeMain(t.Context(), f.epic, act, time.Time{})
	if !errors.Is(err, f.prepareErr) || f.syncEnd.Outcome != "" || f.retired != "" || f.woken != nil {
		t.Fatalf("settled a merge for another activation: %v", err)
	}
	f.mode = ""
	f.prepareErr = errors.Join(invalid, f.prepareErr)
	nodeGit(t, f.epic.Repository, "branch", "-f", nodeBranchName, act.Run.Revision)
	if err := r.advanceTakeMain(
		t.Context(),
		f.epic,
		act,
		time.Time{},
	); err == nil || f.retired != "" ||
		f.syncEnd.Outcome != "" {
		t.Fatalf("lost an interrupted advance: %v", err)
	}
	if f.woken == nil || !strings.Contains(f.woken.Cause, "uncovered path: scripts/fixture") {
		t.Fatalf("planner not told why the interrupted advance is refused: %+v", f.woken)
	}
	nodeGit(t, f.epic.Repository, "branch", "-f", nodeBranchName, f.epic.StoredBase)
	f.retireErr = errors.New("cleanup pending")
	if err := r.advanceTakeMain(
		t.Context(),
		f.epic,
		act,
		time.Time{},
	); !errors.Is(err, f.retireErr) ||
		f.syncEnd.Outcome != "" {
		t.Fatalf("lost cleanup: %v", err)
	}
	f.retireErr = nil
	if err := r.advanceTakeMain(t.Context(), f.epic, act, time.Time{}); err != nil {
		t.Fatalf("frozen proof stuck instead of waking planner: %v", err)
	}
	end := f.syncEnd
	if end.Outcome != outcomeFailed || end.Merge != "" || end.Trigger == nil ||
		!strings.Contains(f.retired, "fixture") ||
		!strings.Contains(end.Tell, "uncovered path: scripts/fixture") {
		t.Fatalf("no failure handoff: %+v", end)
	}
	if got := nodeGit(t, f.epic.Repository, "rev-parse", nodeBranchName); got != f.epic.StoredBase {
		t.Fatal("branch moved without proof")
	}
}

type observedComposition struct {
	*compositionFixture
	passed []bool
}

func (f *observedComposition) BeginCompositionCheck(_ proof.StageKey, _ proof.StageBinding) func(bool) {
	return func(ok bool) { f.passed = append(f.passed, ok) }
}

func TestCompositionCheckResult(t *testing.T) {
	t.Parallel()
	f, a := newComposition(t)
	observer := &observedComposition{compositionFixture: f}
	r := New(Config{Store: f, ProofStages: observer})
	binding := proof.StageBinding{
		Stage:  "take_main",
		Checks: []proof.BoundCheck{{Name: "check", Phase: "check"}},
		Scope:  proof.Scope{Required: true, Phases: []string{"check"}},
	}
	spec := proof.ActivationSpec{
		Node:      "compose",
		Actor:     "director",
		Change:    runEpic,
		Candidate: a.Run.Revision,
		Authority: "pin",
	}
	for _, mode := range []string{"", "stale"} {
		f.mode = mode
		report, err := r.inspectComposition(
			t.Context(),
			spec,
			[]proof.StageBinding{binding},
			f.epic.ProofPin.Effective.Obligations,
		)
		if err != nil || report.failed != (mode == "stale") {
			t.Fatalf("%s: %+v %v", mode, report, err)
		}
	}
	if len(observer.passed) != 2 || !observer.passed[0] || observer.passed[1] {
		t.Fatalf("observed decisions: %v", observer.passed)
	}
}
