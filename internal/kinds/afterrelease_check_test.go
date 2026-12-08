package kinds

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// afterReleaseRequirement returns the Requirement id, whose item is checked after its epic's release.
func afterReleaseRequirement(id string) store.EpicRequirement {
	return store.EpicRequirement{ID: id, Text: "the release ships", Item: evidence.Item{
		Capture: []string{"scripts/check"}, Limit: 60, Artifacts: []string{}, Supplied: []string{},
		Conclusion: "the release ships", Judge: "a judge", AfterRelease: true,
	}}
}

// afterReleaseRecord returns the after-release check record of R1 at attempt, which passed or not for reason.
func afterReleaseRecord(attempt int64, passed bool, reason string) store.ReleaseRun {
	return store.ReleaseRun{
		Part: store.ReleasePartAfterRelease, Position: 1, Attempt: attempt, Step: "R1", Head: "cand-1",
		Passed: passed, Reason: reason,
	}
}

// afterReleaseItems returns the items an after-release check of R1 at the revision at carries.
func afterReleaseItems(at string) []string {
	return []string{store.ReleasePartAfterRelease, "R1", at, "1"}
}

// afterReleaseEvidence returns the evidence run of R1's check at attempt, in state.
func afterReleaseEvidence(attempt int64, state string) store.EvidenceRun {
	return store.EvidenceRun{ID: attemptWorkID(attempt, "after release R1"), Item: "R1", State: state}
}

// passedStep returns the record of release step position of attempt 1 that passed at the candidate cand-1.
func passedStep(position int64) store.ReleaseRun {
	return store.ReleaseRun{Part: store.ReleasePartStep, Position: position, Attempt: 1, Head: "cand-1", Passed: true}
}

// TestAfterReleaseCheckAfterJudge: a judged release whose Requirement is marked after_release does not end when its judge
// passes. The check starts at the candidate, waits while its evidence run runs, is recorded once the run has ended, and
// ends the release released only once the record holds. A failed record stops the release with its reason. A release
// attempt after a failed one checks the Requirement afresh, at its own attempt.
func TestAfterReleaseCheckAfterJudge(t *testing.T) {
	t.Parallel()
	epic := releasingEpic(releaseStep("tag the release", "delete the tag"))
	epic.Requirements = []store.EpicRequirement{afterReleaseRequirement("R1")}
	judged := []store.ReleaseRun{candidateRun(1, "cand-1"), passedStep(1), judgeRun(true, "")}
	started := attemptWorkID(1, "after release R1")
	cases := []decideCase{
		{
			"a passed judge starts the check at the candidate",
			releaseNode(1, "", ""),
			Rows{Epic: epic, Releases: judged, Review: releaseFrozen()},
			Action{Kind: ActAfterRelease, IDs: []string{started}, Items: afterReleaseItems("cand-1")},
		},
		{
			"a check whose evidence run is still judging waits",
			releaseNode(1, "", ""),
			Rows{
				Epic: epic, Releases: judged, Review: releaseFrozen(),
				Evidence: []store.EvidenceRun{afterReleaseEvidence(1, store.RunJudging)},
			},
			Action{Kind: ActNone},
		},
		{
			"a check whose evidence run has ended is recorded",
			releaseNode(1, "", ""),
			Rows{
				Epic: epic, Releases: judged, Review: releaseFrozen(),
				Evidence: []store.EvidenceRun{afterReleaseEvidence(1, runEnded)},
			},
			Action{Kind: ActRecord, IDs: []string{started}, Items: afterReleaseItems("cand-1")},
		},
		{
			"a held check ends the release released",
			releaseNode(1, "", ""),
			Rows{
				Epic: epic, Review: releaseFrozen(),
				Releases: append(slices.Clone(judged), afterReleaseRecord(1, true, "")),
			},
			Action{Kind: ActEnding, Outcome: outcomeReleased, Output: EndingBody(phaseReleased, nil, nil)},
		},
		{
			"a failed check stops the release with its reason",
			releaseNode(1, "", ""),
			Rows{
				Epic: epic, Review: releaseFrozen(),
				Releases: append(slices.Clone(judged), afterReleaseRecord(1, false, "R1 does not hold")),
			},
			Action{Kind: ActStop, Output: "R1 does not hold"},
		},
		{
			"a check of a later attempt starts afresh after a failed one",
			releaseNode(2, "", ""),
			Rows{
				Epic: epic, Review: releaseFrozen(),
				Releases: []store.ReleaseRun{
					candidateRun(1, "cand-1"), passedStep(1), judgeRun(true, ""),
					afterReleaseRecord(1, false, "R1 does not hold"),
					{Part: store.ReleasePartJudge, Attempt: 2, Passed: true},
				},
			},
			Action{
				Kind: ActAfterRelease, IDs: []string{attemptWorkID(2, "after release R1")},
				Items: afterReleaseItems("cand-1"),
			},
		},
		{
			"a Requirement not marked after_release ends the release at once",
			releaseNode(1, "", ""),
			Rows{
				Epic: releaseWithRequirement(
					releasingEpic(releaseStep("tag the release", "delete the tag")),
					store.EpicRequirement{ID: "R1", Item: evidence.Item{Judge: "a judge"}},
				),
				Review: releaseFrozen(), Releases: judged,
			},
			Action{Kind: ActEnding, Outcome: outcomeReleased, Output: EndingBody(phaseReleased, nil, nil)},
		},
	}
	checkDecisions(t, Release{}, cases)
}

// TestAfterReleaseCheckAfterKindSteps: a release whose every step names a kind has no judge, and its last step's check
// is the check of the release. It starts at the candidate once the last step has passed, and ends released once its
// record holds. A failed record stops the release with its reason.
func TestAfterReleaseCheckAfterKindSteps(t *testing.T) {
	t.Parallel()
	coded := releasingEpic(kindStep("push-main", "push a revert"), kindStep("tag", "delete the tag"))
	coded.Requirements = []store.EpicRequirement{afterReleaseRequirement("R1")}
	stepped := []store.ReleaseRun{candidateRun(1, "cand-1"), passedStep(1), passedStep(2)}
	cases := []decideCase{
		{
			"the last kind step passed starts the check at the candidate",
			releaseNode(1, "", ""),
			Rows{Epic: coded, Releases: stepped, Review: releaseFrozen()},
			Action{
				Kind: ActAfterRelease, IDs: []string{attemptWorkID(1, "after release R1")},
				Items: afterReleaseItems("cand-1"),
			},
		},
		{
			"a held check ends the release released with no judge",
			releaseNode(1, "", ""),
			Rows{
				Epic: coded, Review: releaseFrozen(),
				Releases: append(slices.Clone(stepped), afterReleaseRecord(1, true, "")),
			},
			Action{Kind: ActEnding, Outcome: outcomeReleased, Output: EndingBody(phaseReleased, nil, nil)},
		},
		{
			"a failed check stops the release with its reason",
			releaseNode(1, "", ""),
			Rows{
				Epic: coded, Review: releaseFrozen(),
				Releases: append(slices.Clone(stepped), afterReleaseRecord(1, false, "R1 does not hold")),
			},
			Action{Kind: ActStop, Output: "R1 does not hold"},
		},
	}
	checkDecisions(t, Release{}, cases)
}

// TestAfterReleaseCheckNoSteps: a clean epic with no release steps ends done only once each Requirement marked
// after_release holds at its stored base, the commit nothing was released from. The check starts there, and a failed one
// stops the release. An epic with no marked Requirement ends done at once.
func TestAfterReleaseCheckNoSteps(t *testing.T) {
	t.Parallel()
	clean := store.EpicRow{
		ID: releaseEpicID, Phase: store.PhaseClean, StoredBase: "base-1",
		Requirements: []store.EpicRequirement{afterReleaseRequirement("R1")},
	}
	cases := []decideCase{
		{
			"a clean epic starts its check at its stored base",
			releaseNode(1, "", ""),
			Rows{Epic: clean, Review: releaseFrozen()},
			Action{
				Kind: ActAfterRelease, IDs: []string{attemptWorkID(1, "after release R1")},
				Items: afterReleaseItems("base-1"),
			},
		},
		{
			"a held check ends the clean epic done",
			releaseNode(1, "", ""),
			Rows{
				Epic: clean, Review: releaseFrozen(),
				Releases: []store.ReleaseRun{afterReleaseRecord(1, true, "")},
			},
			Action{Kind: ActEnding, Outcome: outcomeDone, Output: EndingBody(outcomeDone, nil, nil)},
		},
		{
			"a failed check stops the clean epic with its reason",
			releaseNode(1, "", ""),
			Rows{
				Epic: clean, Review: releaseFrozen(),
				Releases: []store.ReleaseRun{afterReleaseRecord(1, false, "R1 does not hold")},
			},
			Action{Kind: ActStop, Output: "R1 does not hold"},
		},
		{
			"a clean epic with no marked Requirement ends done at once",
			releaseNode(1, "", ""),
			Rows{
				Epic:   store.EpicRow{ID: releaseEpicID, Phase: store.PhaseClean, StoredBase: "base-1"},
				Review: releaseFrozen(),
			},
			Action{Kind: ActEnding, Outcome: outcomeDone, Output: EndingBody(outcomeDone, nil, nil)},
		},
	}
	checkDecisions(t, Release{}, cases)
}

// releaseWithRequirement returns epic with requirement as its only Requirement.
func releaseWithRequirement(epic store.EpicRow, requirement store.EpicRequirement) store.EpicRow {
	epic.Requirements = []store.EpicRequirement{requirement}
	return epic
}
