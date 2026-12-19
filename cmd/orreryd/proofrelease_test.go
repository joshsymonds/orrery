package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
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
