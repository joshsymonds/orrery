package kinds

import (
	"strconv"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// The findings a reviewer raises in the gate returns below, numbered 1 and 2. reviewRaised gives each one's fields.
const (
	reviewFindingOne = `{"id":"f1","claim":"claim 1","citation":"file1.go:1","location":"file1.go",` +
		`"evidence":"seen 1","verify_by":"read 1"}`
	reviewFindingTwo = `{"id":"f2","claim":"claim 2","citation":"file2.go:2","location":"file2.go",` +
		`"evidence":"seen 2","verify_by":"read 2"}`
)

// The kept returns of reviewer and verifier steps in these tests.
const (
	reviewTwoFindingsReturn = `{"status":"done","results":[{"result":"holds"}],"findings":[` +
		reviewFindingOne + `,` + reviewFindingTwo + `]}`
	reviewOneFindingReturn = `{"status":"done","results":[{"result":"holds"}],"findings":[` +
		reviewFindingOne + `]}`
	reviewUndeterminedReturn = `{"status":"done","results":[{"result":"undetermined"}],"findings":[` +
		reviewFindingOne + `]}`
	reviewFailsBesideUndetermined = `{"status":"done","results":[{"result":"fails"},{"result":"undetermined"}],"findings":[` +
		reviewFindingOne + `]}`
	reviewUndeterminedAlone = `{"status":"done","results":[{"result":"undetermined"}],"findings":[]}`
	reviewBlockedReturn     = `{"status":"blocked","results":[{"result":"holds"}],"findings":[` +
		reviewFindingOne + `]}`
	reviewNoFindingReturn    = `{"status":"done","results":[{"result":"holds"}],"findings":[]}`
	reviewConfirmedReturn    = `{"status":"done","evidence":"the claim holds","result":"confirmed"}`
	reviewDroppedReturn      = `{"status":"done","evidence":"the claim is wrong","result":"dropped"}`
	reviewUndeterminedVerify = `{"status":"done","evidence":"cannot tell","result":"undetermined"}`
	reviewClosedReturn       = `{"status":"done","evidence":"closed","result":"closed"}`
)

// reviewRaised returns the finding reviewer raises as number place, with the id the ledger gives it and nothing a
// verifier or the ledger adds.
func reviewRaised(reviewer string, place int) store.LedgerFinding {
	n := strconv.Itoa(place)
	return store.LedgerFinding{
		ID: reviewer + "-" + n, Reviewer: reviewer, Finding: "f" + n, Claim: "claim " + n,
		Citation: "file" + n + ".go:" + n, Location: "file" + n + ".go", Evidence: "seen " + n, VerifyBy: "read " + n,
	}
}

// reviewUnverifiedAt returns the finding reviewer raises as number place, as the ledger holds it at position with verify
// off.
func reviewUnverifiedAt(reviewer string, place int, position int64) store.LedgerFinding {
	finding := reviewRaised(reviewer, place)
	finding.Position = position
	finding.Result = "confirmed"
	finding.Unverified = true
	finding.Reason = "unverified: reviewer " + reviewer + " has verify off"
	return finding
}

func TestReviewPrepare(t *testing.T) {
	t.Parallel()
	reviewers := []Reviewer{{Name: "security", Verify: true}}
	unrevised := nodeWith("", false)
	checkDecisions(t, Review{}, []decideCase{
		{"unrevised run prepares", unrevised, Rows{Reviewers: reviewers}, Action{Kind: ActPrepare}},
		{
			"unrevised run on a paused epic gives none",
			unrevised,
			Rows{Epic: store.ChangeRow{Paused: true}, Reviewers: reviewers},
			Action{Kind: ActNone},
		},
		{
			"unrevised run on a parked epic gives none",
			unrevised,
			Rows{Epic: store.ChangeRow{Parked: "budget"}, Reviewers: reviewers},
			Action{Kind: ActNone},
		},
	})
}

func TestReviewStarts(t *testing.T) {
	t.Parallel()
	node := nodeWith(testRev, false)
	both := []Reviewer{{Name: "security", Verify: true}, {Name: "perf"}}
	checkDecisions(t, Review{}, []decideCase{
		{
			"every reviewer starts in one start in order",
			node,
			Rows{Reviewers: both},
			Action{
				Kind: ActStart,
				IDs:  []string{workID("reviewer 1"), workID("reviewer 2")},
				Units: []Unit{
					{ID: workID("reviewer 1"), Part: "reviewer 1", Reviewer: "security"},
					{ID: workID("reviewer 2"), Part: "reviewer 2", Reviewer: "perf"},
				},
			},
		},
		{
			"a reviewer with a step is not started again",
			node,
			Rows{Reviewers: both, Steps: []store.StepRow{{ID: workID("reviewer 1")}}},
			Action{
				Kind:  ActStart,
				IDs:   []string{workID("reviewer 2")},
				Units: []Unit{{ID: workID("reviewer 2"), Part: "reviewer 2", Reviewer: "perf"}},
			},
		},
		{
			"starts give none on a paused epic",
			node,
			Rows{Epic: store.ChangeRow{Paused: true}, Reviewers: both},
			Action{Kind: ActNone},
		},
		{
			"starts give none on a parked epic",
			node,
			Rows{Epic: store.ChangeRow{Parked: "budget"}, Reviewers: both},
			Action{Kind: ActNone},
		},
		{"no reviewer ends passed with no verdict", node, Rows{}, Action{Kind: ActEnd, Outcome: outcomePassed}},
	})
}

func TestReviewWaits(t *testing.T) {
	t.Parallel()
	node := nodeWith(testRev, false)
	security := []Reviewer{{Name: "security", Verify: true}}
	both := []Reviewer{{Name: "security"}, {Name: "perf"}}
	checkDecisions(t, Review{}, []decideCase{
		{
			"running reviewer waits",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{{ID: workID("reviewer 1")}}},
			Action{Kind: ActNone},
		},
		{
			"running verifier waits",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "gate_failed", Result: reviewOneFindingReturn},
				{ID: workID("verify 1 1")},
			}},
			Action{Kind: ActNone},
		},
		{
			"running reviewer waits beside a holding one",
			node,
			Rows{Reviewers: both, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "done"},
				{ID: workID("reviewer 2")},
			}},
			Action{Kind: ActNone},
		},
	})
}

func TestReviewHolds(t *testing.T) {
	t.Parallel()
	node := nodeWith(testRev, false)
	security := []Reviewer{{Name: "security", Verify: true}}
	both := []Reviewer{{Name: "security"}, {Name: "perf"}}
	stopped := store.StepRow{ID: workID("reviewer 1"), End: "stopped", Reason: "owner stopped it"}
	stop := Action{
		Kind: ActStopTry, IDs: []string{workID("reviewer 1")},
		Output: stopOutput("reviewer 1", workID("reviewer 1")),
	}
	checkDecisions(t, Review{}, []decideCase{
		{
			"stopped reviewer step stops its try once",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{stopped}},
			stop,
		},
		{
			"a stop already held starts the next try",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{stopped}, Review: store.Review{
				Holds: []string{workID("reviewer 1")},
			}},
			Action{
				Kind:  ActStart,
				IDs:   []string{workID("reviewer 1 try 2")},
				Units: []Unit{{ID: workID("reviewer 1 try 2"), Part: "reviewer 1", Reviewer: "security"}},
			},
		},
		{
			"a stop comes before the starts",
			node,
			Rows{Reviewers: both, Steps: []store.StepRow{stopped}},
			stop,
		},
		{
			"a stop is kept on a paused epic",
			node,
			Rows{Epic: store.ChangeRow{Paused: true}, Reviewers: security, Steps: []store.StepRow{stopped}},
			stop,
		},
		{
			"stopped verifier stops its try with its part",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "gate_failed", Result: reviewOneFindingReturn},
				{ID: workID("verify 1 1"), End: "stopped", Reason: "owner stopped it"},
			}},
			Action{
				Kind: ActStopTry, IDs: []string{workID("verify 1 1")},
				Output: stopOutput("verify 1 1", workID("verify 1 1")),
			},
		},
	})
}

func TestReviewRetries(t *testing.T) {
	t.Parallel()
	node := nodeWith(testRev, false)
	security := []Reviewer{{Name: "security", Verify: true}}
	retryAt := func(try string) Action {
		id := workID("reviewer 1 try " + try)
		return Action{
			Kind:  ActStart,
			IDs:   []string{id},
			Units: []Unit{{ID: id, Part: "reviewer 1", Reviewer: "security"}},
		}
	}
	gapAt := func(step, reason string) Action {
		return Action{
			Kind: ActEnd, Outcome: outcomePassed, Output: "security: gap",
			Verdicts: []store.ReviewVerdict{{
				Position: 1, Reviewer: "security", Step: workID(step), Verdict: "gap", Reason: reason,
			}},
		}
	}
	repeated := func(end, why, earlier, later string) string {
		return "reviewer 1 ended as an earlier try did, with no change: " + end + ": " + why +
			" (step " + workID(earlier) + ", then step " + workID(later) + ")"
	}
	checkDecisions(t, Review{}, []decideCase{
		{
			"engine restart gives a free next try",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{{ID: workID("reviewer 1"), End: "engine_restarted"}}},
			Action{
				Kind:  ActStart,
				IDs:   []string{workID("reviewer 1 try 2")},
				Units: []Unit{{ID: workID("reviewer 1 try 2"), Part: "reviewer 1", Reviewer: "security"}},
			},
		},
		{
			"a restart does not count against the part",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "engine_restarted"},
				{ID: workID("reviewer 1 try 2"), End: "overtime", Reason: "ran long"},
			}},
			retryAt("3"),
		},
		{
			"one costly end gives the next try",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{{ID: workID("reviewer 1"), End: "overtime"}}},
			Action{
				Kind:  ActStart,
				IDs:   []string{workID("reviewer 1 try 2")},
				Units: []Unit{{ID: workID("reviewer 1 try 2"), Part: "reviewer 1", Reviewer: "security"}},
			},
		},
		{
			"a costly end then a verdict holds",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "overtime", Reason: "ran long"},
				{ID: workID("reviewer 1 try 2"), End: "done"},
			}},
			Action{
				Kind: ActEnd, Outcome: outcomePassed, Output: "security: holds",
				Verdicts: []store.ReviewVerdict{{
					Position: 1, Reviewer: "security", Step: workID("reviewer 1 try 2"), Verdict: "holds",
				}},
			},
		},
		{
			"a second costly end that differs from the first starts another try",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "overtime", Reason: "ran long"},
				{ID: workID("reviewer 1 try 2"), End: "failed", Reason: "exit 2"},
			}},
			retryAt("3"),
		},
		{
			"a third costly end of another kind starts a fourth try",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "overtime", Reason: "ran long"},
				{ID: workID("reviewer 1 try 2"), End: "failed", Reason: "exit 2"},
				{ID: workID("reviewer 1 try 3"), End: "silent", Reason: "no output"},
			}},
			retryAt("4"),
		},
		{
			"an end that repeats an earlier end but not the previous one gives a gap",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "failed", Reason: "exit 2"},
				{ID: workID("reviewer 1 try 2"), End: "overtime", Reason: "ran long"},
				{ID: workID("reviewer 1 try 3"), End: "failed", Reason: "exit 3"},
			}},
			gapAt("reviewer 1 try 3", repeated("failed", "exit 3", "reviewer 1", "reviewer 1 try 3")),
		},
		{
			"two ends of the same kind with other reason text give a gap",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "silent", Reason: "the model said it was reading files"},
				{ID: workID("reviewer 1 try 2"), End: "silent", Reason: "the model said it was running tests"},
			}},
			gapAt("reviewer 1 try 2", repeated("silent", "the model said it was running tests", "reviewer 1",
				"reviewer 1 try 2")),
		},
		{
			"checks_failed ends on other checks start another try",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "checks_failed", Reason: "return: a", Checks: []store.StepCheck{
					{Round: 1, Name: "return", OK: false, Detail: "a"},
				}},
				{ID: workID("reviewer 1 try 2"), End: "checks_failed", Reason: "schema: b", Checks: []store.StepCheck{
					{Round: 1, Name: "return", OK: true}, {Round: 2, Name: "schema", OK: false, Detail: "b"},
				}},
			}},
			retryAt("3"),
		},
		{
			"checks_failed ends on the same check with other detail give a gap",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "checks_failed", Reason: "return: a", Checks: []store.StepCheck{
					{Round: 1, Name: "return", OK: false, Detail: "a"},
				}},
				{ID: workID("reviewer 1 try 2"), End: "checks_failed", Reason: "return: b", Checks: []store.StepCheck{
					{Round: 1, Name: "return", OK: false, Detail: "b"},
				}},
			}},
			gapAt("reviewer 1 try 2", repeated("checks_failed", "return: b", "reviewer 1", "reviewer 1 try 2")),
		},
		{
			"two identical costly ends in a row give a gap that names both steps",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "overtime", Reason: "ran long"},
				{ID: workID("reviewer 1 try 2"), End: "failed", Reason: "exit 2"},
				{ID: workID("reviewer 1 try 3"), End: "failed", Reason: "exit 2"},
			}},
			gapAt("reviewer 1 try 3", repeated("failed", "exit 2", "reviewer 1 try 2", "reviewer 1 try 3")),
		},
		{
			"a restart between two identical costly ends does not break the repeat",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "failed", Reason: "exit 2"},
				{ID: workID("reviewer 1 try 2"), End: "engine_restarted"},
				{ID: workID("reviewer 1 try 3"), End: "failed", Reason: "exit 2"},
			}},
			gapAt("reviewer 1 try 3", repeated("failed", "exit 2", "reviewer 1", "reviewer 1 try 3")),
		},
		{
			"a held stop between two identical costly ends does not break the repeat",
			node,
			Rows{
				Reviewers: security,
				Review:    store.Review{Holds: []string{workID("reviewer 1 try 2")}},
				Steps: []store.StepRow{
					{ID: workID("reviewer 1"), End: "failed", Reason: "exit 2"},
					{ID: workID("reviewer 1 try 2"), End: "stopped", Reason: "owner stopped it"},
					{ID: workID("reviewer 1 try 3"), End: "failed", Reason: "exit 2"},
				},
			},
			gapAt("reviewer 1 try 3", repeated("failed", "exit 2", "reviewer 1", "reviewer 1 try 3")),
		},
		{
			"restarts that another end separates make no repeat",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "engine_restarted", Revision: "rev-a"},
				{ID: workID("reviewer 1 try 2"), End: "failed", Reason: "exit 2", Revision: "rev-a"},
				{ID: workID("reviewer 1 try 3"), End: "engine_restarted", Revision: "rev-a"},
			}},
			retryAt("4"),
		},
		{
			"two tries in a row lost at a restart at one revision give a gap that says so",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "failed", Reason: "exit 2", Revision: "rev-a"},
				{ID: workID("reviewer 1 try 2"), End: "engine_restarted", Revision: "rev-a"},
				{ID: workID("reviewer 1 try 3"), End: "engine_restarted", Revision: "rev-a"},
			}},
			gapAt("reviewer 1 try 3", "reviewer 1 was lost at a restart on two tries in a row at rev-a, with "+
				"nothing between them (step "+workID("reviewer 1 try 2")+", then step "+workID("reviewer 1 try 3")+")"),
		},
		{
			"restarts in a row at another revision start another try",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "engine_restarted", Revision: "rev-a"},
				{ID: workID("reviewer 1 try 2"), End: "engine_restarted", Revision: "rev-b"},
			}},
			retryAt("3"),
		},
		{
			"gate_failed without findings is a costly end",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "gate_failed", Result: reviewNoFindingReturn, Reason: "no finding"},
				{
					ID:     workID("reviewer 1 try 2"),
					End:    "gate_failed",
					Result: reviewNoFindingReturn,
					Reason: "no finding",
				},
			}},
			gapAt("reviewer 1 try 2", repeated("gate_failed", "no finding", "reviewer 1", "reviewer 1 try 2")),
		},
		{
			"gate_failed with a blocked status is a costly end",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "gate_failed", Result: reviewBlockedReturn, Reason: "blocked"},
				{ID: workID("reviewer 1 try 2"), End: "gate_failed", Result: reviewBlockedReturn, Reason: "blocked"},
			}},
			gapAt("reviewer 1 try 2", repeated("gate_failed", "blocked", "reviewer 1", "reviewer 1 try 2")),
		},
	})
}

// TestReviewVerdicts checks the verdict each reviewer's settled step gives. A reviewer whose return leaves an assertion
// undetermined records an undetermined verdict with its step's reason, and the review goes on: it is not a costly end
// that a second try would repeat. The reason names every assertion that is not holds, so a finding raised beside it is
// not lost from the record.
func TestReviewVerdicts(t *testing.T) {
	t.Parallel()
	node := nodeWith(testRev, false)
	security := []Reviewer{{Name: "security", Verify: true}}
	checkDecisions(t, Review{}, []decideCase{
		{
			"undetermined reviewer records its verdict with the step's reason",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{
					ID:     workID("reviewer 1"),
					End:    "gate_failed",
					Result: reviewUndeterminedAlone,
					Reason: "undetermined: the suite passes",
				},
			}},
			Action{
				Kind: ActEnd, Outcome: outcomePassed, Output: "security: undetermined",
				Verdicts: []store.ReviewVerdict{{
					Position: 1, Reviewer: "security", Step: workID("reviewer 1"), Verdict: "undetermined",
					Reason: "undetermined: the suite passes",
				}},
			},
		},
		{
			"undetermined reviewer beside a holding one ends the review with both",
			node,
			Rows{
				Reviewers: []Reviewer{{Name: "security"}, {Name: "perf"}},
				Steps: []store.StepRow{
					{
						ID:     workID("reviewer 1"),
						End:    "gate_failed",
						Result: reviewUndeterminedAlone,
						Reason: "undetermined: a",
					},
					{ID: workID("reviewer 2"), End: "done"},
				},
			},
			Action{
				Kind: ActEnd, Outcome: outcomePassed, Output: "security: undetermined\nperf: holds",
				Verdicts: []store.ReviewVerdict{
					{
						Position: 1, Reviewer: "security", Step: workID("reviewer 1"), Verdict: "undetermined",
						Reason: "undetermined: a",
					},
					{Position: 2, Reviewer: "perf", Step: workID("reviewer 2"), Verdict: "holds"},
				},
			},
		},
		{
			"undetermined assertion beside a finding is undetermined with the step's reason, and its finding is settled",
			node,
			Rows{Reviewers: []Reviewer{{Name: "perf"}}, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "gate_failed", Result: reviewUndeterminedReturn, Reason: "undecided"},
			}},
			Action{
				Kind: ActEnd, Outcome: outcomePassed, Output: "perf: undetermined",
				Verdicts: []store.ReviewVerdict{
					{
						Position: 1,
						Reviewer: "perf",
						Step:     workID("reviewer 1"),
						Verdict:  "undetermined",
						Reason:   "undecided",
					},
				},
				Ledger: []store.LedgerFinding{{
					ID: "perf-1", Position: 1, Reviewer: "perf", Finding: "f1", Claim: "claim 1",
					Citation: "file1.go:1", Location: "file1.go", Evidence: "seen 1", VerifyBy: "read 1",
					Result: "confirmed", Reason: "unverified: reviewer perf has verify off", Unverified: true,
				}},
			},
		},
		{
			"fails beside an undetermined assertion fails, and its finding is settled",
			node,
			Rows{Reviewers: []Reviewer{{Name: "perf"}}, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "gate_failed", Result: reviewFailsBesideUndetermined, Reason: "mixed"},
			}},
			Action{
				Kind:    ActEnd,
				Outcome: outcomePassed,
				Output:  "perf: fails",
				Verdicts: []store.ReviewVerdict{
					{Position: 1, Reviewer: "perf", Step: workID("reviewer 1"), Verdict: "fails"},
				},
				Ledger: []store.LedgerFinding{{
					ID: "perf-1", Position: 1, Reviewer: "perf", Finding: "f1", Claim: "claim 1",
					Citation: "file1.go:1", Location: "file1.go", Evidence: "seen 1", VerifyBy: "read 1",
					Result: "confirmed", Reason: "unverified: reviewer perf has verify off", Unverified: true,
				}},
			},
		},
		{
			"done reviewer holds",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{{ID: workID("reviewer 1"), End: "done"}}},
			Action{
				Kind: ActEnd, Outcome: outcomePassed, Output: "security: holds",
				Verdicts: []store.ReviewVerdict{{
					Position: 1, Reviewer: "security", Step: workID("reviewer 1"), Verdict: "holds",
				}},
			},
		},
		{
			"fails with verify off confirms its findings unverified",
			node,
			Rows{Reviewers: []Reviewer{{Name: "perf"}}, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "gate_failed", Result: reviewTwoFindingsReturn},
			}},
			Action{
				Kind: ActEnd, Outcome: outcomePassed, Output: "perf: fails",
				Verdicts: []store.ReviewVerdict{{
					Position: 1, Reviewer: "perf", Step: workID("reviewer 1"), Verdict: "fails",
				}},
				Ledger: []store.LedgerFinding{
					reviewUnverifiedAt("perf", 1, 1),
					reviewUnverifiedAt("perf", 2, 2),
				},
			},
		},
		{
			"ledger places findings in order across reviewers",
			node,
			Rows{Reviewers: []Reviewer{{Name: "security"}, {Name: "perf"}}, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "gate_failed", Result: reviewOneFindingReturn},
				{ID: workID("reviewer 2"), End: "gate_failed", Result: reviewTwoFindingsReturn},
			}},
			Action{
				Kind: ActEnd, Outcome: outcomePassed, Output: "security: fails\nperf: fails",
				Verdicts: []store.ReviewVerdict{
					{Position: 1, Reviewer: "security", Step: workID("reviewer 1"), Verdict: "fails"},
					{Position: 2, Reviewer: "perf", Step: workID("reviewer 2"), Verdict: "fails"},
				},
				Ledger: []store.LedgerFinding{
					reviewUnverifiedAt("security", 1, 1),
					reviewUnverifiedAt("perf", 1, 2),
					reviewUnverifiedAt("perf", 2, 3),
				},
			},
		},
		{
			"holds, fails and gap end one review",
			node,
			Rows{
				Reviewers: []Reviewer{{Name: "security", Verify: true}, {Name: "perf"}, {Name: "lint"}},
				Steps: []store.StepRow{
					{ID: workID("reviewer 1"), End: "done"},
					{ID: workID("reviewer 2"), End: "gate_failed", Result: reviewOneFindingReturn},
					{ID: workID("reviewer 3"), End: "failed", Reason: "exit 2"},
					{ID: workID("reviewer 3 try 2"), End: "failed", Reason: "exit 2"},
				},
			},
			Action{
				Kind: ActEnd, Outcome: outcomePassed, Output: "security: holds\nperf: fails\nlint: gap",
				Verdicts: []store.ReviewVerdict{
					{Position: 1, Reviewer: "security", Step: workID("reviewer 1"), Verdict: "holds"},
					{Position: 2, Reviewer: "perf", Step: workID("reviewer 2"), Verdict: "fails"},
					{
						Position: 3, Reviewer: "lint", Step: workID("reviewer 3 try 2"), Verdict: "gap",
						Reason: "reviewer 3 ended as an earlier try did, with no change: failed: exit 2 (step " +
							workID("reviewer 3") + ", then step " + workID("reviewer 3 try 2") + ")",
					},
				},
				Ledger: []store.LedgerFinding{reviewUnverifiedAt("perf", 1, 1)},
			},
		},
	})
}

func TestReviewVerifiers(t *testing.T) {
	t.Parallel()
	node := nodeWith(testRev, false)
	security := []Reviewer{{Name: "security", Verify: true}}
	failed := store.StepRow{ID: workID("reviewer 1"), End: "gate_failed", Result: reviewOneFindingReturn}
	verdictOf := func(result, reason string) store.LedgerFinding {
		finding := reviewRaised("security", 1)
		finding.Position = 1
		finding.Step = workID("verify 1 1")
		finding.Result = result
		finding.Reason = reason
		return finding
	}
	verdictEnd := func(ledger ...store.LedgerFinding) Action {
		return Action{
			Kind:    ActEnd,
			Outcome: outcomePassed,
			Output:  "security: fails",
			Verdicts: []store.ReviewVerdict{
				{Position: 1, Reviewer: "security", Step: workID("reviewer 1"), Verdict: "fails"},
			},
			Ledger: ledger,
		}
	}
	verifierStart := func(place int) Unit {
		return Unit{
			ID: workID("verify 1 " + strconv.Itoa(place)), Part: "verify 1 " + strconv.Itoa(place),
			Reviewer: "security", RaisedBy: workID("reviewer 1"), Finding: reviewRaised("security", place),
		}
	}
	checkDecisions(t, Review{}, []decideCase{
		{
			"each finding of a failed reviewer starts one verifier",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "gate_failed", Result: reviewTwoFindingsReturn},
			}},
			Action{
				Kind:  ActStart,
				IDs:   []string{workID("verify 1 1"), workID("verify 1 2")},
				Units: []Unit{verifierStart(1), verifierStart(2)},
			},
		},
		{
			"verifier starts give none on a paused epic",
			node,
			Rows{Epic: store.ChangeRow{Paused: true}, Reviewers: security, Steps: []store.StepRow{
				{ID: workID("reviewer 1"), End: "gate_failed", Result: reviewTwoFindingsReturn},
			}},
			Action{Kind: ActNone},
		},
		{
			"confirming verifier keeps its finding confirmed",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				failed, {ID: workID("verify 1 1"), End: "done", Result: reviewConfirmedReturn},
			}},
			verdictEnd(verdictOf("confirmed", "the claim holds")),
		},
		{
			"dropping verifier drops its finding",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				failed, {ID: workID("verify 1 1"), End: "done", Result: reviewDroppedReturn},
			}},
			verdictEnd(verdictOf("dropped", "the claim is wrong")),
		},
		{
			"undetermined verifier leaves its finding undetermined",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				failed, {ID: workID("verify 1 1"), End: "done", Result: reviewUndeterminedVerify},
			}},
			verdictEnd(verdictOf("undetermined", "cannot tell")),
		},
		{
			"verifier gap leaves its finding undetermined with the gap's reason",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				failed,
				{ID: workID("verify 1 1"), End: "failed", Reason: "exit 2"},
				{ID: workID("verify 1 1 try 2"), End: "failed", Reason: "exit 2"},
			}},
			verdictEnd(func() store.LedgerFinding {
				finding := verdictOf("undetermined",
					"verify 1 1 ended as an earlier try did, with no change: failed: exit 2 (step "+
						workID("verify 1 1")+", then step "+workID("verify 1 1 try 2")+")")
				finding.Step = workID("verify 1 1 try 2")
				return finding
			}()),
		},
		{
			"verifier result other than its three costs one end",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{
				failed, {ID: workID("verify 1 1"), End: "done", Result: reviewClosedReturn},
			}},
			Action{
				Kind: ActStart,
				IDs:  []string{workID("verify 1 1 try 2")},
				Units: []Unit{
					{
						ID:       workID("verify 1 1 try 2"),
						Part:     "verify 1 1",
						Reviewer: "security",
						RaisedBy: workID("reviewer 1"),
						Finding:  reviewRaised("security", 1),
					},
				},
			},
		},
		{
			"running verifier gives none",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{failed, {ID: workID("verify 1 1")}}},
			Action{Kind: ActNone},
		},
	})
}

func TestFindingVerdictHistorical(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`{"status":"done","results":[{"id":"F1","result":"confirmed","evidence":"a.go:1"}]}`,
		`{"status":"done","result":"confirmed","evidence":"a.go:1"}`,
	} {
		if result, evidence, ok := reviewVerifierVerdict(
			store.StepRow{End: "done", Result: raw},
		); !ok || result != "confirmed" ||
			evidence != "a.go:1" {
			t.Errorf("read %s as %q, %q, %t", raw, result, evidence, ok)
		}
	}
	for _, raw := range []string{
		`{"result":"closed","evidence":"a.go:1","results":[{"result":"open"}]}`,
		`{"results":[{"result":"closed"},{"result":"open"}]}`,
		`{"result":"closed","evidence":" "}`,
	} {
		if closureIsVerdict(store.StepRow{End: "done", Result: raw}) {
			t.Errorf("accepted %s", raw)
		}
	}
}
