package interpret

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// errTakeMainCut is what the durable end of a take main run returns when its controller stops before it is written.
var errTakeMainCut = errors.New("controller stopped before the take main end was written")

// cutStore is the PostgreSQL store of a take main test. While cut is set, EndTakeMain hands it the end and writes
// nothing, which is the state a controller leaves when it stops between the ref update and the durable end. A non-nil
// stages pins the epic to its proof policy.
type cutStore struct {
	*store.Store
	cut    func(end store.TakeMainEnd)
	stages *frozenStages
}

func (s cutStore) EndTakeMain(ctx context.Context, epic string, end store.TakeMainEnd, at time.Time) error {
	if s.cut != nil {
		s.cut(end)
		return errTakeMainCut
	}
	return s.Store.EndTakeMain(ctx, epic, end, at)
}

func (s cutStore) Epic(ctx context.Context, id string) (store.ChangeRow, error) {
	epic, err := s.Store.Epic(ctx, id)
	return s.pinned(epic), err
}

func (s cutStore) EpicFlow(ctx context.Context, id string) (store.EpicFlow, error) {
	flow, err := s.Store.EpicFlow(ctx, id)
	flow.Epic = s.pinned(flow.Epic)
	return flow, err
}

func (s cutStore) pinned(epic store.ChangeRow) store.ChangeRow {
	if s.stages != nil {
		epic.ProofPin, epic.ProofStages = s.stages.pin, s.stages.policy
	}
	return epic
}

func (s cutStore) Delivery(ctx context.Context, req *v1.DeliveryGetRequest) (*v1.DeliveryRecord, error) {
	if s.stages != nil {
		s.stages.deliveryReads++
	}
	return (&compositionFixture{epic: store.ChangeRow{ID: runEpic}}).Delivery(ctx, req)
}

func (cutStore) DesignConversation(context.Context, string) (string, error) { return "actor", nil }

// TakeMainProof returns the registration the stages hold, as the store reads it.
func (s cutStore) TakeMainProof(_ context.Context, spec proof.ActivationSpec) (proof.ActivationSpec, error) {
	held := s.stages.spec
	if held.Node != spec.Node || held.Attempt != spec.Attempt || held.Candidate != spec.Candidate {
		return proof.ActivationSpec{}, proof.ErrStale
	}
	return held, nil
}

// frozenStages keeps the first registration of the merge and refuses any other for the same attempt, as the store does.
type frozenStages struct {
	proof.UnavailableStages
	pin           *proof.Pin
	policy        *proof.StagePin
	spec          proof.ActivationSpec
	key           proof.StageKey
	refused       int
	prepared      int
	deliveryReads int
	failed        bool
}

func newFrozenStages(t *testing.T, w takeWorld) *frozenStages {
	t.Helper()
	pin := &proof.Pin{
		Repository: w.repo, Base: w.base, Authority: "reviewed", SHA256: "declaration",
		Effective: proof.Declaration{Obligations: []proof.Obligation{
			{ID: "regression", Scope: proof.Scope{Required: true, Phases: []string{"check"}}},
		}},
	}
	policy, err := proof.PinStages(pin, "stages",
		[]byte("version=1\n[[bindings]]\nstage='take_main'\ngate='check'\n[bindings.scope]\nphases=['check']\n"))
	if err != nil {
		t.Fatal(err)
	}
	return &frozenStages{pin: pin, policy: policy}
}

func (f *frozenStages) PrepareStage(
	_ context.Context, _ proof.RunAuthority, spec proof.ActivationSpec, b proof.StageBinding,
) (proof.StageKey, error) {
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		return proof.StageKey{}, err
	}
	key := proof.StageKey{Activation: activation, Stage: b.Stage, Gate: b.Gate}
	if f.key.Key() == "" {
		f.spec, f.key = spec, key
	}
	if key != f.key {
		f.refused++
		return proof.StageKey{}, store.ErrStageRegistrationConflict
	}
	f.prepared++
	return key, nil
}

func (f *frozenStages) InspectDelivery(
	_ context.Context, _ proof.RunAuthority, activation proof.Activation,
) ([]proof.StageProgress, error) {
	if activation != f.key.Activation {
		return nil, proof.ErrStale
	}
	outcome := v1.ProofRecord_OUTCOME_SUCCEEDED
	if f.failed {
		outcome = v1.ProofRecord_OUTCOME_FAILED
	}
	verdict := &v1.ProofRecord_Verdict{Outcome: outcome}
	return []proof.StageProgress{{
		Key: f.key, Obligation: "regression", Revision: 1, Disposition: proof.Settled, RequestID: "request",
		ApplicationID: "run", VerdictID: "review",
		Verdicts: &v1.ProofRecord_Verdicts{Execution: verdict, Assertion: verdict},
	}}, nil
}

// cutWorld is a take world whose controller stopped once the epic's branch was at the approved merge.
type cutWorld struct {
	takeWorld
	stages                *frozenStages
	stored, origin, merge string
	before                takeEffects
}

// takeEffects is what one take main run may do once: move the branch, record its decision, and start its checks, its
// captures and its resolver.
type takeEffects struct {
	moves, checks, captures, steps int
	decisions                      []store.EpicDecision
}

func (w takeWorld) effects(merge string) takeEffects {
	w.t.Helper()
	moves := 0
	for _, commit := range strings.Fields(w.git("log", "-g", "--format=%H", integrateBranch)) {
		if commit == merge {
			moves++
		}
	}
	return takeEffects{
		moves: moves, checks: len(w.fakes.checks.calls), captures: len(w.fakes.evidence.calls),
		steps: len(w.fakes.steps.calls), decisions: epicOf(w.t, w.s).Decisions,
	}
}

// restartTake gives the world the Runner a new controller builds over the same PostgreSQL store and repository.
func restartTake(w *takeWorld, st cutStore) {
	w.t.Helper()
	config := nodeConfig(st, w.fakes)
	if st.stages != nil {
		config.ProofStages = st.stages
	}
	stateDir, getenv := w.runner.stateDir, w.runner.getenv
	w.logs = &bytes.Buffer{}
	w.runner = New(config)
	w.fakes.steps.wake = w.runner.Wake
	w.runner.stateDir, w.runner.getenv = stateDir, getenv
	w.runner.logger = slog.New(slog.NewTextHandler(w.logs, nil))
}

// cutAfterMove passes the merge's gate and stops the controller in EndTakeMain. The hook runs after compose.Advance's
// update-ref returned and before the end's transaction opens. It reads the branch from Git and the run from PostgreSQL.
func (w takeWorld) cutAfterMove(stages *frozenStages, origin string) cutWorld {
	w.t.Helper()
	stored, merge, cuts := epicOf(w.t, w.s).StoredBase, w.candidate(takePath), 0
	restartTake(&w, cutStore{Store: w.s, stages: stages, cut: func(end store.TakeMainEnd) {
		cuts++
		if tip := w.git("rev-parse", integrateBranch); tip != merge || end.Merge != merge || end.From != stored {
			w.t.Errorf("cut with the branch at %s and end %+v, want the ref already at %s", tip, end, merge)
		}
	}})
	w.endGate(takePath, 0, "")
	w.runner.passFlowSettled(w.t.Context(), epicOf(w.t, w.s), integrateFlow())
	if cuts != 1 || !strings.Contains(w.logs.String(), errTakeMainCut.Error()) {
		w.t.Fatalf("take main end cut %d times, log %q, want the one interruption", cuts, w.logs)
	}
	epic := epicOf(w.t, w.s)
	if run := w.took(); run.State != store.NodeRunning || epic.Base != w.base || epic.StoredBase != stored {
		w.t.Fatalf("run %+v on base %s and stored base %s, want nothing durable", run, epic.Base, epic.StoredBase)
	}
	before := w.effects(merge)
	if before.moves != 1 {
		w.t.Fatalf("branch moved to the merge %d times before the restart, want once", before.moves)
	}
	restartTake(&w, cutStore{Store: w.s, stages: stages})
	return cutWorld{takeWorld: w, stages: stages, stored: stored, origin: origin, merge: merge, before: before}
}

// requireRecovered fails unless the run ended passed on its first attempt with both bases moved, said so once, and
// repeated no effect.
func (w cutWorld) requireRecovered() {
	w.t.Helper()
	run, epic := w.took(), epicOf(w.t, w.s)
	if run.State != store.NodeEnded || run.Outcome != outcomePassed || run.Attempt != 0 || run.Revision != w.merge {
		w.t.Fatalf("take main run = %+v, want its first attempt ended passed at %s", run, w.merge)
	}
	if epic.Base != w.origin || epic.StoredBase != w.merge || w.git("rev-parse", integrateBranch) != w.merge {
		w.t.Errorf("base %s and stored base %s, want origin's %s and the merge %s with the branch", epic.Base,
			epic.StoredBase, w.origin, w.merge)
	}
	told := 0
	for _, tell := range nodeTells(w.t, w.path) {
		if strings.HasPrefix(tell, "take main ") {
			told++
		}
	}
	if told != 1 {
		w.t.Errorf("steerer told %d times how the merge ended, want once", told)
	}
	if got := w.effects(w.merge); !reflect.DeepEqual(got, w.before) {
		w.t.Errorf("effects after recovery = %+v, want none repeated from %+v", got, w.before)
	}
}

// requireRecoveredOnce is requireRecovered, and again once another controller has passed over the epic.
func (w cutWorld) requireRecoveredOnce() {
	w.t.Helper()
	w.requireRecovered()
	runs, pending := runsOf(w.t, w.s), w.pending()
	restartTake(&w.takeWorld, cutStore{Store: w.s, stages: w.stages})
	w.pass()
	w.requireRecovered()
	if got := runsOf(w.t, w.s); !reflect.DeepEqual(got, runs) || w.pending() != pending {
		w.t.Errorf("another controller changed runs %+v to %+v or added a trigger", runs, got)
	}
}

// TestTakeMainRecoversAnInterruptedAdvance: a controller that stopped after the branch moved leaves the run open. The
// next one records that move. It does not move the branch, run the gate or start the resolver a second time.
func TestTakeMainRecoversAnInterruptedAdvance(t *testing.T) {
	t.Parallel()
	t.Run("clean merge", func(t *testing.T) {
		t.Parallel()
		w := newTakeWorld(t)
		w.integrated()
		origin := mergeOriginCommit(t, w.origin, "main.go")
		w.ask()
		w.pass()
		cut := w.cutAfterMove(nil, origin)
		pending := cut.pending()
		cut.pass()
		if got := cut.pending(); got != pending+1 {
			t.Errorf("pending triggers = %d, want %d: the recovered merge wakes the planner once", got, pending+1)
		}
		cut.requireRecoveredOnce()
	})
	t.Run("resolved conflict", func(t *testing.T) {
		t.Parallel()
		w := newTakeWorld(t)
		w.runner.getenv = integratorRoles(t)
		stored := w.integrated()
		origin := mergeOriginCommit(t, w.origin, "b.go")
		w.ask()
		w.pass()
		start := w.resolverStart()
		nodeWrite(t, start.Workspace, "b.go", "two\norigin\n")
		nodeGit(t, start.Workspace, "add", "b.go")
		nodeGit(t, start.Workspace, "commit", "-q", "-m", takeMainMessage(stored, origin))
		head := nodeGit(t, start.Workspace, "rev-parse", "HEAD")
		endTaskStep(t, w.s, start.ID, "done", "done", taskReturn(verdictMerged, head, "b.go keeps both lines"))
		w.pass()
		cut := w.cutAfterMove(nil, origin)
		cut.pass()
		cut.requireRecoveredOnce()
		if got := w.git("show", integrateBranch+":b.go"); got != "two\norigin" {
			t.Errorf("b.go = %q, want both sides' lines", got)
		}
	})
}

// TestTakeMainRecoveryKeepsACompetingCommit: a commit that lands on the branch while the controller is down stays
// there. The run ends failed, and neither the branch nor the bases move over it.
func TestTakeMainRecoveryKeepsACompetingCommit(t *testing.T) {
	t.Parallel()
	w := newTakeWorld(t)
	w.integrated()
	origin := mergeOriginCommit(t, w.origin, "main.go")
	w.ask()
	w.pass()
	cut := w.cutAfterMove(nil, origin)
	competing := cut.commit(cut.merge, "competing.go", "theirs\n")
	cut.git("update-ref", integrateBranch, competing, cut.merge)
	cut.pass()

	run, epic := cut.took(), epicOf(t, cut.s)
	if run.State != store.NodeEnded || run.Outcome != outcomeFailed || !strings.Contains(run.Output, competing) {
		t.Errorf("take main run = %+v, want ended failed naming the competing commit %s", run, competing)
	}
	if tip := cut.git("rev-parse", integrateBranch); tip != competing {
		t.Errorf("branch = %s, want the competing commit %s kept", tip, competing)
	}
	if epic.Base != cut.base || epic.StoredBase != cut.stored {
		t.Errorf("base %s and stored base %s moved past a branch the run does not own", epic.Base, epic.StoredBase)
	}
	if got := cut.effects(cut.merge); !reflect.DeepEqual(got, cut.before) {
		t.Errorf("effects = %+v, want none repeated from %+v", got, cut.before)
	}
}

// provedCut asks a proof-pinned epic to take main while a task is still open, and stops the controller after the move.
func provedCut(t *testing.T) cutWorld {
	t.Helper()
	w := newTakeWorld(t)
	w.integrated()
	w.planTurn()
	stages := newFrozenStages(t, w)
	origin := mergeOriginCommit(t, w.origin, "main.go")
	w.ask()
	w.pass()
	return w.cutAfterMove(stages, origin)
}

// TestTakeMainRecoversWithItsRecordedProof: a sibling task that is accepted while the controller is down changes the
// current proof inputs, which the merge's attempt can no longer register. The proof that let the branch move is still
// recorded for that attempt, so the run ends on it, and the sibling composes on the merge.
func TestTakeMainRecoversWithItsRecordedProof(t *testing.T) {
	t.Parallel()
	w := provedCut(t)
	held := w.stages.key
	prepared := w.stages.prepared
	w.accept(3, w.stored, w.commit(w.stored, "c.go", "three\n"))
	reads := w.stages.deliveryReads
	w.runner.passDrivesOf(t.Context(), epicOf(t, w.s))
	if got := w.stages.deliveryReads - reads; got != 1 {
		t.Errorf("recovery read the agreement %d times, want once", got)
	}
	if w.logs.Len() != 0 {
		t.Fatalf("recovery logged an error: %s", w.logs)
	}
	if w.stages.prepared != prepared {
		t.Error("recovery drove the recorded proof again")
	}
	if w.stages.refused != 1 || w.stages.key != held {
		t.Fatalf("%d registrations refused, want the changed inputs refused once", w.stages.refused)
	}
	if run := w.took(); !strings.Contains(run.Output, held.Key()) {
		t.Errorf("take main output = %q, want the recorded proof %s", run.Output, held.Key())
	}
	w.requireRecovered()
	w.accept(4, w.stored, w.commit(w.stored, "d.go", "four\n"))
	w.pass()
	if got := resultBaseOf(t, runAt(t, w.s, integrateNextBatch)); got != w.merge {
		t.Errorf("the sibling composed on %s, want the merge %s", got, w.merge)
	}
}

// TestTakeMainRecoveryRefusesFailedRecordedProof: a branch at the merge is no proof. When the recorded proof does not
// hold, the bases stay and nothing says the merge ended.
func TestTakeMainRecoveryRefusesFailedRecordedProof(t *testing.T) {
	t.Parallel()
	w := provedCut(t)
	w.stages.failed = true
	w.accept(3, w.stored, w.commit(w.stored, "c.go", "three\n"))
	w.runner.passDrivesOf(t.Context(), epicOf(t, w.s))
	if !strings.Contains(w.logs.String(), "without passing proof") {
		t.Errorf("log = %q, want the recorded proof named as not passing", w.logs)
	}
	epic := epicOf(t, w.s)
	if run := w.took(); run.State != store.NodeRunning || epic.StoredBase != w.stored || epic.Base != w.base {
		t.Errorf("run %+v, base %s and stored base %s, want no end without proof", run, epic.Base, epic.StoredBase)
	}
}

// passDrivesOf carries out one pass of the integrate flow on epic and the drives it started.
func (r *Runner) passDrivesOf(ctx context.Context, epic store.ChangeRow) {
	r.passFlow(ctx, epic, integrateFlow())
	waitDrives(r)
}
