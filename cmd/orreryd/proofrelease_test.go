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
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/ordinary"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// Only the private ordinary controller installs the integrated release review. A normal controller keeps its own
// release judgment.
func TestReleaseReviewOnlyInThePrivateController(t *testing.T) {
	t.Parallel()
	h := &sessionHost{proofRuns: &enginehost.ProofCoordinator{}}
	h.installReleaseReview(&productionStages{}, nil)
	if installed := h.proofRuns.Release != nil; installed != ordinary.Enabled() {
		t.Fatalf("release review installed=%t, private delivery enabled=%t", installed, ordinary.Enabled())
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
	duties := releaseDuties(roster, []string{"Never print goodbye."})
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
	duties := releaseDuties(roster, []string{"Never print goodbye."})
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
		attempt: store.EpicFlow{Epic: store.ChangeRow{StoredBase: "integrated"}},
	}
	spec := proof.ActivationSpec{
		Actor: "director", Change: "c", Node: "release", Candidate: "merge", Attempt: 1, ExecutionBase: "integrated",
		Effective: proof.AgreementRevision{Contract: "C1", Version: 2, Plan: 3},
	}
	spec.InputDigest = selectionDigest(t, facts)
	return facts, spec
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

// A neighbor moved origin's main during review, so the release integrator merged it into the integrated head. The
// review judges that merge as the candidate: it is the integrator's exact passed round for the selected generation,
// made from the integrated tip, of the selected origin, recorded as the selected candidate on the approved selection.
// Any other candidate that is not the integrated head is refused, each guard on its own: the activation is resolved
// again on the changed history wherever the selection still reads, so the digest alone does not refuse it.
func TestReleaseReviewJudgesOnlyTheIntegratorMergeOfAMovedTarget(t *testing.T) {
	t.Parallel()
	integrator := func(f *releaseFactsFake) *store.ReleaseRun { return &f.flow.Releases[1] }
	otherOrigin := mergedPrepare(t, kinds.ReleaseResult{Behind: true, Tip: "integrated", Origin: "other"})
	ownCandidate := mergedPrepare(t, kinds.ReleaseResult{Candidate: "merge", Tip: "integrated", Origin: "moved"})
	for _, tc := range []struct {
		name  string
		facts func(*releaseFactsFake)
		spec  func(*proof.ActivationSpec)
		want  error
	}{
		{name: "integrator merge"},
		{
			name:  "integration moved",
			facts: func(f *releaseFactsFake) { f.attempt.Epic.StoredBase = "newer" },
			want:  proof.ErrStale,
		},
		{
			name: "activated on another integration",
			spec: func(s *proof.ActivationSpec) { s.ExecutionBase = "older" },
			want: proof.ErrStale,
		},
		{
			name: "selection is not the approved one",
			spec: func(s *proof.ActivationSpec) { s.InputDigest = "older selection" },
			want: proof.ErrStale,
		},
		{
			name:  "merged tip is not the integration",
			facts: func(f *releaseFactsFake) { f.attempt.Epic.StoredBase = "elsewhere" },
			spec:  func(s *proof.ActivationSpec) { s.ExecutionBase = "elsewhere" },
			want:  proof.ErrStale,
		},
		{
			name:  "prepare merged another origin",
			facts: func(f *releaseFactsFake) { f.flow.Run.Result = otherOrigin },
			want:  proof.ErrStale,
		},
		{
			name:  "prepare chose its own candidate",
			facts: func(f *releaseFactsFake) { f.flow.Run.Result = ownCandidate },
			want:  proof.ErrStale,
		},
		{
			name:  "candidate record is not the integrator's commit",
			facts: func(f *releaseFactsFake) { f.flow.Releases[0].Commits = nil },
			want:  proof.ErrStale,
		},
		{
			name:  "integrator round failed",
			facts: func(f *releaseFactsFake) { integrator(f).Passed = false },
			want:  proof.ErrStale,
		},
		{
			name:  "integrator round of another generation",
			facts: func(f *releaseFactsFake) { integrator(f).Position = 2 },
			want:  proof.ErrStale,
		},
		{
			name:  "integrator round of an earlier attempt",
			facts: func(f *releaseFactsFake) { integrator(f).Attempt = 0 },
			want:  proof.ErrStale,
		},
		{
			name: "integrator round made another commit",
			facts: func(f *releaseFactsFake) {
				integrator(f).Head, integrator(f).Commits = "other", []string{"other"}
			},
			want: proof.ErrStale,
		},
		{
			name:  "integrator round from another tip",
			facts: func(f *releaseFactsFake) { integrator(f).Start = "elsewhere" },
			want:  proof.ErrStale,
		},
		{
			name:  "integrator round committed more than the candidate",
			facts: func(f *releaseFactsFake) { integrator(f).Commits = []string{"merge", "extra"} },
			want:  proof.ErrStale,
		},
		{
			name:  "two integrator rounds",
			facts: func(f *releaseFactsFake) { f.flow.Releases = append(f.flow.Releases, *integrator(f)) },
			want:  proof.ErrStale,
		},
		{
			name:  "integrator round keeps no account",
			facts: func(f *releaseFactsFake) { integrator(f).Evidence = " " },
			want:  proof.ErrUnavailable,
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
				if !errors.Is(err, tc.want) || now.merge != nil {
					t.Fatalf("judged a candidate no integrator round vouches for: merge %+v, %v", now.merge, err)
				}
				return
			}
			if err != nil || now.merge == nil || now.merge.round.Head != "merge" || now.merge.generation != 0 ||
				now.merge.result.Origin != "moved" {
				t.Fatalf("refused the integrator's merge: merge %+v, %v", now.merge, err)
			}
		})
	}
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
// integration's evidence, reproductions and skips to the integration they ran on, then gives the integrator's round as
// the only record of what ran on the merge, so the integration's gate never reads as proof of the merge.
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
	got := releaseBeforeAfter("merge", now, evidence, witness)
	original := strings.Index(got, "Original integration at integrated.")
	observed := strings.Index(got, witness)
	round := strings.Index(got, "Release integrator round 1 of attempt 1, generation 0, merged origin's commit moved "+
		"into tip integrated as merge.")
	gates := strings.Index(got, "gate check ran on the merged tree")
	for what, at := range map[string]int{
		"the integration's attribution": original, "its witness": observed, "the integrator's round": round,
		"the round's gates": gates,
		"unverified report": strings.Index(got, "orreryd ran no Done gate on this merge"),
		"independent check": strings.Index(got, "verify each mandatory result independently"),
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
	merge.result.Behind, merge.round.Reason = false, ""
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
