package enginehost

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// The reviewer meets the agreement and its duties before anything the Change's authors or earlier reviews concluded,
// so its first challenges come from the agreement.
func TestReleaseReviewPresentsTheAgreementBeforeAccounts(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(releaseClean)
	f.brief.Approach, f.brief.GateOutput = "the writer's approach", "candidate gate results"
	f.brief.Skips = []kinds.PlannedSkip{
		{Kind: kinds.SkippedGate, Name: "check", Reason: "nothing shifts", By: "planner"},
	}
	f.brief.PriorReviews = []ReleasePriorReview{
		{
			Step:     "earlier",
			Revision: "older",
			Findings: []ReleaseFinding{{Duty: "conformance", Finding: "goodbye printed"}},
		},
	}
	if _, err := f.review(t); err != nil {
		t.Fatal(err)
	}
	_, release, _ := strings.Cut(f.probe.starts[0].Prompt, "\nRelease ")
	agreed := 0
	for _, field := range []string{"effective", "requirements", "intent", "exclusions", "duties"} {
		at := strings.Index(release, `"`+field+`":`)
		if at < 0 {
			t.Fatalf("the brief lacks %s", field)
		}
		agreed = max(agreed, at)
	}
	for _, field := range []string{"priorReviews", "approach", "skips", "gateOutput", "beforeAfter"} {
		if at := strings.Index(release, `"`+field+`":`); at < agreed {
			t.Errorf("%s at %d comes before the agreement ends at %d", field, at, agreed)
		}
	}
}

// Every unresolved result of an earlier review survives, including a claim it refused with no blocking challenge and a
// return that can no longer be read.
func TestPriorReleaseReviewKeepsUnresolvedClaims(t *testing.T) {
	t.Parallel()
	row := store.StepRow{ID: "earlier", Revision: "older", Result: editRelease(t, func(a map[string]any) {
		claimAnswer(a, 0)["reviewUncertainties"] = []string{"no load measurement"}
		c := claimAnswer(a, 1)
		c["assertion"], c["assertionReason"] = "FAILED", "prints goodbye"
	})}
	got, open := PriorReleaseReview(row)
	want := []ReleaseFinding{{Finding: "no load measurement"}, {Finding: "assertion FAILED: prints goodbye"}}
	if !open || got.Step != row.ID || got.Revision != row.Revision || !slices.Equal(got.Findings, want) {
		t.Fatalf("got %+v %t, want findings %+v", got, open, want)
	}
	row.Result = releaseClean
	if got, open = PriorReleaseReview(row); open {
		t.Fatalf("a clean review left findings: %+v", got)
	}
	row.Result = "{"
	if got, open = PriorReleaseReview(row); !open || len(got.Findings) != 1 {
		t.Fatalf("an unreadable review vanished: %+v", got)
	}
}
