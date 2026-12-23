package interpret

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

type releaseLedger struct {
	readFailure error
	waiting     bool
	proof.UnavailableStages
	mu                          sync.Mutex
	requests                    []ReleaseRequest
	drives                      []string
	inspections                 int
	rows                        []proof.StageProgress
	input, missing, declaration string
	uncertain                   string
	after                       v1.ProofRecord_Outcome
	during                      func()
}

type releaseDeclaration struct{}

func (releaseDeclaration) ReadProofBlob(context.Context, string, string, string, string) (string, []byte, bool, error) {
	const declaration = `version=1
 [[recipes]]
 id="suite"
 argv=["./check"]
 members=[{id="test",selector="case"}]
 [[obligations]]
 id="regression"
 recipe="suite"
 scope={phases=["candidate"],required=true}
 witnesses=[{id="before",member="test",assertion="regression passes"}]
 [[obligations]]
 id="deployment"
 recipe="suite"
 scope={phases=["deployed"],after_release=true,fresh=true}
 witnesses=[{id="after",member="test",assertion="deployment holds"}]
 `
	return "blob", []byte(declaration), true, nil
}

func (w *releaseWorld) pinRelease(id string) {
	w.t.Helper()
	const policy = `version=1
 [[bindings]]
 stage="release"
 gate="suite"
 scope={phases=["candidate"],required=true}
 [[bindings]]
 stage="release"
 gate="published"
 scope={phases=["deployed"],after_release=true,fresh=true}
 `
	epic := w.flowOf(id).Epic
	pin, err := proof.Resolve(
		w.t.Context(),
		releaseDeclaration{},
		proof.ResolveRequest{Repository: w.repo, Base: epic.Base, Host: epic.Host, Authority: "reviewed"},
	)
	if err != nil {
		w.t.Fatal(err)
	}
	data, err := json.Marshal(struct {
		*proof.Pin
		Stages map[string]any `json:"stages"`
	}{
		pin,
		map[string]any{
			"original":    []byte(policy),
			"gitObject":   "policy",
			"declaration": pin.SHA256,
			"sha256": fmt.Sprintf(
				"%x",
				sha256.Sum256([]byte(policy)),
			),
			"base":       epic.Base,
			"repository": w.repo,
			"host":       epic.Host,
		},
	})
	if err != nil {
		w.t.Fatal(err)
	}
	execStoreFile(
		w.t,
		w.path,
		"INSERT INTO proof_pins(change_id,version,git_object,sha256,pin_json) VALUES($1,$2,$3,$4,$5)",
		id,
		1,
		pin.GitObject,
		pin.SHA256,
		data,
	)
	if w.ledger != nil {
		return
	}
	w.ledger = &releaseLedger{declaration: pin.SHA256, input: "initial", after: v1.ProofRecord_OUTCOME_SUCCEEDED}
	w.runner.proofStages = enginehost.NewProofStages(w.ledger)
}

func (l *releaseLedger) ResolveRelease(_ context.Context, q ReleaseRequest) (ReleasePlan, error) {
	if q.Candidate == "" || q.Origin == "" {
		return ReleasePlan{}, proof.ErrInvalid
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.requests = append(l.requests, q)
	if l.readFailure != nil {
		return ReleasePlan{}, l.readFailure
	}
	auth := proof.RunAuthority{Access: proof.Access{Principal: proof.Principal{ID: "session"}}}
	spec := proof.ActivationSpec{
		Change:            q.Change,
		Node:              q.Node,
		Repository:        q.Repository,
		Host:              q.Host,
		Actor:             "session",
		Authority:         "reviewed",
		Attempt:           q.Attempt,
		Round:             q.Round,
		Generation:        q.NodeMark,
		AgreementBase:     q.AgreementBase,
		ExecutionBase:     q.ExecutionBase,
		TargetRef:         q.Branch,
		Candidate:         q.Candidate,
		ResolutionDigest:  q.Origin,
		PolicyDigest:      q.PolicyDigest,
		DeclarationDigest: l.declaration,
		InputDigest:       l.input,
	}
	return ReleasePlan{Authority: auth, Spec: spec, Solutions: []string{"solution"}}, nil
}

func (*releaseLedger) PrepareStage(
	_ context.Context,
	_ proof.RunAuthority,
	s proof.ActivationSpec,
	b proof.StageBinding,
) (proof.StageKey, error) {
	a, err := proof.FreezeActivation(s)
	if err != nil {
		return proof.StageKey{}, fmt.Errorf("freeze: %w", err)
	}
	return proof.StageKey{Activation: a, Stage: b.Stage, Gate: b.Gate}, nil
}

func (l *releaseLedger) ProveRelease(
	_ context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	ids []string,
) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.waiting {
		return proof.ErrCheckRunning
	}
	l.drives = append(l.drives, key.Gate)
	if key.Gate == "published" && (!auth.Fresh || auth.FreshnessID != key.Key()) {
		return proof.ErrStale
	}
	// Different changes may be preparing on the same runner concurrently.
	var req proof.ActivationSpec
	if err := json.Unmarshal([]byte(key.Activation.Identity()), &req); err != nil {
		return fmt.Errorf("decode activation: %w", err)
	}
	l.rows = slices.DeleteFunc(l.rows, func(row proof.StageProgress) bool { return row.Key == key })
	for _, id := range ids {
		if id == l.missing {
			continue
		}
		result := v1.ProofRecord_OUTCOME_SUCCEEDED
		if id == "deployment" {
			result = l.after
		}
		var doubts []string
		if id == l.uncertain {
			doubts = []string{"missing coverage"}
		}
		l.rows = append(l.rows, proof.StageProgress{Key: key, Obligation: id, Revision: 1, Disposition: proof.Settled,
			RequestID: "request", ApplicationID: "application", VerdictID: "review", Verdicts: &v1.ProofRecord_Verdicts{
				Receiver: &v1.ProofRecord_Consumer{
					Scope:      &v1.ProofRecord_Scope{Change: req.Change, Candidate: req.Candidate},
					Obligation: id,
				},
				Execution: &v1.ProofRecord_Verdict{Outcome: v1.ProofRecord_OUTCOME_SUCCEEDED, Uncertainties: doubts},
				Assertion: &v1.ProofRecord_Verdict{Outcome: result, Uncertainties: doubts},
			}})
	}
	if l.during != nil {
		l.during()
		l.during = nil
	}
	return nil
}

func (l *releaseLedger) InspectDelivery(
	_ context.Context,
	_ proof.RunAuthority,
	activation proof.Activation,
) ([]proof.StageProgress, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inspections++
	var rows []proof.StageProgress
	for _, row := range l.rows {
		if row.Key.Activation == activation {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func TestProofReleaseBarrier(t *testing.T) {
	t.Parallel()
	t.Run("no merge and queued launch", proofFastForward)
	t.Run("edited integration", proofEdited)
	for _, name := range []string{"clean merge launch", "edited merge launch"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			proofMergeLaunch(t, name == "edited merge launch")
		})
	}
	t.Run("reprepare still ancestor", proofReprepare)
	t.Run("resumed attempt", proofResume)
	for _, mode := range []string{"missing solution", "missing regression", "stale input", "unavailable", "uncertain"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			w := newKindWorld(t, &recordingEnding{}, pushMainStep())
			l := w.ledger
			switch mode {
			case "missing solution":
				l.missing = "solution"
			case "missing regression":
				l.missing = "regression"
			case "stale input":
				l.during = func() { l.input = "changed" }
			case "uncertain":
				l.during = func() { l.rows[0].Verdicts.Assertion.Uncertainties = []string{"missing coverage"} }
			case "unavailable":
				w.runner.proofStages = enginehost.NewProofStages(nil)
			}
			logs := w.pass()
			if len(w.fakes.checks.calls) != 0 || w.flowOf(runEpic).Epic.Phase != store.PhaseStopped {
				t.Fatalf("unsafe publication or no stop: %v %s", w.fakes.checks.calls, logs)
			}
		})
	}
	t.Run("uncertain success before publication", func(t *testing.T) { proofUncertainSuccess(t, false) })
	t.Run("uncertain success after publication", func(t *testing.T) { proofUncertainSuccess(t, true) })
	t.Run("post-release undetermined and fresh resume", proofAfter)
}

// TestReleaseWorkCounts exercises a stationary candidate, including the
// holder launch fence of each typed step. The ledger records calls at the
// release service boundary. A drive need not start a new physical check.
func TestReleaseWorkCounts(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, nil, pushMainStep(), tagKindStep(),
		lanternStep("", 60), lanternStep("controller", 60), lanternStep("controller", 60))
	// Persist the terminal state so another interpreter pass cannot repeat the published check.
	w.runner.ending = w.s
	ledger := w.ledger
	origin := nodeGit(t, w.repo, "rev-parse", "main")
	w.pass()
	head := runAt(t, w.s, releaseNodePath).Revision
	for i := 1; i <= 5; i++ {
		checks := w.fakes.checks.calls
		if len(checks) != i || checks[i-1].ID != w.stepID(i) || checks[i-1].Revision != head {
			t.Fatalf("publication %d: checks %+v", i, checks)
		}
		lease, err := w.runner.releaseLaunch(t.Context(), checks[i-1])
		if err != nil || (i == 1 && lease != origin) || (i > 1 && lease != "") {
			t.Fatalf("publication %d: lease %q error %v", i, lease, err)
		}
		if len(ledger.drives) != i || ledger.drives[i-1] != "suite" || ledger.inspections != 2*i {
			t.Fatalf("publication %d: drives %v inspections %d", i, ledger.drives, ledger.inspections)
		}
		w.endCheck(w.stepID(i), 0, "postcondition holds", "")
		w.pass()
	}
	w.pass()
	phase := w.flowOf(runEpic).Epic.Phase
	if phase != "released" ||
		len(w.fakes.checks.calls) != 5 || len(w.fakes.steps.calls) != 0 ||
		len(ledger.drives) != 6 || ledger.drives[5] != "published" || ledger.inspections != 11 {
		t.Fatalf("phase %s checks %d agent steps %d drives %v inspections %d", phase,
			len(w.fakes.checks.calls), len(w.fakes.steps.calls), ledger.drives, ledger.inspections)
	}
	t.Logf("typed steps 5, agent steps 0, proof drives %v, inspections %d", ledger.drives, ledger.inspections)
}

func proofFastForward(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, &recordingEnding{}, pushMainStep())
	origin := nodeGit(t, w.repo, "rev-parse", "main")
	l := w.ledger
	logs := w.pass()
	if len(w.fakes.checks.calls) != 1 || len(l.requests) == 0 {
		t.Fatalf("no proof or start: %v %s", l.requests, logs)
	}
	check := w.fakes.checks.calls[0]
	req := l.requests[0]
	if req.Origin != origin || req.Branch != "refs/heads/main" || req.Tip != check.Revision ||
		req.Candidate != req.Tip ||
		!slices.ContainsFunc(l.rows, func(row proof.StageProgress) bool { return row.Obligation == "regression" }) {
		t.Fatalf("wrong receiver %+v %v", req, l.rows)
	}
	if got, err := w.runner.releaseLaunch(t.Context(), check); err != nil || got != origin {
		t.Fatalf("push lease %s: %v", got, err)
	}
	pair := l.rows[0].Verdicts
	for _, verdict := range []*v1.ProofRecord_Verdict{pair.Execution, pair.Assertion} {
		verdict.Uncertainties = []string{"coverage unresolved"}
		if lease, err := w.runner.releaseLaunch(t.Context(), check); err == nil || lease != "" {
			t.Errorf("uncertain verdict authorized launch with lease %q: %v", lease, err)
		}
		verdict.Uncertainties = nil
	}
	receiver := pair.Receiver
	receiver.Scope.Candidate = origin
	if _, err := w.runner.releaseLaunch(t.Context(), check); err == nil {
		t.Fatal("accepted verdict for a different candidate")
	}
	receiver.Scope.Candidate = req.Candidate
	l.input = "changed in queue"
	if _, err := w.runner.releaseLaunch(t.Context(), check); err == nil {
		t.Fatal("launched with obsolete inputs")
	}
	l.input = "initial"
	if err := w.s.PauseEpic(t.Context(), runEpic, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.runner.releaseLaunch(t.Context(), check); err == nil {
		t.Fatal("launched after owner paused release")
	}
}

func proofEdited(t *testing.T) {
	t.Parallel()
	w := newConflictWorld(t)
	l := activateMerge(w.releaseWorld, w.tip)
	w.pass()
	merge := w.commitMerge()
	w.endIntegrator(merge)
	if len(l.requests) == 0 || !w.releaseStepStarted(w.stepID(1)) {
		t.Fatalf("no integration proof or start: %s", w.logs)
	}
	req := l.requests[0]
	if req.Candidate != merge || req.Tip != w.tip || req.Origin != w.origin {
		t.Fatalf("wrong merge bases %+v", req)
	}
}

func proofReprepare(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, &recordingEnding{}, pushMainStep())
	nodeGit(t, w.repo, "checkout", "-q", nodeBranchName)
	middle := nodeGit(t, w.repo, "rev-parse", "HEAD")
	nodeWrite(t, w.repo, "next", "edit")
	nodeGit(t, w.repo, "add", "next")
	nodeGit(t, w.repo, "commit", "-qm", "next")
	head := nodeGit(t, w.repo, "rev-parse", "HEAD")
	l := w.ledger
	l.during = func() { nodeGit(t, w.repo, "push", "origin", middle+":refs/heads/main") }
	logs := w.pass()
	if len(w.fakes.checks.calls) != 1 ||
		!slices.ContainsFunc(
			l.requests,
			func(q ReleaseRequest) bool { return q.Generation == 1 && q.Origin == middle && q.Candidate == head },
		) {
		t.Fatalf("new generation missing %+v %s", l.requests, logs)
	}
}

func proofResume(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, &recordingEnding{}, rollbackTagStep())
	l := w.ledger
	w.pass()
	w.stopAtFirstStep()
	if err := w.s.ReleaseEpic(t.Context(), runEpic, store.Maker{}, runClock()); err != nil {
		t.Fatal(err)
	}
	l.missing = "solution"
	w.pass()
	if len(l.requests) == 0 || l.requests[len(l.requests)-1].Attempt != 1 ||
		w.flowOf(runEpic).Epic.Phase != store.PhaseStopped {
		t.Fatalf("resumed with stale credit %+v", l.requests)
	}
}

// The reviewer's one uncertainty applies to both successful verdicts. At
// position zero this still stops for the planner, unlike an UNKNOWN assertion.
func proofUncertainSuccess(t *testing.T, after bool) {
	t.Helper()
	t.Parallel()
	ending := &recordingEnding{}
	w := newKindWorld(t, ending, pushMainStep())
	l := w.ledger
	wantChecks, obligation := 0, "regression"
	if after {
		w.pass()
		w.endCheck(w.stepID(1), 0, "published", "")
		wantChecks, obligation = 1, "deployment"
	}
	l.uncertain = obligation
	logs := w.pass()
	epic := w.flowOf(runEpic).Epic
	if epic.Phase != store.PhaseStopped ||
		!strings.Contains(epic.Parked, obligation+" has unresolved proof uncertainties") ||
		len(w.fakes.checks.calls) != wantChecks ||
		len(ending.calls) != 0 {
		t.Fatalf("phase %s, reason %q, checks %d, endings %v: %s", epic.Phase, epic.Parked,
			len(w.fakes.checks.calls), ending.calls, logs)
	}
}

func proofAfter(t *testing.T) {
	t.Parallel()
	ending := &recordingEnding{}
	w := newKindWorld(t, ending, pushMainStep())
	l := w.ledger
	w.pass()
	l.after = v1.ProofRecord_OUTCOME_UNKNOWN
	w.endCheck(w.stepID(1), 0, "published", "")
	logs := w.pass()
	if len(ending.calls) != 0 || w.flowOf(runEpic).Epic.Phase != store.PhaseVerifying {
		t.Fatalf("did not verify: %+v %s", l.requests, logs)
	}
	if err := w.s.ReleaseEpic(t.Context(), runEpic, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
		t.Fatal(err)
	}
	l.after = v1.ProofRecord_OUTCOME_FAILED
	w.pass()
	if len(ending.calls) != 0 || w.flowOf(runEpic).Epic.Phase != store.PhaseStopped ||
		!slices.ContainsFunc(l.requests, func(q ReleaseRequest) bool { return q.AfterRelease && q.Attempt == 1 }) {
		t.Fatalf("fresh failure ignored: %+v", l.requests)
	}
}

func proofMergeLaunch(t *testing.T, edited bool) {
	t.Helper()
	world := newReleaseWorld(t, &recordingEnding{})
	world.createEpic(runEpic, store.PhaseClean, pushMainStep())
	remote := mergeRemote(t, world.repo)
	file, other := "change", "target"
	if edited {
		file, other = "README", "README"
	}
	w := conflictWorld{
		releaseWorld: world,
		tip:          nodeEpicBranch(t, world.repo, file),
		origin:       mergeOriginCommit(t, remote, other),
	}
	activateMerge(world, w.tip)
	w.pass()
	var head string
	if edited {
		head = w.commitMerge()
		w.endIntegrator(head)
	} else {
		head = w.integrateClean(w.integratorID())
	}
	if len(w.fakes.checks.calls) != 2 {
		t.Fatalf("expected a merge check followed by a push: %s", w.logs)
	}
	check := w.fakes.checks.calls[1]
	if lease, err := w.runner.releaseLaunch(
		t.Context(),
		check,
	); err != nil || lease != w.origin ||
		check.Revision != head {
		t.Fatalf("launch %s with lease %s: %v", check.Revision, lease, err)
	}
	execStoreFile(
		t,
		w.path,
		"UPDATE epic_node_runs SET revision=$1 WHERE epic=$2 AND path=$3",
		w.tip,
		runEpic,
		check.Path,
	)
	if _, err := w.runner.releaseLaunch(t.Context(), check); err == nil {
		t.Fatal("launched after the node revision was substituted")
	}
}

// A restarted controller must verify both the held review and its proof.
func TestReleaseLaunchReviewRecovery(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, &recordingEnding{})
	mergeRemote(t, w.repo)
	nodeEpicBranch(t, w.repo, "epic.txt")
	w.runner.reviewers = &releaseReviewers{}
	w.createReviewedEpic(defaultReleaseReviewer(t, true), pushMainStep())
	w.pass()
	w.endStep(w.reviewID(), "done", "done", map[string]any{"status": "done"})
	w.pass()
	if len(w.fakes.checks.calls) != 1 {
		t.Fatalf("queued checks %v", w.fakes.checks.calls)
	}
	// Reopen the persisted state. The fixture supplies proof resolution,
	// so the only owner reads are launch and the pinned live recheck.
	count, calls := storetest.Counting()
	recovered, err := store.Open(t.Context(), w.path, storetest.NoSync(), count)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := recovered.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	w.runner.store = recovered
	check := w.fakes.checks.calls[0]
	if _, err := w.runner.releaseLaunch(t.Context(), check); err != nil {
		t.Fatalf("approved launch: %v", err)
	}
	if calls.Reads("GetEpicNodeRun") != 2 || calls.Reads("ReleaseCheckIDs") != 1 ||
		calls.Reads("ListEpicNodeRuns") != 0 || calls.Reads("ListEpicNodeChecks") != 0 {
		t.Fatalf("node reads %d, check IDs %d, all nodes %d, all checks %d",
			calls.Reads("GetEpicNodeRun"), calls.Reads("ReleaseCheckIDs"),
			calls.Reads("ListEpicNodeRuns"), calls.Reads("ListEpicNodeChecks"))
	}
	tampered := check
	tampered.Argv = append(slices.Clone(check.Argv), "-unexpected")
	if _, err := w.runner.releaseLaunch(t.Context(), tampered); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("changed invocation: %v", err)
	}
	maker := store.Maker{By: store.MakerOwner}
	if err := recovered.PauseEpic(t.Context(), runEpic, maker, runClock()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.runner.releaseLaunch(t.Context(), check); !errors.Is(err, proof.ErrStale) {
		t.Errorf("paused release: %v", err)
	}
	if err := recovered.ResumeEpic(t.Context(), runEpic, maker, runClock()); err != nil {
		t.Fatal(err)
	}
	execStoreFile(t, w.path,
		"UPDATE epic_release_runs SET finish='engine_restarted' WHERE epic=$1 AND part='review'", runEpic)
	if _, err := w.runner.releaseLaunch(t.Context(), check); err == nil {
		t.Fatal("launched with an interrupted approval")
	}
}

// NodeChecks stores a rejected launch as NotRun. The planner can resume at
// the unstarted step, with new proof and without repeating a landed push.
func TestReleaseFenceRecovery(t *testing.T) {
	t.Parallel()
	w := newReplanStepsWorld(t, nil, pushMainStep(), tagKindStep())
	ledger := w.ledger
	w.pass()
	w.passCheck(1, "published")
	if len(w.fakes.checks.calls) != 2 {
		t.Fatalf("missing queued tag: %v", w.fakes.checks.calls)
	}
	check := w.fakes.checks.calls[1]
	ledger.input = "moved while queued"
	_, err := w.runner.releaseLaunch(t.Context(), check)
	if err == nil {
		t.Fatal("queued tag launched without applicable proof")
	}
	end := store.NodeCheckEnd{NotRun: "could not start: release fence: " + err.Error()}
	if err := w.s.EndNodeCheck(t.Context(), check.ID, end, runClock()); err != nil {
		t.Fatal(err)
	}
	w.pass()
	epic := w.flowOf(runEpic).Epic
	if epic.Phase != store.PhaseStopped || !strings.Contains(epic.Parked, end.NotRun) {
		t.Fatalf("missing fence stop: %s %s", epic.Phase, epic.Parked)
	}
	requireRefusalPlannerPark(t, w.s, epic.Parked)
	if _, err := w.runner.releaseLaunch(t.Context(), check); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("parked node: %v", err)
	}
	w.answerStop(store.EpicActionInput{Kind: store.ActionResumeRelease, Reason: "measure the changed inputs"})
	calls := w.fakes.checks.calls
	if len(calls) != 3 || calls[2].ID != w.stepID(2) || calls[2].ID == check.ID || len(ledger.drives) != 3 {
		t.Fatalf("expected a fresh tag proof and attempt: %v, %v", ledger.drives, calls)
	}
	if _, err := w.runner.releaseLaunch(t.Context(), calls[2]); err != nil {
		t.Fatal(err)
	}
}

// An existing queued command and a matching argv cannot substitute for
// release proof when recovering a candidate with no pinned policy.
func TestReleaseLaunchRefusesMissingPolicy(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, &recordingEnding{})
	mergeRemote(t, w.repo)
	head := nodeEpicBranch(t, w.repo, "epic.txt")
	step := pushMainStep()
	w.storeReleaseEpic(releaseFlow, runBase, runEpic, store.PhaseClean, step)
	w.pass()
	epic := w.flowOf(runEpic).Epic
	if len(w.fakes.checks.calls) != 0 || epic.Phase != store.PhaseStopped ||
		!strings.Contains(epic.Parked, "release proof") {
		t.Errorf(
			"missing proof must stop before queueing: checks %d, phase %s, reason %q",
			len(w.fakes.checks.calls),
			epic.Phase,
			epic.Parked,
		)
	}
	check := store.NodeCheck{ID: w.stepID(1), Epic: runEpic, Path: releaseNodePath, Revision: head,
		Argv: releasestep.Argv(step.Kind, step.Params, head, epic.Title), OnController: onController(step)}
	if _, err := w.runner.releaseLaunch(t.Context(), check); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("queued push without its policy: %v", err)
	}
}

func TestReleaseLaunchChecksCurrentPosition(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, &recordingEnding{}, pushMainStep(), tagKindStep())
	w.pass()
	push := w.fakes.checks.calls[0]
	w.endCheck(push.ID, 0, "published", "")
	w.pass()
	if _, err := w.runner.releaseLaunch(t.Context(), push); !errors.Is(err, proof.ErrStale) {
		t.Errorf("completed push: %v", err)
	}
	tag := w.fakes.checks.calls[1]
	if _, err := w.runner.releaseLaunch(t.Context(), tag); err != nil {
		t.Fatalf("current tag: %v", err)
	}
	if err := w.s.StopRelease(
		t.Context(),
		runEpic,
		tag.Path,
		runAt(t, w.s, tag.Path).Attempt,
		"park",
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	if _, err := w.runner.releaseLaunch(t.Context(), tag); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("parked node: %v", err)
	}
}

// A held Change starts on its predecessor's release. The agreement still owns
// the original proof pin even though the checkout and execution base advanced.
func TestReleaseRequestKeepsAgreementAcrossHeldStart(t *testing.T) {
	t.Parallel()
	flow := store.ReleaseAuthority{
		Epic: store.ChangeRow{Phase: store.PhaseReleasing, Base: "advanced", StoredBase: "execution",
			ProofPin: &proof.Pin{Base: "accepted"}, ReleaseSteps: []store.EpicReleaseStep{pushMainStep()}},
		Run: store.NodeRun{Kind: "release", State: store.NodeRunning, Attempt: 1, Revision: "head"},
		Releases: []store.ReleaseRun{{Part: store.ReleasePartCandidate, Attempt: 1, Passed: true,
			Head: "head", Start: "tip", Evidence: "0 advanced refs/heads/main"}},
	}
	check := func(want string) {
		t.Helper()
		request, err := releaseRequest(flow, flow.Run, 1, "head", "main", nil)
		if err != nil || request.AgreementBase != want || request.ExecutionBase != "execution" {
			t.Errorf("agreement %q, execution %q, error %v, want %q and execution",
				request.AgreementBase, request.ExecutionBase, err, want)
		}
	}
	check("accepted")
	flow.Epic.WriterUpgrade = &store.WriterUpgrade{AgreementBase: "original"}
	check("original")
	flow.Epic.ProofPin = nil
	if _, err := releaseRequest(flow, flow.Run, 1, "head", "main", nil); !errors.Is(err, proof.ErrUnavailable) {
		t.Fatalf("without a proof pin: %v", err)
	}
}

func TestUnpublishedUndeterminedResumesBeforeLanding(t *testing.T) {
	t.Parallel()
	w, _, _ := unpublishedWorld(t, false)
	w.ledger.after = v1.ProofRecord_OUTCOME_UNKNOWN
	logs := w.pass()
	if epic := w.flowOf(runEpic).Epic; epic.Phase != store.PhaseVerifying || !epic.Landing.IsZero() {
		t.Fatalf("phase %s, landing %v before proof: %s", epic.Phase, epic.Landing, logs)
	}
	if err := w.s.ReleaseEpic(t.Context(), runEpic, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
		t.Fatal(err)
	}
	w.ledger.after = v1.ProofRecord_OUTCOME_SUCCEEDED
	logs = w.pass()
	if epic := w.flowOf(
		runEpic,
	).Epic; epic.Phase != phaseDone || epic.Landing.IsZero() ||
		len(w.fakes.checks.calls) != 0 {
		t.Fatalf("phase %s, landing %v after proof: %s", epic.Phase, epic.Landing, logs)
	}
}

func TestEngineerReturnWithNoPublishingSteps(t *testing.T) {
	t.Parallel()
	epic := store.ChangeRow{ID: runEpic, StoredBase: "head", Tasks: []store.ChangeTask{{Seq: 1}}}
	request := &enginehost.CandidateCorrectionError{Change: runEpic, Candidate: "head"}
	if !canReturnCandidate(epic, request, 0, authorizeShipment, "") {
		t.Error("refusal ignored at the only barrier")
	}
	request.Candidate = "merge"
	if canReturnCandidate(epic, request, 0, authorizeShipment, "") {
		t.Error("stale refusal")
	}
	epic.ReleaseSteps = []store.EpicReleaseStep{{}}
	if !canReturnCandidate(epic, request, 1, authorizeShipment, "merge") {
		t.Error("merge refused")
	}
	if canReturnCandidate(epic, request, 0, authorizeShipment, "merge") ||
		canReturnCandidate(epic, request, 1, launchShipment, "merge") {
		t.Error("returned after publication or during launch")
	}
}
