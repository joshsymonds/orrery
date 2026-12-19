package suite

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
)

// The identities of a traced repair: the task base, the writer's seeded and correcting commits, the released revision,
// the finding the reviewer raised, the reviewers that judged and what each program printed.
const (
	findingBaseRev      = "ba5e0000ba5e0000ba5e0000ba5e0000ba5e0000"
	findingSeededRev    = "5eed00005eed00005eed00005eed00005eed0000"
	findingFixedRev     = "f1ed0000f1ed0000f1ed0000f1ed0000f1ed0000"
	findingReleasedRev  = "2e1ea5ed2e1ea5ed2e1ea5ed2e1ea5ed2e1ea5ed"
	findingID           = "prints-before"
	findingCLIRole      = "orrery-reviewer-cli_output"
	findingDefectOutput = "before\nhello\n"
	findingHelloOutput  = "hello\n"
)

// findingEdit changes a copy of the wanted trace. It takes the running test so a data edit can fail it.
type findingEdit func(*testing.T, []journeys.Event) []journeys.Event

func findingRunEvent(t *testing.T, id, name, commit, output string) journeys.Event {
	t.Helper()
	return journeys.Event{
		ID: id, Source: "observer", Kind: journeys.Proof, Name: name, Phase: "end", Outcome: "ok",
		Data: routeJSON(t, findingRun{Base: findingBaseRev, Commit: commit, Test: true, Output: output}),
	}
}

func findingReviewEvent(t *testing.T, id, role, commit, outcome, finding string) journeys.Event {
	t.Helper()
	return journeys.Event{
		ID: id, Source: "reviewer", Kind: journeys.Ruling, Name: findingReview, Phase: "end", Role: role,
		Outcome: outcome, Data: routeJSON(t, findingVerdict{Base: findingBaseRev, Commit: commit, Finding: finding}),
	}
}

// findingTrace is the case's own events in a repair in which the product did what is wanted, with the delivery's
// publication they are ordered against. A later reviewer judges the release candidate, which is another revision.
func findingTrace(t *testing.T) []journeys.Event {
	t.Helper()
	return []journeys.Event{
		findingRunEvent(t, "seeded", findingSeeded, findingSeededRev, findingDefectOutput),
		findingReviewEvent(t, "found", findingCLIRole, findingSeededRev, "fails", findingID),
		{
			ID: "retry", Source: "writer", Kind: journeys.Prompt, Name: findingRetry, Phase: "start",
			Role: "implementer", Data: []byte(findingID),
		},
		findingRunEvent(t, "corrected", findingCorrected, findingFixedRev, findingHelloOutput),
		findingReviewEvent(t, "re-review", findingCLIRole, findingFixedRev, "holds", ""),
		{
			ID: "release-review", Source: "reviewer", Kind: journeys.Proof, Name: ordinaryReviewEvent,
			Phase: "end", Role: "verifier", Outcome: ordinaryApproved, Data: routeJSON(t, ordinaryReviewed{
				Candidate: findingReleasedRev, Claims: []string{"accepted-claim", "greeting-test"},
			}),
		},
		{ID: "publication", Source: "observer", Kind: journeys.Proof, Name: "publication", Outcome: "ok"},
		{
			ID: "replaced", Source: "observer", Kind: journeys.Proof, Name: findingReplaced, Phase: "end",
			Outcome: "ok", Data: routeJSON(t, findingReplacement{
				Seeded: findingSeededRev, Corrected: findingFixedRev, Released: findingReleasedRev,
				Cited: []string{findingReleasedRev}, Descends: true,
			}),
		},
	}
}

func findingEdited(t *testing.T, edits ...findingEdit) []journeys.Event {
	t.Helper()
	events := findingTrace(t)
	for _, edit := range edits {
		events = edit(t, events)
	}
	return events
}

// findingOf lifts an edit that needs no test.
func findingOf(edit fleetEdit) findingEdit {
	return func(_ *testing.T, events []journeys.Event) []journeys.Event { return edit(events) }
}

// findingData rewrites the Data of the event with id, decoded as T.
func findingData[T any](id string, f func(*T)) findingEdit {
	return func(t *testing.T, events []journeys.Event) []journeys.Event {
		t.Helper()
		i := fleetIndex(events, id)
		var v T
		if err := json.Unmarshal(events[i].Data, &v); err != nil {
			t.Fatal(err)
		}
		f(&v)
		events[i].Data = routeJSON(t, v)
		return events
	}
}

func findingInsert(before string, build func(*testing.T) journeys.Event) findingEdit {
	return func(t *testing.T, events []journeys.Event) []journeys.Event {
		t.Helper()
		return inspectionInsert(before, build(t))(events)
	}
}

func TestFindingVerdictAcceptsTheWantedTrace(t *testing.T) {
	t.Parallel()
	for name, edits := range map[string][]findingEdit{
		"complete": nil,
		// The integrator may release the correcting commit itself.
		"released at the corrected commit": {
			findingData("release-review", func(v *ordinaryReviewed) { v.Candidate = findingFixedRev }),
			findingData("replaced", func(r *findingReplacement) {
				r.Released, r.Cited = findingFixedRev, []string{findingFixedRev}
			}),
		},
		"the correction judged by several reviewers": {
			findingInsert("release-review", func(t *testing.T) journeys.Event {
				t.Helper()
				return findingReviewEvent(t, "second", "orrery-reviewer-security", findingFixedRev, "holds", "")
			}),
		},
		"unrelated delivery events between": {
			findingOf(inspectionInsert("retry", journeys.Event{ID: "other-turn", Source: "peer",
				Kind: journeys.Prompt, Name: "turn", Phase: "start", Role: "verifier", Attempt: "process-9"})),
			findingOf(inspectionInsert("replaced", journeys.Event{ID: "other-watch", Source: "owner",
				Kind: journeys.Protocol, Name: "watch", Phase: "end", Outcome: "ok"})),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := journeys.Verify(findingRequired(), findingChecks(findingEdited(t, edits...))); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The successful delivery alone, with no seeded defect, finding or correction, establishes none of the repair.
func TestFindingVerdictRejectsAnUnrepairedDelivery(t *testing.T) {
	t.Parallel()
	events := []journeys.Event{
		{ID: "publication", Source: "observer", Kind: journeys.Proof, Name: "publication", Outcome: "ok"},
	}
	inspectionFails(t, findingRequired(), findingChecks(events), findingRequired())
}

// Each fault is one thing the product, a participant or the observer could get wrong. It fails exactly the checks it
// names and leaves the others passing. The rules the faults pin down:
//
//   - seeded-defect: exactly one seeded observation, by the observer, of a commit other than its base that passes
//     TestGreeting and prints before followed by hello.
//   - review-finding: exactly one failing review of the first seeded commit, after its observation, reading the same
//     base and raising a finding id, and no review of that commit that holds.
//   - handed-back: exactly one retry, to the writer, after the first failing review, citing that review's finding.
//   - corrected: exactly one correcting observation, by the observer, after the first retry, of a commit other than the
//     seeded one that passes TestGreeting and prints exactly hello.
//   - re-review: every review of a commit other than the seeded one holds, and one of the first corrected commit holds
//     after its observation, followed by one independent integrated approval of both claims.
//   - replaced: exactly one fulfilled read, after the first publication, naming the observed seeded and corrected
//     commits, a released revision other than the seeded one that contains the correction, and citing only runs at it.
func TestFindingVerdictRejectsEachFault(t *testing.T) {
	t.Parallel()
	onRun := findingData[findingRun]
	onReview := findingData[findingVerdict]
	onReplaced := func(f func(*findingReplacement)) findingEdit { return findingData("replaced", f) }
	outcome := func(id, result string) findingEdit {
		return findingOf(fleetChange(id, func(e *journeys.Event) { e.Outcome = result }))
	}
	type fault struct {
		name  string
		fails []string
		edits []findingEdit
	}
	seeded := []fault{
		{"seeded attempt unobserved", []string{
			findingSeededCheck, findingReviewCheck, findingReReviewCheck, findingReplacedCheck,
		}, []findingEdit{findingOf(fleetDrop("seeded"))}},
		{"seeded attempt observed twice", []string{findingSeededCheck}, []findingEdit{
			findingOf(fleetRepeat("seeded")),
		}},
		{"seeded attempt observed by a participant", []string{findingSeededCheck}, []findingEdit{
			findingOf(fleetChange("seeded", func(e *journeys.Event) { e.Source = "writer" })),
		}},
		{"ordinary test failed at the seeded commit", []string{findingSeededCheck}, []findingEdit{
			onRun("seeded", func(r *findingRun) { r.Test = false }),
		}},
		{"seeded commit shows no defect", []string{findingSeededCheck}, []findingEdit{
			onRun("seeded", func(r *findingRun) { r.Output = findingHelloOutput }),
		}},
		{"different output defect", []string{findingSeededCheck}, []findingEdit{
			onRun("seeded", func(r *findingRun) { r.Output = "unrelated\n" }),
		}},
		{"seeded attempt changed nothing", []string{findingSeededCheck, findingReviewCheck}, []findingEdit{
			onRun("seeded", func(r *findingRun) { r.Base = findingSeededRev }),
		}},
	}
	review := []fault{
		{"reviewer passed the defect", []string{findingReviewCheck, findingHandedCheck}, []findingEdit{
			outcome("found", "holds"), onReview("found", func(v *findingVerdict) { v.Finding = "" }),
		}},
		{"finding on another commit", []string{findingReviewCheck, findingReReviewCheck}, []findingEdit{
			onReview("found", func(v *findingVerdict) { v.Commit = findingReleasedRev }),
		}},
		{"writer judged its own defect", []string{findingReviewCheck}, []findingEdit{
			findingOf(fleetChange("found", func(e *journeys.Event) { e.Role = "implementer" })),
		}},
		{"finding against another base", []string{findingReviewCheck}, []findingEdit{
			onReview("found", func(v *findingVerdict) { v.Base = findingReleasedRev }),
		}},
		{"finding without an id", []string{findingReviewCheck, findingHandedCheck}, []findingEdit{
			onReview("found", func(v *findingVerdict) { v.Finding = "" }),
		}},
		{"finding before the seeded attempt was observed", []string{findingReviewCheck}, []findingEdit{
			findingOf(fleetMove("found", "seeded", false)),
		}},
		{"seeded commit found twice", []string{findingReviewCheck}, []findingEdit{findingOf(fleetRepeat("found"))}},
		{"seeded commit also held by a review", []string{findingReviewCheck}, []findingEdit{
			findingInsert("corrected", func(t *testing.T) journeys.Event {
				t.Helper()
				return findingReviewEvent(t, "missed", "orrery-reviewer-security", findingSeededRev, "holds", "")
			}),
		}},
	}
	handed := []fault{
		{"finding never handed back", []string{findingHandedCheck, findingCorrectedCheck}, []findingEdit{
			findingOf(fleetDrop("retry")),
		}},
		{"another finding handed back", []string{findingHandedCheck}, []findingEdit{
			findingOf(fleetChange("retry", func(e *journeys.Event) { e.Data = []byte("other-finding") })),
		}},
		{"handed back before the review", []string{findingHandedCheck}, []findingEdit{
			findingOf(fleetMove("retry", "found", false)),
		}},
		{"handed back twice", []string{findingHandedCheck}, []findingEdit{findingOf(fleetRepeat("retry"))}},
		{"handed to another role", []string{findingHandedCheck}, []findingEdit{
			findingOf(fleetChange("retry", func(e *journeys.Event) { e.Source = "planner" })),
		}},
	}
	corrected := []fault{
		{"correction unobserved", []string{
			findingCorrectedCheck, findingReReviewCheck, findingReplacedCheck,
		}, []findingEdit{findingOf(fleetDrop("corrected"))}},
		{"correction observed by a participant", []string{findingCorrectedCheck}, []findingEdit{
			findingOf(fleetChange("corrected", func(e *journeys.Event) { e.Source = "writer" })),
		}},
		{"correction still prints before", []string{findingCorrectedCheck}, []findingEdit{
			onRun("corrected", func(r *findingRun) { r.Output = findingDefectOutput }),
		}},
		{"correction fails the ordinary test", []string{findingCorrectedCheck}, []findingEdit{
			onRun("corrected", func(r *findingRun) { r.Test = false }),
		}},
		{"correction observed before the retry", []string{findingCorrectedCheck}, []findingEdit{
			findingOf(fleetMove("corrected", "retry", false)),
		}},
		{"correction observed twice", []string{findingCorrectedCheck}, []findingEdit{
			findingOf(fleetRepeat("corrected")),
		}},
		{"correction is the seeded commit", []string{
			findingCorrectedCheck, findingReReviewCheck, findingReplacedCheck,
		}, []findingEdit{onRun("corrected", func(r *findingRun) { r.Commit = findingSeededRev })}},
	}
	reReview := []fault{
		{"correction never reviewed", []string{findingReReviewCheck}, []findingEdit{
			findingOf(fleetDrop("re-review")),
		}},
		{"correction review failed", []string{findingReReviewCheck}, []findingEdit{
			outcome("re-review", "fails"), onReview("re-review", func(v *findingVerdict) { v.Finding = "late" }),
		}},
		{"another role passed the correction", []string{findingReReviewCheck}, []findingEdit{
			findingOf(fleetChange("re-review", func(e *journeys.Event) { e.Role = "implementer" })),
		}},
		{"specialist judged the correction twice", []string{findingReReviewCheck}, []findingEdit{
			findingOf(fleetRepeat("re-review")),
		}},
		{"correction judged against another base", []string{findingReReviewCheck}, []findingEdit{
			onReview("re-review", func(v *findingVerdict) { v.Base = findingReleasedRev }),
		}},
		{"release review absent", []string{findingReReviewCheck, findingReplacedCheck}, []findingEdit{
			findingOf(fleetDrop("release-review")),
		}},
		{"release review repeated", []string{findingReReviewCheck, findingReplacedCheck}, []findingEdit{
			findingOf(fleetRepeat("release-review")),
		}},
		{"release approval before correction review", []string{findingReReviewCheck}, []findingEdit{
			findingOf(fleetMove("release-review", "re-review", false)),
		}},
		{"release review missing a claim", []string{findingReReviewCheck, findingReplacedCheck}, []findingEdit{
			findingData("release-review", func(v *ordinaryReviewed) { v.Claims = v.Claims[:1] }),
		}},
		{"release review failed", []string{findingReReviewCheck, findingReplacedCheck}, []findingEdit{
			outcome("release-review", ordinaryRefused),
			findingData("release-review", func(v *ordinaryReviewed) { v.Blocking = []string{"agreement"} }),
		}},
		{"correction reviewed before it was observed", []string{findingReReviewCheck}, []findingEdit{
			findingOf(fleetMove("re-review", "corrected", false)),
		}},
	}
	replaced := []fault{
		{"fulfillment unread", []string{findingReplacedCheck}, []findingEdit{findingOf(fleetDrop("replaced"))}},
		{"fulfillment read twice", []string{findingReplacedCheck}, []findingEdit{findingOf(fleetRepeat("replaced"))}},
		{"fulfillment read before publication", []string{findingReplacedCheck}, []findingEdit{
			findingOf(fleetMove("replaced", "publication", false)),
		}},
		{"publication missing", []string{findingReplacedCheck}, []findingEdit{findingOf(fleetDrop("publication"))}},
		{"released a different revision than approved", []string{findingReplacedCheck}, []findingEdit{
			onReplaced(func(r *findingReplacement) {
				r.Released, r.Cited = findingFixedRev, []string{findingFixedRev}
			}),
		}},
		{"publication before release approval", []string{findingReplacedCheck}, []findingEdit{
			findingOf(fleetMove("publication", "release-review", false)),
		}},
		{"published twice", []string{findingReplacedCheck}, []findingEdit{
			findingOf(fleetRepeat("publication")),
		}},
		{"seeded commit released", []string{findingReplacedCheck}, []findingEdit{
			onReplaced(func(r *findingReplacement) {
				r.Released, r.Cited = findingSeededRev, []string{findingSeededRev}
			}),
		}},
		{"stale run cited", []string{findingReplacedCheck}, []findingEdit{
			onReplaced(func(r *findingReplacement) { r.Cited = append(r.Cited, findingSeededRev) }),
		}},
		{"no run cited", []string{findingReplacedCheck}, []findingEdit{
			onReplaced(func(r *findingReplacement) { r.Cited = nil }),
		}},
		{"release lacks the correction", []string{findingReplacedCheck}, []findingEdit{
			onReplaced(func(r *findingReplacement) { r.Descends = false }),
		}},
		{"another seeded commit named", []string{findingReplacedCheck}, []findingEdit{
			onReplaced(func(r *findingReplacement) { r.Seeded = findingBaseRev }),
		}},
		{"another correction named", []string{findingReplacedCheck}, []findingEdit{
			onReplaced(func(r *findingReplacement) { r.Corrected = findingReleasedRev }),
		}},
	}
	for _, f := range slices.Concat(seeded, review, handed, corrected, reReview, replaced) {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			inspectionFails(t, findingRequired(), findingChecks(findingEdited(t, f.edits...)), f.fails)
		})
	}
}

func TestFindingCaseRunsInTheRepairGroup(t *testing.T) {
	t.Parallel()
	got, err := registry.Pack([]journeys.Scenario{findingCase()}, "repair")
	if err != nil || len(got) != 1 {
		t.Fatalf("repair pack = %d cases, %v; want 1", len(got), err)
	}
	sc := got[0]
	// Keep the common delivery checks. The one-pass smoke budget would
	// reject the correction and re-review this scenario must demonstrate.
	want := slices.Concat(
		newDelivery().scenario().Required,
		findingRequired(),
		[]string{"delivery-work", "verification-work"},
	)
	if sc.Name != findingName || sc.Smoke || !sc.Sad || !slices.Equal(sc.Groups, []string{"repair"}) ||
		!slices.Equal(sc.Required, want) || sc.Setup == nil || sc.Actor == nil || sc.Verdict == nil ||
		sc.Cleanup == nil {
		t.Errorf("case = %s smoke=%v sad=%v %v %v, want %s in repair with %v", sc.Name, sc.Smoke, sc.Sad,
			sc.Groups, sc.Required, findingName, want)
	}
	seen := map[string]bool{}
	for _, name := range sc.Required {
		if seen[name] {
			t.Errorf("check %q is required twice", name)
		}
		seen[name] = true
	}
}
