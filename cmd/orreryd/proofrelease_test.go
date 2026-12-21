package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestReleaseReviewInstalled(t *testing.T) {
	t.Parallel()
	h := &sessionHost{proofRuns: &enginehost.ProofCoordinator{}}
	service, st := &productionStages{}, &store.Store{}
	h.installReleaseReview(service, st)
	if review, ok := h.proofRuns.Release.(*releaseReview); !ok || review.stages != service || review.facts != st {
		t.Fatal("release claims must use the integrated review with this controller's stages and store")
	}
}

// The review judges only release claims under the activation's own actor, before reading anything.
func TestReleaseReviewRefusesOtherAuthority(t *testing.T) {
	t.Parallel()
	release, err := proof.FreezeActivation(
		proof.ActivationSpec{Actor: "director", Authority: "pin", Change: "c", Node: "release", Candidate: "tip"},
	)
	if err != nil {
		t.Fatal(err)
	}
	claims := []enginehost.ReleaseClaim{{}}
	for name, auth := range map[string]proof.RunAuthority{
		"another stage": authorityFor(proof.StageKey{Activation: release, Stage: "fulfillment"}, "director"),
		"another actor": authorityFor(proof.StageKey{Activation: release, Stage: "release"}, "someone"),
		"no activation": authorityFor(proof.StageKey{Stage: "release"}, "director"),
	} {
		// No store is installed: any read would fail differently.
		r := &releaseReview{stages: &productionStages{}}
		if _, err := r.JudgeRelease(t.Context(), auth, claims); !errors.Is(err, proof.ErrForbidden) {
			t.Errorf("%s: %v", name, err)
		}
	}
	r := &releaseReview{stages: &productionStages{}}
	auth := authorityFor(proof.StageKey{Activation: release, Stage: "release"}, "director")
	if _, err := r.JudgeRelease(t.Context(), auth, nil); !errors.Is(err, proof.ErrForbidden) {
		t.Fatalf("judged an empty release review: %v", err)
	}
}

func authorityFor(key proof.StageKey, actor string) proof.RunAuthority {
	var auth proof.RunAuthority
	auth.Access.Principal.ID = actor
	auth.Access.Stage = key
	return auth
}

func dutyNames(duties []enginehost.ReleaseDuty) []string {
	names := make([]string, 0, len(duties))
	for _, d := range duties {
		names = append(names, d.Name)
	}
	return names
}

func dutyNamed(t *testing.T, duties []enginehost.ReleaseDuty, name string) enginehost.ReleaseDuty {
	t.Helper()
	i := slices.IndexFunc(duties, func(d enginehost.ReleaseDuty) bool { return d.Name == name })
	if i < 0 {
		t.Fatalf("no duty %s in %v", name, dutyNames(duties))
	}
	return duties[i]
}

// The integrated review's duties come from the Change's pinned roster, never orrery's defaults. The private ordinary
// contract disables the five defaults: none of them comes back, the review keeps its own conformance, performance,
// security, assurance and release duties, and every reviewer the project or contract enables at the epic or release
// stage becomes a duty with its own obligations and role text. A task-stage reviewer keeps its own task review.
func TestReleaseDutiesFollowThePinnedRoster(t *testing.T) {
	t.Parallel()
	contract := make([]reviewers.Entry, 0, 6)
	for i, name := range []string{"floor", "conformance", "integration", "security", "release"} {
		contract = append(contract, reviewers.Entry{Source: "change_create", Index: i, Name: name, Enabled: new(false)})
	}
	contract = append(contract, reviewers.Entry{
		Source: "change_create", Index: len(contract), Name: "query_cost", Stage: []string{reviewers.StageRelease},
		Agent: new("dba"), Must: []string{"Every new query is bounded by an index."},
	})
	project := []reviewers.Entry{
		{
			Source: ".orrery/project.toml", Name: "test_parsimony", Stage: []string{reviewers.StageEpic},
			Model: new("sonnet"), Prompt: new("You keep tests lean."),
			MustNot: []string{"The change adds a redundant test."},
		},
		{
			Source: ".orrery/project.toml", Index: 1, Name: "lint_task", Stage: []string{reviewers.StageTask},
			Agent: new("linter"), Must: []string{"Lint passes."},
		},
	}
	roster, err := reviewers.Merge(reviewers.Defaults(), project, contract)
	if err != nil {
		t.Fatal(err)
	}
	duties := releaseDuties(roster, []string{"Never print goodbye."}, nil)
	want := []string{"conformance", "performance", "security", "assurance", "release", "test_parsimony", "query_cost"}
	if got := dutyNames(duties); !slices.Equal(got, want) {
		t.Fatalf("duties %v, want %v", got, want)
	}
	defaults, err := reviewers.Merge(reviewers.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range duties {
		if len(d.Must) == 0 && len(d.MustNot) == 0 {
			t.Errorf("duty %s gives the reviewer nothing to check", d.Name)
		}
		for _, rev := range defaults {
			if d.Prompt != "" && d.Prompt == rev.Prompt ||
				slices.ContainsFunc(slices.Concat(d.Must, d.MustNot), func(s string) bool {
					return slices.Contains(rev.Must, s) || slices.Contains(rev.MustNot, s)
				}) {
				t.Errorf("duty %s brings back the disabled default %s", d.Name, rev.Name)
			}
		}
	}
	parsimony := dutyNamed(t, duties, "test_parsimony")
	if parsimony.Prompt != "You keep tests lean." ||
		!slices.Equal(parsimony.MustNot, []string{"The change adds a redundant test."}) {
		t.Fatalf("project reviewer duty %+v", parsimony)
	}
	cost := dutyNamed(t, duties, "query_cost")
	if !slices.Equal(cost.Must, []string{"Every new query is bounded by an index."}) {
		t.Fatalf("contract reviewer duty %+v", cost)
	}
}

// A roster that keeps a default enabled joins it to the integrated duty of the same name, with the contract's
// exclusions, so no duty appears twice and none is dropped.
func TestReleaseDutiesJoinAnEnabledDefault(t *testing.T) {
	t.Parallel()
	roster, err := reviewers.Merge(reviewers.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	duties := releaseDuties(roster, []string{"Never print goodbye."}, nil)
	want := []string{"conformance", "performance", "security", "assurance", "release", "integration"}
	if got := dutyNames(duties); !slices.Equal(got, want) {
		t.Fatalf("duties %v, want %v", got, want)
	}
	conformance := dutyNamed(t, duties, "conformance")
	for _, must := range []string{
		"The change does something the contract did not ask for.",
		"The change does what this entry rules out: Never print goodbye.",
	} {
		if !slices.Contains(conformance.MustNot, must) {
			t.Errorf("conformance duty lacks %q: %v", must, conformance.MustNot)
		}
	}
	if conformance.Prompt == "" || dutyNamed(t, duties, "integration").Prompt == "" {
		t.Fatal("an enabled default's role text was dropped")
	}
	if strings.Contains(strings.Join(dutyNames(duties), " "), "floor") {
		t.Fatal("the task-stage floor reviewer became a release duty")
	}
}

// releaseFactsFake is the live release a review is judged against, which a test moves during the review.
type releaseFactsFake struct {
	delivery *v1.DeliveryRecord
	flow     store.ReleaseAuthority
	attempt  store.EpicFlow
}

func (f *releaseFactsFake) Delivery(context.Context, *v1.DeliveryGetRequest) (*v1.DeliveryRecord, error) {
	return proto.CloneOf(f.delivery), nil
}

func (f *releaseFactsFake) ReleaseAuthority(context.Context, string, string, bool) (store.ReleaseAuthority, error) {
	flow := f.flow
	flow.Releases = slices.Clone(f.flow.Releases)
	return flow, nil
}

func (f *releaseFactsFake) EpicFlow(context.Context, string) (store.EpicFlow, error) {
	return f.attempt, nil
}

func (f *releaseFactsFake) OrdinaryEvidence(context.Context, string) (string, error) {
	return "retained evidence", nil
}

// newReleaseFacts is a release of candidate tip at attempt 1, on agreement v2 plan 3, whose integration stored tip.
func newReleaseFacts() *releaseFactsFake {
	return &releaseFactsFake{
		delivery: &v1.DeliveryRecord{Contract: "C1", Version: 2, Plan: &v1.DeliveryPlan{Revision: 3}},
		flow: store.ReleaseAuthority{
			Run: store.NodeRun{Path: "release", Kind: "release", State: store.NodeRunning, Attempt: 1, Revision: "tip"},
			Releases: []store.ReleaseRun{{
				Part: store.ReleasePartCandidate, Attempt: 1, Passed: true, Head: "tip", Start: "branch",
				Evidence: "0 origin-head refs/heads/main",
			}},
		},
		attempt: store.EpicFlow{Epic: store.ChangeRow{StoredBase: "tip"}},
	}
}

// A release that moves while its reviewer works commits none of that review's verdicts: the agreement, the release
// selection and the integrated candidate are read again once the review returns, and a moved one is stale.
func TestReleaseReviewRefusesAReleaseThatMovedDuringReview(t *testing.T) {
	t.Parallel()
	spec := proof.ActivationSpec{
		Actor: "director", Change: "c", Node: "release", Candidate: "tip", Attempt: 1,
		Effective: proof.AgreementRevision{Contract: "C1", Version: 2, Plan: 3},
	}
	judged := []enginehost.ReleaseVerdict{{Decision: &proof.Record{Id: "apply-claim/decision"}}}
	for name, move := range map[string]func(*releaseFactsFake){
		"unmoved":           func(*releaseFactsFake) {},
		"agreement amended": func(f *releaseFactsFake) { f.delivery.Version = 3 },
		"plan revised":      func(f *releaseFactsFake) { f.delivery.Plan.Revision = 4 },
		"selection moved": func(f *releaseFactsFake) {
			f.flow.Run.Revision, f.flow.Releases[0].Head = "newer", "newer"
		},
		"integration moved": func(f *releaseFactsFake) { f.attempt.Epic.StoredBase = "newer" },
	} {
		facts := newReleaseFacts()
		r := &releaseReview{stages: &productionStages{}, facts: facts}
		reviews := 0
		review := func(
			context.Context, enginehost.ReleaseBrief, []enginehost.ReleaseClaim,
		) ([]enginehost.ReleaseVerdict, error) {
			reviews++
			move(facts)
			return judged, nil
		}
		verdicts, err := r.judge(t.Context(), spec, enginehost.ReleaseBrief{}, nil, review)
		switch {
		case reviews != 1:
			t.Errorf("%s: %d reviews", name, reviews)
		case name == "unmoved" && (err != nil || len(verdicts) != 1 || verdicts[0].Decision != judged[0].Decision):
			t.Errorf("%s: lost the review's verdicts: %v %v", name, verdicts, err)
		case name != "unmoved" && (!errors.Is(err, proof.ErrStale) || verdicts != nil):
			t.Errorf("%s: committed verdicts for a moved release: %v %v", name, verdicts, err)
		}
	}
}

// mergedPrepare is the prepare result of a release whose integrated tip lacks origin's moved main, so the release
// integrator makes the candidate.
func mergedPrepare(t *testing.T, result kinds.ReleaseResult) string {
	t.Helper()
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// newMergedRelease is a release whose integration stored "integrated" while a neighbor moved origin's main to "moved".
// The prepare handed the release to the integrator, whose passed round 1 of attempt 1 merged "moved" into the
// integrated tip as "merge", recorded as the selected candidate. The activation was resolved on that selection.
func newMergedRelease(t *testing.T) (*releaseFactsFake, proof.ActivationSpec) {
	t.Helper()
	facts := &releaseFactsFake{
		delivery: &v1.DeliveryRecord{Contract: "C1", Version: 2, Plan: &v1.DeliveryPlan{Revision: 3}},
		flow: store.ReleaseAuthority{
			Run: store.NodeRun{
				Path: "release", Kind: "release", State: store.NodeRunning, Attempt: 1, Revision: "merge",
				Result: mergedPrepare(t, kinds.ReleaseResult{
					Behind: true, Tip: "integrated", Origin: "moved", Branch: "refs/heads/main",
				}),
			},
			Releases: []store.ReleaseRun{
				{
					Part: store.ReleasePartCandidate, Attempt: 1, Passed: true, Start: "integrated", Head: "merge",
					Commits: []string{"merge"}, Evidence: "0 moved refs/heads/main",
				},
				{
					Part: store.ReleasePartIntegrator, Position: 1, Attempt: 1, Step: "release integrator",
					Start: "integrated", Head: "merge", End: "done", Commits: []string{"merge"}, Passed: true,
					Reason:   "gate check ran on the merged tree",
					Evidence: "clean merge of moved; go test ./... passed",
				},
			},
		},
		attempt: store.EpicFlow{Epic: store.ChangeRow{ID: "c", StoredBase: "integrated", Phase: store.PhaseReleasing,
			ProofPin:    &proof.Pin{Authority: "reviewed", SHA256: "declaration", Base: "base"},
			ProofStages: &proof.StagePin{SHA256: "policy"}}},
	}
	spec := proof.ActivationSpec{
		Actor:             "director",
		Authority:         "reviewed",
		DeclarationDigest: "declaration",
		PolicyDigest:      "policy",
		AgreementBase:     "base",
		Change:            "c",
		Node:              "release",
		Candidate:         "merge",
		Attempt:           1,
		ExecutionBase:     "integrated",
		TargetRef:         "refs/heads/main",
		Effective:         proof.AgreementRevision{Contract: "C1", Version: 2, Plan: 3},
	}
	spec.InputDigest = selectionDigest(t, facts)
	facts.attempt.Runs = []store.NodeRun{facts.flow.Run}
	facts.attempt.Releases = facts.flow.Releases
	facts.attempt.Steps = []store.StepRow{
		{
			ID:        kinds.IntegratorStepID(facts.flow.Run, facts.flow.Releases),
			Epic:      "c",
			Task:      "release",
			Revision:  "integrated",
			Schema:    interpret.OrdinaryIntegratorSchema,
			End:       "done",
			LoopRound: 1,
			Checks:    []store.StepCheck{{Name: "head", Round: 1, OK: true, Revision: "merge"}},
			Result:    releaseMergeAnswer(""),
		},
	}
	return facts, spec
}

// The integrator selects gates. Its checked revision belongs to the controller.
func releaseMergeAnswer(gates string) string {
	return `{"status":"done","resolutions":[],"other_changes":[],"reviews":[],` +
		`"evidence":"the two sides touch separate files","gates":[` + gates + `]}`
}

// selectionDigest is the digest of the release selection facts hold, which an activation resolved on them records.
func selectionDigest(t *testing.T, facts *releaseFactsFake) string {
	t.Helper()
	run := facts.flow.Run
	selection, err := store.ReleaseProofSelection(facts.flow.Releases, run.Attempt, run.Revision)
	if err != nil {
		t.Fatalf("release selection: %v", err)
	}
	return selection.Digest
}

// refusedFor fails t unless live refused the candidate with want, by the guard whose own refusal names reason. An
// empty reason is the bare sentinel of the selection's head check, which refuses before any integrator guard is read.
func refusedFor(t *testing.T, now releaseLive, err, want error, reason string) {
	t.Helper()
	if !errors.Is(err, want) || now.merge != nil {
		t.Fatalf("judged a candidate no integrator round vouches for: merge %+v, %v", now.merge, err)
	}
	if (reason == "" && err.Error() != want.Error()) || !strings.Contains(err.Error(), reason) {
		t.Fatalf("refused by another guard than %q: %v", reason, err)
	}
}

// A neighbor moved origin's main during review, so the release integrator merged it into the integrated head. The
// review judges that merge as the candidate: it is the integrator's exact passed round for the selected generation,
// made from the integrated tip, of the selected origin, recorded as the selected candidate on the approved selection.
// Any other candidate that is not the integrated head is refused, each by its own guard, named by that guard's reason:
// the activation is resolved again on the changed history wherever the selection still reads, so the digest alone does
// not refuse it.
func TestReleaseReviewJudgesOnlyTheIntegratorMergeOfAMovedTarget(t *testing.T) {
	t.Parallel()
	integrator := func(f *releaseFactsFake) *store.ReleaseRun { return &f.flow.Releases[1] }
	otherOrigin := mergedPrepare(t, kinds.ReleaseResult{Behind: true, Tip: "integrated", Origin: "other"})
	ownCandidate := mergedPrepare(t, kinds.ReleaseResult{Candidate: "merge", Tip: "integrated", Origin: "moved"})
	const (
		noPrepare = "the release's prepare records no integrator merge of origin moved into tip integrated"
		noRound   = "no single passed release integrator round 1 of attempt 1, generation 0, made it from tip"
	)
	for _, tc := range []struct {
		name   string
		facts  func(*releaseFactsFake)
		spec   func(*proof.ActivationSpec)
		want   error
		reason string
	}{
		{name: "integrator merge"},
		{
			name:   "merge had no controller head check",
			facts:  func(f *releaseFactsFake) { f.attempt.Steps[0].Checks = nil },
			want:   proof.ErrStale,
			reason: "release merge evidence",
		},
		{
			name:   "controller checked a different merge",
			facts:  func(f *releaseFactsFake) { f.attempt.Steps[0].Checks[0].Revision = "other" },
			want:   proof.ErrStale,
			reason: "release merge evidence",
		},
		{
			name:   "integration moved",
			facts:  func(f *releaseFactsFake) { f.attempt.Epic.StoredBase = "newer" },
			want:   proof.ErrStale,
			reason: "is not integrated head newer, and the integration moved from execution base integrated",
		},
		{
			name:   "activated on another integration",
			spec:   func(s *proof.ActivationSpec) { s.ExecutionBase = "older" },
			want:   proof.ErrStale,
			reason: "is not integrated head integrated, and the integration moved from execution base older",
		},
		{
			name:   "no integration recorded",
			facts:  func(f *releaseFactsFake) { f.attempt.Epic.StoredBase = "" },
			spec:   func(s *proof.ActivationSpec) { s.ExecutionBase = "" },
			want:   proof.ErrStale,
			reason: "the integration moved from execution base",
		},
		{
			name:   "selection is not the approved one",
			spec:   func(s *proof.ActivationSpec) { s.InputDigest = "older selection" },
			want:   proof.ErrStale,
			reason: "the release selection moved since the release was activated",
		},
		{
			name:   "merged tip is not the integration",
			facts:  func(f *releaseFactsFake) { f.attempt.Epic.StoredBase = "elsewhere" },
			spec:   func(s *proof.ActivationSpec) { s.ExecutionBase = "elsewhere" },
			want:   proof.ErrStale,
			reason: "its selected tip integrated is not the integrated head",
		},
		{
			name:   "prepare merged another origin",
			facts:  func(f *releaseFactsFake) { f.flow.Run.Result = otherOrigin },
			want:   proof.ErrStale,
			reason: noPrepare,
		},
		{
			name:   "prepare chose its own candidate",
			facts:  func(f *releaseFactsFake) { f.flow.Run.Result = ownCandidate },
			want:   proof.ErrStale,
			reason: noPrepare,
		},
		{
			name:   "candidate record is not the integrator's commit",
			facts:  func(f *releaseFactsFake) { f.flow.Releases[0].Commits = nil },
			want:   proof.ErrStale,
			reason: "the selected candidate is not attempt 1's integrator commit",
		},
		{
			name:   "integrator round failed",
			facts:  func(f *releaseFactsFake) { integrator(f).Passed = false },
			want:   proof.ErrStale,
			reason: noRound,
		},
		{
			name:   "integrator round of another generation",
			facts:  func(f *releaseFactsFake) { integrator(f).Position = 2 },
			want:   proof.ErrStale,
			reason: noRound,
		},
		{
			name:   "integrator round of an earlier attempt",
			facts:  func(f *releaseFactsFake) { integrator(f).Attempt = 0 },
			want:   proof.ErrStale,
			reason: noRound,
		},
		{
			name: "integrator round made another commit",
			facts: func(f *releaseFactsFake) {
				integrator(f).Head, integrator(f).Commits = "other", []string{"other"}
			},
			want:   proof.ErrStale,
			reason: noRound,
		},
		{
			name:   "integrator round from another tip",
			facts:  func(f *releaseFactsFake) { integrator(f).Start = "elsewhere" },
			want:   proof.ErrStale,
			reason: noRound,
		},
		{
			name:   "integrator round committed more than the candidate",
			facts:  func(f *releaseFactsFake) { integrator(f).Commits = []string{"merge", "extra"} },
			want:   proof.ErrStale,
			reason: noRound,
		},
		{
			name:   "integrator round keeps no account",
			facts:  func(f *releaseFactsFake) { integrator(f).Evidence = " " },
			want:   proof.ErrUnavailable,
			reason: "its release integrator round retains no account of the merge",
		},
		{
			name: "integrated head judged under the merged selection",
			spec: func(s *proof.ActivationSpec) { s.Candidate = "integrated" },
			want: proof.ErrStale,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			facts, spec := newMergedRelease(t)
			if tc.facts != nil {
				tc.facts(facts)
				spec.InputDigest = selectionDigest(t, facts)
			}
			if tc.spec != nil {
				tc.spec(&spec)
			}
			r := &releaseReview{stages: &productionStages{}, facts: facts}
			now, err := r.live(t.Context(), spec)
			if tc.want != nil {
				refusedFor(t, now, err, tc.want, tc.reason)
				return
			}
			if err != nil || now.merge == nil || now.merge.round.Head != "merge" || now.merge.generation != 0 ||
				now.merge.result.Origin != "moved" {
				t.Fatalf("refused the integrator's merge: merge %+v, %v", now.merge, err)
			}
		})
	}
}

// The store keeps one release run per part, position and attempt (InsertEpicReleaseRun does nothing on a conflict),
// so no read returns two integrator rounds under one key. integratorRound still refuses such a history instead of
// choosing one: here an earlier record under the key made another commit, and the later one is the round the selection
// names, which the review would accept on its own.
func TestReleaseReviewRefusesTwoIntegratorRoundsUnderOneKey(t *testing.T) {
	t.Parallel()
	facts, spec := newMergedRelease(t)
	other := facts.flow.Releases[1]
	other.Head, other.Commits, other.Evidence = "other", []string{"other"}, "clean merge of moved as other"
	facts.flow.Releases = slices.Insert(facts.flow.Releases, 1, other)
	spec.InputDigest = selectionDigest(t, facts)
	r := &releaseReview{stages: &productionStages{}, facts: facts}
	now, err := r.live(t.Context(), spec)
	refusedFor(t, now, err, proof.ErrStale,
		"no single passed release integrator round 1 of attempt 1, generation 0, made it from tip integrated")
}

// newRemergedRelease is the release the moving Journey reaches. Its first candidate was the integrated head,
// selected at generation 0 against origin "base". A neighbor pushed "moved" while that candidate was under review,
// so a verify run that did not pass marked it stale and opened generation 1. The prepare at generation 1 handed the
// release to the integrator, whose passed round at position 2 merged "moved" into the integrated head as "merge",
// recorded as the second candidate of attempt 1. The rows are in the store's read order: attempt, part, position.
func newRemergedRelease(t *testing.T) (*releaseFactsFake, proof.ActivationSpec) {
	t.Helper()
	facts, spec := newMergedRelease(t)
	round := facts.flow.Releases[1]
	round.Position = store.ReleaseIntegratorPosition(1)
	facts.flow.Releases = []store.ReleaseRun{
		{
			Part: store.ReleasePartCandidate, Attempt: 1, Passed: true, Start: "integrated", Head: "integrated",
			Evidence: "0 base refs/heads/main",
		},
		{
			Part: store.ReleasePartCandidate, Position: 1, Attempt: 1, Passed: true, Start: "integrated",
			Head: "merge", Commits: []string{"merge"}, Evidence: "1 moved refs/heads/main",
		},
		round,
		{
			Part: store.ReleasePartVerify, Attempt: 1, Head: "integrated",
			Reason: "origin's main is not in candidate integrated",
		},
	}
	spec.InputDigest = selectionDigest(t, facts)
	facts.attempt.Releases = facts.flow.Releases
	facts.attempt.Steps[0].ID = kinds.IntegratorStepID(facts.flow.Run, facts.flow.Releases)
	return facts, spec
}

// After the first push the integrator's merge belongs to generation 1. The review judges it from the round at that
// generation's position, and the round at generation 0's position does not vouch for it.
func TestReleaseReviewJudgesTheIntegratorMergeAfterTheFirstPush(t *testing.T) {
	t.Parallel()
	facts, spec := newRemergedRelease(t)
	r := &releaseReview{stages: &productionStages{}, facts: facts}
	now, err := r.live(t.Context(), spec)
	if err != nil || now.merge == nil || now.merge.generation != 1 || now.merge.round.Position != 2 ||
		now.merge.round.Head != "merge" || now.merge.result.Origin != "moved" {
		t.Fatalf("refused the integrator's merge after the first push: merge %+v, %v", now.merge, err)
	}

	facts, spec = newRemergedRelease(t)
	facts.flow.Releases[2].Position = store.ReleaseIntegratorPosition(0)
	spec.InputDigest = selectionDigest(t, facts)
	r = &releaseReview{stages: &productionStages{}, facts: facts}
	now, err = r.live(t.Context(), spec)
	refusedFor(t, now, err, proof.ErrStale,
		"no single passed release integrator round 2 of attempt 1, generation 1, made it from tip integrated")
}

// The integrator's merge is read again once its review returns. A target that moves again during the review, or an
// integration that moves, commits none of that review's verdicts.
func TestReleaseReviewRefusesAMergedReleaseThatMovedDuringReview(t *testing.T) {
	t.Parallel()
	judged := []enginehost.ReleaseVerdict{{Decision: &proof.Record{Id: "apply-claim/decision"}}}
	for name, move := range map[string]func(*releaseFactsFake){
		"unmoved": func(*releaseFactsFake) {},
		"origin moved again": func(f *releaseFactsFake) {
			f.flow.Releases = append(f.flow.Releases, store.ReleaseRun{
				Part: store.ReleasePartVerify, Attempt: 1, Head: "merge",
				Reason: "origin's main is not in candidate merge",
			})
		},
		"integration moved": func(f *releaseFactsFake) { f.attempt.Epic.StoredBase = "newer" },
		"policy changed":    func(f *releaseFactsFake) { f.attempt.Epic.ProofStages.SHA256 = "another" },
	} {
		facts, spec := newMergedRelease(t)
		r := &releaseReview{stages: &productionStages{}, facts: facts}
		review := func(
			context.Context, enginehost.ReleaseBrief, []enginehost.ReleaseClaim,
		) ([]enginehost.ReleaseVerdict, error) {
			move(facts)
			return judged, nil
		}
		verdicts, err := r.judge(t.Context(), spec, enginehost.ReleaseBrief{}, nil, review)
		switch {
		case name == "unmoved" && (err != nil || len(verdicts) != 1 || verdicts[0].Decision != judged[0].Decision):
			t.Errorf("%s: lost the review's verdicts: %v %v", name, verdicts, err)
		case name != "unmoved" && (!errors.Is(err, proof.ErrStale) || verdicts != nil):
			t.Errorf("%s: committed verdicts for a moved release: %v %v", name, verdicts, err)
		}
	}
}

// The brief of an integrated head carries its evidence as it is. The brief of the integrator's merge attributes the
// integration's evidence, reproductions and skips to the integration they ran on, then separates the integrator’s choices
// from the observed result on the merge.
func TestReleaseBeforeAfterAttributesTheIntegrationAndTheMerge(t *testing.T) {
	t.Parallel()
	const evidence, witness = "retained evidence", "Reproduction R1 gate check exit 0"
	plain := releaseLive{attempt: store.EpicFlow{Epic: store.ChangeRow{StoredBase: "tip"}}}
	if got := releaseBeforeAfter("tip", plain, evidence, witness); got != evidence+"\n"+witness {
		t.Fatalf("integrated head evidence changed: %q", got)
	}
	facts, spec := newMergedRelease(t)
	r := &releaseReview{stages: &productionStages{}, facts: facts}
	now, err := r.live(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	now.merge.checks = []store.NodeCheck{
		{Gate: "check", Revision: "merge", ID: "check-id", Argv: []string{"scripts/check"}, Limit: 437},
	}
	got := releaseBeforeAfter("merge", now, evidence, witness)
	original := strings.Index(got, "Original integration at integrated.")
	observed := strings.Index(got, witness)
	round := strings.Index(got, "Release integrator round 1 of attempt 1, generation 0, merged origin's commit moved "+
		"into tip integrated as merge.")
	gates := strings.Index(got, "gate check ran on the merged tree")
	for what, at := range map[string]int{
		"the integration's attribution": original, "its witness": observed, "the integrator's round": round,
		"the round's gates":  gates,
		"the observed check": strings.Index(got, "Admitted Done gate check passed on merge (check check-id"),
		"gate choice":        strings.Index(got, "these selections and skips for merge"),
		"independent check":  strings.Index(got, "verify each mandatory result independently"),
		"the integrator's account": strings.Index(
			got, "Integrator account: clean merge of moved; go test ./... passed"),
		"that the integration's checks did not run on the merge": strings.Index(
			got, "none of them ran on release candidate merge"),
		"that its gate is no proof of the merge": strings.Index(
			got, "a gate the original integration ran is no proof of this commit"),
	} {
		if at < 0 {
			t.Errorf("brief lacks %s:\n%s", what, got)
		}
	}
	if original >= observed || observed >= round || round >= gates {
		t.Fatalf("the integration's evidence is not attributed apart from the merge's:\n%s", got)
	}
	held := now
	merge := *now.merge
	merge.result.Behind, merge.round.Reason, merge.checks = false, "", nil
	held.merge = &merge
	renumbered := releaseBeforeAfter("merge", held, evidence, witness)
	for _, want := range []string{
		"renumbered the migrations of tip integrated, which already held origin's commit moved, as merge",
		"The round records no Done gate run or skipped on this commit.",
	} {
		if !strings.Contains(renumbered, want) {
			t.Errorf("held merge brief lacks %q:\n%s", want, renumbered)
		}
	}
}

func TestReleaseReviewRejectsUnobservedMergeGate(t *testing.T) {
	t.Parallel()
	f, spec := newRemergedRelease(t)
	f.attempt.Epic.DoneGates = []string{"check"}
	f.attempt.Epic.Gates = []store.EpicGate{{Name: "check", Always: true, Argv: []string{"scripts/check"}, Limit: 437}}
	f.attempt.Steps[0].Result = releaseMergeAnswer(`{"gate":"check","run":true,"reason":"passed"}`)
	r := &releaseReview{stages: &productionStages{hosts: hostexec.LocalHosts()}, facts: f}
	if now, err := r.live(t.Context(), spec); !errors.Is(err, store.ErrNoNodeCheck) || now.merge != nil {
		t.Fatalf(
			"integrator's passed round alone gave credit for a mandatory gate on %s or wrong refusal: %v",
			spec.Candidate,
			err,
		)
	}
}

func TestReleaseReviewAfterWritingStep(t *testing.T) {
	t.Parallel()
	for _, merged := range []bool{false, true} {
		facts, spec := newMergedRelease(t)
		if !merged {
			facts = newReleaseFacts()
			spec.ExecutionBase = "tip"
			facts.flow.Releases[0].Start = "tip"
		}
		original := facts.flow.Run.Revision
		facts.flow.Releases = append(facts.flow.Releases, store.ReleaseRun{
			Part: store.ReleasePartStep, Attempt: 1, Position: 1, Passed: true,
			Start: original, Head: "published", Commits: []string{"published"},
		})
		facts.attempt.Releases = facts.flow.Releases
		spec.Candidate = "published"
		spec.InputDigest = selectionDigest(t, facts)
		r := &releaseReview{stages: &productionStages{}, facts: facts}
		now, err := r.live(t.Context(), spec)
		if err != nil || (now.merge != nil) != merged {
			t.Fatalf("review of published head after %s: %v", original, err)
		}
		summary := releaseBeforeAfter(spec.Candidate, now, "prior capture", "prior witness")
		if !strings.Contains(summary, original) || !strings.Contains(summary, "published") {
			t.Fatalf("missing attribution of earlier observations: %s", summary)
		}
		facts.flow.Releases[len(facts.flow.Releases)-1].Evidence = "changed after review began"
		if _, err = r.live(t.Context(), spec); !errors.Is(err, proof.ErrStale) {
			t.Fatalf("accepted changed publication history for %s: %v", original, err)
		}
		facts.flow.Releases[len(facts.flow.Releases)-1].Commits = []string{"other"}
		spec.InputDigest = selectionDigest(t, facts)
		if _, err = r.live(t.Context(), spec); !errors.Is(err, proof.ErrStale) {
			t.Fatalf("accepted unreported head after %s: %v", original, err)
		}
	}
}

func TestReleaseReviewAfterMergeResume(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"unchanged", "missing prepare", "other origin", "other generation", "other attempt", "old activation", "other step", "new prepare"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			facts, spec := newRemergedRelease(t)
			run := &facts.flow.Run
			candidate := &facts.flow.Releases[1]
			prepare := run.Result
			run.Attempt, run.Revision, run.Result = 2, "", ""
			spec.Attempt = run.Attempt
			switch change {
			case "missing prepare":
				prepare = ""
			case "other origin":
				prepare = strings.Replace(prepare, "moved", "other", 1)
			case "other generation":
				facts.flow.Releases[2].Position = 1
			case "other attempt":
				facts.flow.Releases[2].Attempt = run.Attempt
			case "old activation":
				spec.Attempt = 1
			case "other step":
				facts.attempt.Steps[0].ID = kinds.IntegratorStepID(*run, facts.flow.Releases)
			case "new prepare":
				run.Result = prepare
			}
			if prepare != "" {
				candidate.Evidence += "\n" + prepare
			}
			facts.attempt.Runs[0] = *run
			spec.InputDigest = selectionDigest(t, facts)
			r := &releaseReview{stages: &productionStages{}, facts: facts}
			now, err := r.live(t.Context(), spec)
			if change != "unchanged" {
				if err == nil || now.merge != nil {
					t.Fatalf("accepted invalid provenance: %+v, %v", now.merge, err)
				}
				return
			}
			if err != nil || now.merge == nil || now.merge.round.Attempt != 1 || now.merge.round.Position != 2 ||
				now.merge.generation != 1 || now.merge.result.Origin != "moved" || !now.merge.result.Behind ||
				now.flow.Run.Attempt != 2 || now.selected.Target != spec.TargetRef {
				t.Fatalf("lost the selected merge on resume: %+v, %v", now.merge, err)
			}
		})
	}
}
