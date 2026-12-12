package kinds

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// changeNote is the line a failure's text carries for a change triage that cites nothing and gives no reason.
const changeNote = "triage: change"

// changeTriaged returns the triage of the check with id that found a change, citing nothing and giving no reason.
func changeTriaged(id string) store.GateTriage {
	return store.GateTriage{Check: id, Verdict: TriageChange}
}

// triaged returns the triage of the check with id that gave verdict, quoting evidence.
func triaged(id, verdict, evidence string) store.GateTriage {
	return store.GateTriage{Check: id, Verdict: verdict, Evidence: evidence}
}

// triageStepID returns the id of the first try of the triage step of the check whose work is part, of the test run at
// attempt 1.
func triageStepID(part string) string {
	return workID("triage " + part)
}

// triageTryID returns the id of try n, counted from 1, of the triage step of the check of the test run's gate.
func triageTryID(n int) string {
	if n == 1 {
		return triageStepID("check")
	}
	return workID(fmt.Sprintf("triage check try %d", n))
}

// triageStart returns the action that starts the triage of the check of part, with the checks before it, for gate.
func triageStart(part string, before []string, gate string) Action {
	ids := append([]string{triageStepID(part), workID(part)}, before...)
	return Action{Kind: ActTriage, IDs: ids, Items: []string{TriageStart, gate}}
}

// triageCheckCases returns the decisions a gate or command node of kind makes for a check that ran and failed, with gate
// the name its triage action carries.
func triageCheckCases(kind, gate string) []decideCase {
	node := gateNode(kind, true)
	if gate != "" {
		node.Def.Settings = &workflow.Settings{Gate: gate}
	}
	failed := failedCheck("check")
	return []decideCase{
		{
			"failed check starts its triage",
			node,
			Rows{Checks: []store.NodeCheck{failed}},
			triageStart("check", nil, gate),
		},
		{
			"timed out check starts its triage",
			node,
			Rows{Checks: []store.NodeCheck{timedOutCheck("check")}},
			triageStart("check", nil, gate),
		},
		{
			"failed check of a paused epic waits for its triage",
			node,
			Rows{Epic: store.ChangeRow{Paused: true}, Checks: []store.NodeCheck{failed}},
			Action{Kind: ActNone},
		},
		{
			"failed check of a parked epic waits for its triage",
			node,
			Rows{Epic: store.ChangeRow{Parked: "waiting on the operator"}, Checks: []store.NodeCheck{failed}},
			Action{Kind: ActNone},
		},
		{
			"triage whose step runs waits",
			node,
			Rows{Checks: []store.NodeCheck{failed}, Steps: []store.StepRow{{ID: triageStepID("check")}}},
			Action{Kind: ActNone},
		},
		{
			"triage whose step ended is recorded",
			node,
			Rows{Checks: []store.NodeCheck{failed}, Steps: []store.StepRow{{ID: triageStepID("check"), End: "done"}}},
			Action{
				Kind: ActTriage, IDs: []string{triageStepID("check"), workID("check")},
				Items: []string{TriageRecord, gate},
			},
		},
		{
			"environment triage reruns the check",
			node,
			Rows{Checks: []store.NodeCheck{failed}, Triages: []store.GateTriage{
				triaged(workID("check"), TriageEnvironment, "load 139.20 121.48 131.33, nproc 32"),
			}},
			Action{Kind: ActStart, IDs: []string{workID("check rerun")}},
		},
		{
			"flake triage reruns the check",
			node,
			Rows{Checks: []store.NodeCheck{failed}, Triages: []store.GateTriage{
				triaged(workID("check"), TriageFlake, "--- FAIL: TestRace"),
			}},
			Action{Kind: ActStart, IDs: []string{workID("check rerun")}},
		},
		{
			"rerun that passes passes",
			node,
			Rows{
				Checks:  []store.NodeCheck{failed, passedCheck("check rerun")},
				Triages: []store.GateTriage{triaged(workID("check"), TriageEnvironment, "load 99")},
			},
			Action{Kind: ActEnd, Outcome: outcomePassed},
		},
		{
			"rerun that fails starts its own triage",
			node,
			Rows{
				Checks:  []store.NodeCheck{failed, failedCheck("check rerun")},
				Triages: []store.GateTriage{triaged(workID("check"), TriageFlake, "--- FAIL: TestRace")},
			},
			triageStart("check rerun", []string{workID("check")}, gate),
		},
		{
			"change triage fails the check with the triage's line",
			node,
			Rows{Checks: []store.NodeCheck{failed}, Triages: []store.GateTriage{{
				Check: workID("check"), Verdict: TriageChange, Citation: "--- FAIL: TestX",
				Reason: "the batch broke it",
			}}},
			Action{
				Kind: ActEnd, Outcome: outcomeFailed,
				Output: `triage: change, citing "--- FAIL: TestX": the batch broke it`,
			},
		},
		{
			"change triage waits for the refs check",
			gateNode(kind, false),
			Rows{Checks: []store.NodeCheck{failed}, Triages: []store.GateTriage{changeTriaged(workID("check"))}},
			Action{Kind: ActRefs},
		},
	}
}

func TestGateTriage(t *testing.T) {
	t.Parallel()
	checkDecisions(t, Gate{}, triageCheckCases("gate", "lint"))
}

func TestCommandTriage(t *testing.T) {
	t.Parallel()
	checkDecisions(t, Command{}, triageCheckCases("command", ""))
}

// TestCostIsNeverTriaged: a cost check that exits nonzero ends passed with its output, with no triage started, since
// the cost is measured and never judged.
func TestCostIsNeverTriaged(t *testing.T) {
	t.Parallel()
	got := Cost{}.Decide(gateNode("cost", true), Rows{Checks: []store.NodeCheck{failedCheck("check")}})
	want := Action{Kind: ActEnd, Outcome: outcomePassed}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Decide() = %+v, want %+v", got, want)
	}
}

// failedChecks returns the checks of part of the test run, the first and then count reruns, each failed, each printing
// on its stdout the line its place in evidence gives, or nothing past its end, with the triages that give verdicts in
// turn, each quoting that line.
func failedChecks(part string, count int, verdicts, evidence []string) ([]store.NodeCheck, []store.GateTriage) {
	checks := make([]store.NodeCheck, 0, count+1)
	triages := make([]store.GateTriage, 0, len(verdicts))
	for k := range count + 1 {
		check := failedCheck(runWork(part, k))
		if k < len(evidence) {
			check.Stdout = evidence[k] + "\n"
		}
		checks = append(checks, check)
		if k < len(verdicts) {
			triages = append(triages, triaged(workID(runWork(part, k)), verdicts[k], evidence[k]))
		}
	}
	return checks, triages
}

// TestTriageVerdictsHaveNoBudget: an environment or flake verdict reruns its part whatever reruns came before it, past
// the two environment, one flake and three reruns the triage used to be held to, while each check failed otherwise
// than every earlier check of its part; a verdict that repeats an earlier triage's on a check whose output shows the
// same failure but for its timings and ids ends the part failed with that fact.
func TestTriageVerdictsHaveNoBudget(t *testing.T) {
	t.Parallel()
	node := gateNode("gate", true)
	verdicts := []string{TriageEnvironment, TriageEnvironment, TriageFlake, TriageEnvironment, TriageFlake}
	quotes := []string{
		"--- FAIL: TestLoad (0.03s)", "FAIL\texample.test/box\t0.1s", "--- FAIL: TestRace (0.03s)",
		`level=error msg="no slot after 12s"`, "--- FAIL: TestOther (0.20s)",
	}
	five, fiveTriages := failedChecks("check", 4, verdicts, quotes)
	repeated, repeatedTriages := failedChecks("check", 1,
		[]string{TriageFlake, TriageFlake}, []string{"--- FAIL: TestRace (0.03s)", "--- FAIL:   TestRace (12.40s)"})
	cases := []decideCase{
		{
			"a fifth verdict, past the old budget, reruns its part",
			node,
			Rows{Checks: five, Triages: fiveTriages},
			Action{Kind: ActStart, IDs: []string{workID(runWork("check", 5))}},
		},
		{
			"a third environment verdict, past the old budget, reruns its part",
			node,
			Rows{
				Checks: five[:3],
				Triages: []store.GateTriage{
					fiveTriages[0],
					fiveTriages[1],
					triaged(five[2].ID, TriageEnvironment, "--- FAIL: TestRace (0.03s)"),
				},
			},
			Action{Kind: ActStart, IDs: []string{workID(runWork("check", 3))}},
		},
		{
			"a failure after many reruns is still triaged",
			node,
			Rows{Checks: append(five, failedCheck(runWork("check", 5))), Triages: fiveTriages},
			triageStart(runWork("check", 5), []string{
				five[0].ID, five[1].ID, five[2].ID, five[3].ID, five[4].ID,
			}, ""),
		},
		{
			"a flake verdict on the failure of the flake before it fails the part with why",
			node,
			Rows{Checks: repeated, Triages: repeatedTriages},
			Action{
				Kind: ActEnd, Outcome: outcomeFailed,
				Output: `triage: flake, quoting "--- FAIL:   TestRace (12.40s)"; the gate was rerun on its earlier ` +
					"triages' verdicts (flake) and failed again; " + triageStallOf(TriageFlake, "check") + "\n" +
					repeated[1].Stdout,
			},
		},
		{
			"a flake verdict on the failure of a check before the one before it fails the part with why",
			node,
			Rows{Checks: withStdout(five[:4], 3, "--- FAIL: TestRace (1.10s)\n"), Triages: []store.GateTriage{
				fiveTriages[0], fiveTriages[1], fiveTriages[2],
				triaged(five[3].ID, TriageFlake, "--- FAIL: TestRace (1.10s)"),
			}},
			Action{
				Kind: ActEnd, Outcome: outcomeFailed,
				Output: `triage: flake, quoting "--- FAIL: TestRace (1.10s)"; the gate was rerun on its earlier ` +
					"triages' verdicts (environment, environment, flake) and failed again; " +
					triageStallOf(TriageFlake, runWork("check", 2)) + "\n--- FAIL: TestRace (1.10s)\n",
			},
		},
		{
			"an environment verdict after a flake on the same line reruns, the verdict having changed",
			node,
			Rows{Checks: repeated, Triages: []store.GateTriage{
				repeatedTriages[0], triaged(repeated[1].ID, TriageEnvironment, "--- FAIL: TestRace"),
			}},
			Action{Kind: ActStart, IDs: []string{workID(runWork("check", 2))}},
		},
	}
	checkDecisions(t, Gate{}, cases)
}

// withStdout returns a copy of checks whose check at i printed stdout.
func withStdout(checks []store.NodeCheck, i int, stdout string) []store.NodeCheck {
	checks = slices.Clone(checks)
	checks[i].Stdout = stdout
	return checks
}

// TestTriageRepeatReadsTheCheckNotTheQuote: whether a triage repeats an earlier one is read from the checks' own
// output, never from the lines the triages chose to quote: a triage that quotes another line of the same failure still
// repeats, and one that quotes the same line as before on a check whose output failed otherwise reruns its part.
func TestTriageRepeatReadsTheCheckNotTheQuote(t *testing.T) {
	t.Parallel()
	node := gateNode("gate", true)
	output := "=== RUN   TestRace\n--- FAIL: TestRace (0.03s)\n    race_test.go:12: got 3, want 4\nFAIL\n"
	again := "=== RUN   TestRace\n    race_test.go:12: got 9, want 4\n--- FAIL: TestRace (2.71s)\nFAIL\nFAIL\n"
	checks := []store.NodeCheck{failedCheck("check"), failedCheck(runWork("check", 1))}
	checks[0].Stdout, checks[1].Stdout = output, again
	other := withStdout(checks, 1, "--- FAIL: TestOther (0.03s)\nFAIL\n")
	cases := []decideCase{
		{
			"another quote of the same failure repeats",
			node,
			Rows{Checks: checks, Triages: []store.GateTriage{
				triaged(checks[0].ID, TriageFlake, "--- FAIL: TestRace (0.03s)"),
				triaged(checks[1].ID, TriageFlake, "race_test.go:12: got 9, want 4"),
			}},
			Action{
				Kind: ActEnd, Outcome: outcomeFailed,
				Output: `triage: flake, quoting "race_test.go:12: got 9, want 4"; the gate was rerun on its earlier ` +
					"triages' verdicts (flake) and failed again; " + triageStallOf(TriageFlake, "check") + "\n" + again,
			},
		},
		{
			"the same quote on another failure reruns",
			node,
			Rows{Checks: other, Triages: []store.GateTriage{
				triaged(other[0].ID, TriageFlake, "--- FAIL: TestRace (0.03s)"),
				triaged(other[1].ID, TriageFlake, "--- FAIL: TestRace (0.03s)"),
			}},
			Action{Kind: ActStart, IDs: []string{workID(runWork("check", 2))}},
		},
	}
	checkDecisions(t, Gate{}, cases)
}

// TestTriageTriesAgainOnItsOwnFailure: a triage step that ends without a done return failed on its own infrastructure,
// so its next try starts and nothing is recorded; a try whose end an earlier try ended with too, whatever its reason,
// is recorded, which JudgeTriage reads as nothing having judged the failure; a try that ends otherwise than every
// earlier try starts the next, and a restart's end is never compared.
func TestTriageTriesAgainOnItsOwnFailure(t *testing.T) {
	t.Parallel()
	node := gateNode("gate", true)
	failed := failedCheck("check")
	crashed := store.StepRow{ID: triageTryID(1), End: "failed", Reason: "claude exited 1"}
	restarted := store.StepRow{ID: triageTryID(2), End: "engine_restarted", Reason: "orreryd restarted"}
	tryAction := func(n int, mode string) Action {
		return Action{
			Kind: ActTriage, IDs: []string{triageTryID(n), workID("check")}, Items: []string{mode, ""},
		}
	}
	cases := []decideCase{
		{
			"a crashed triage starts its next try",
			node,
			Rows{Checks: []store.NodeCheck{failed}, Steps: []store.StepRow{crashed}},
			tryAction(2, TriageStart),
		},
		{
			"a try that ends otherwise than the one before it starts a third",
			node,
			Rows{Checks: []store.NodeCheck{failed}, Steps: []store.StepRow{crashed, restarted}},
			tryAction(3, TriageStart),
		},
		{
			"a try that ends as the one before it did is recorded",
			node,
			Rows{Checks: []store.NodeCheck{failed}, Steps: []store.StepRow{
				crashed, {ID: triageTryID(2), End: "failed", Reason: "claude exited 1"},
			}},
			tryAction(2, TriageRecord),
		},
		{
			"a try that ends as a try before the one before it did is recorded, whatever its reason",
			node,
			Rows{Checks: []store.NodeCheck{failed}, Steps: []store.StepRow{
				crashed, {ID: triageTryID(2), End: "checks_failed", Reason: "the return failed its schema"},
				{
					ID: triageTryID(3), End: "failed",
					Reason: "claude exited 1 after 12s (request 0f8e2c1a-77b4-4c2e-9a51-3d1e0b6f9a10)",
				},
			}},
			tryAction(3, TriageRecord),
		},
		{
			"a try a restart ended after another is not compared with it",
			node,
			Rows{Checks: []store.NodeCheck{failed}, Steps: []store.StepRow{
				restarted0(), {ID: triageTryID(2), End: "engine_restarted", Reason: "orreryd restarted"},
			}},
			tryAction(3, TriageStart),
		},
		{
			"a try that ends done after a crash is recorded",
			node,
			Rows{Checks: []store.NodeCheck{failed}, Steps: []store.StepRow{
				crashed, {ID: triageTryID(2), End: "done"},
			}},
			tryAction(2, TriageRecord),
		},
		{
			"the next try waits while the epic is paused",
			node,
			Rows{
				Epic:   store.ChangeRow{Paused: true},
				Checks: []store.NodeCheck{failed},
				Steps:  []store.StepRow{crashed},
			},
			Action{Kind: ActNone},
		},
	}
	checkDecisions(t, Gate{}, cases)
	rows := Rows{
		Runs: []store.NodeRun{gateNode("gate", true).Run}, Checks: []store.NodeCheck{failed},
		Steps: []store.StepRow{crashed},
	}
	if id, ok := TriagedCheck(rows, "plan/S1/unit", triageTryID(2)); !ok || id != failed.ID {
		t.Errorf("TriagedCheck of the second try = %q, %v, want %q", id, ok, failed.ID)
	}
	if _, ok := TriagedCheck(rows, "plan/S1/unit", triageTryID(3)); ok {
		t.Errorf("TriagedCheck of a third try whose second is not stored found a check")
	}
}

// restarted0 returns the first try of the triage of the test run's gate, as a restart ended it.
func restarted0() store.StepRow {
	return store.StepRow{ID: triageTryID(1), End: "engine_restarted", Reason: "orreryd restarted"}
}

// TestIntegrateDoneGateTriage: a Done gate that fails starts its triage under the integrate run's id, an environment
// verdict reruns it, and a change ends the batch red with the triage's line.
func TestIntegrateDoneGateTriage(t *testing.T) {
	t.Parallel()
	epic := integrateEpic()
	cases := []decideCase{
		{
			"failed Done gate starts its triage",
			batchNode(testRev, composedOne(), true),
			Rows{Epic: epic, Checks: []store.NodeCheck{failedCheck("done 1")}},
			triageStart("done 1", nil, "just check"),
		},
		{
			"environment triage reruns the Done gate",
			batchNode(testRev, composedOne(), true),
			Rows{
				Epic: epic, Checks: []store.NodeCheck{failedCheck("done 1")},
				Triages: []store.GateTriage{triaged(workID("done 1"), TriageEnvironment, "load 300")},
			},
			Action{Kind: ActStart, IDs: []string{workID("done 1 rerun")}, Items: []string{"just check"}},
		},
		{
			"change triage ends the batch red with its line",
			batchNode(testRev, composedOne(), true),
			Rows{
				Epic: epic, Checks: []store.NodeCheck{failedCheck("done 1")},
				Triages: []store.GateTriage{{
					Check: workID("done 1"), Verdict: TriageChange, Citation: "a.go:3: unused", Reason: "lint finding",
				}},
			},
			Action{
				Kind: ActEnd, Outcome: outcomeFailed,
				Output: `Done gate just check failed; triage: change, citing "a.go:3: unused": lint finding`,
			},
		},
	}
	checkDecisions(t, Integrate{}, cases)
}

// triageOutput is the output of a failed check the tests judge triages of: a test budget cut short under load.
func triageOutput() store.NodeCheck {
	return store.NodeCheck{
		ID: workID("check"), State: store.NodeEnded, Exit: 124,
		Stdout: "ok  \tgithub.com/x/y\t257.075s\n",
		Stderr: "gate-remote: running just check here (no box; load 139.20 121.48 131.33, nproc 32)\n" +
			"\x1b[35;1mwarning:\x1b[0m slow\ntests exceeded 360s budget\n--- FAIL: TestSlow (3.46s)\n" +
			"error: recipe `cover` failed with exit code 124\n",
	}
}

// triageRow returns the ended step row of a triage whose step ended end with ret as its return.
func triageRow(t *testing.T, end string, ret map[string]string) store.StepRow {
	t.Helper()
	encoded, err := json.Marshal(ret)
	if err != nil {
		t.Fatalf("encode return: %v", err)
	}
	return store.StepRow{ID: triageStepID("check"), End: end, Result: string(encoded)}
}

func TestJudgeTriage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		end  string
		ret  map[string]string
		want store.GateTriage
	}{
		{
			"environment whose evidence is in the tails stands",
			"done",
			map[string]string{
				"verdict":  "environment",
				"evidence": "load 139.20   121.48 131.33, nproc 32\ntests exceeded 360s budget",
				"reason":   "the host was loaded",
			},
			store.GateTriage{
				Verdict:  TriageEnvironment,
				Evidence: "load 139.20   121.48 131.33, nproc 32\ntests exceeded 360s budget",
				Reason:   "the host was loaded",
			},
		},
		{
			"evidence quoting a line with its escapes taken out stands",
			"done",
			map[string]string{"verdict": "flake", "evidence": "warning: slow", "reason": "timing"},
			store.GateTriage{Verdict: TriageFlake, Evidence: "warning: slow", Reason: "timing"},
		},
		{
			"environment with evidence not in the tails counts as a change",
			"done",
			map[string]string{"verdict": "environment", "evidence": "load was very high", "reason": "loaded"},
			store.GateTriage{Verdict: TriageChange, Reason: `the triage answered environment, but its evidence is ` +
				`refused (evidence: "load was very high" does not appear in the gate's output; quote its lines ` +
				`exactly as they stand), so the failure counts as a change; its reason: loaded`},
		},
		{
			"environment with no evidence counts as a change",
			"done",
			map[string]string{"verdict": "environment", "evidence": "  ", "reason": "loaded"},
			store.GateTriage{Verdict: TriageChange, Reason: "the triage answered environment, but its evidence is " +
				"refused (evidence: a verdict of environment quotes the line or lines of the gate's output that " +
				"show it), so the failure counts as a change; its reason: loaded"},
		},
		{
			"flake whose evidence is in the tails stands",
			"done",
			map[string]string{"verdict": "flake", "evidence": "--- FAIL: TestSlow", "reason": "racy"},
			store.GateTriage{Verdict: TriageFlake, Evidence: "--- FAIL: TestSlow", Reason: "racy"},
		},
		{
			"change with a citation in the tails keeps it",
			"done",
			map[string]string{"verdict": "change", "citation": " --- FAIL: TestSlow (3.46s) ", "reason": "it hangs"},
			store.GateTriage{Verdict: TriageChange, Citation: "--- FAIL: TestSlow (3.46s)", Reason: "it hangs"},
		},
		{
			"change with a citation not in the tails drops it",
			"done",
			map[string]string{"verdict": "change", "citation": "--- FAIL: TestOther", "reason": "it hangs"},
			store.GateTriage{
				Verdict: TriageChange,
				Reason:  `it hangs (its citation "--- FAIL: TestOther" does not appear in the gate's output)`,
			},
		},
		{
			"change with no citation stands without one",
			"done",
			map[string]string{"verdict": "change", "citation": "", "reason": "the tails show none"},
			store.GateTriage{
				Verdict: TriageChange, Reason: "the tails show none (it cites no failing test or lint line)",
			},
		},
		{
			"unknown verdict counts as a change",
			"done",
			map[string]string{"verdict": "maybe", "reason": "unsure"},
			store.GateTriage{
				Verdict: TriageChange, Reason: `the triage named no known verdict ("maybe"), so the failure counts ` +
					"as a change",
			},
		},
		{
			"step that ended as an earlier try did fails the gate as with no triage",
			"stopped",
			nil,
			store.GateTriage{
				Verdict: TriageChange,
				Reason: "the triage step ended stopped, as an earlier try did, so nothing judged the failure and " +
					"the gate fails as it would with no triage",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := JudgeTriage(triageOutput(), triageRow(t, tc.end, tc.ret))
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("JudgeTriage() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestJudgeTriageRefusesAReturnThatDoesNotDecode: a done step whose return is not a JSON object counts as a change.
func TestJudgeTriageRefusesAReturnThatDoesNotDecode(t *testing.T) {
	t.Parallel()
	got := JudgeTriage(triageOutput(), store.StepRow{End: "done", Result: "not json"})
	if got.Verdict != TriageChange || !strings.HasPrefix(got.Reason, "the triage's return is refused") {
		t.Errorf("JudgeTriage() = %+v, want a change with the refusal", got)
	}
}

func TestTriageFailures(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		ret  string
		want []string
	}{
		{"environment quoting the tails passes", `{"verdict":"environment","evidence":"nproc 32"}`, nil},
		{"change citing nothing passes", `{"verdict":"change","citation":""}`, nil},
		{
			"environment quoting nothing fails",
			`{"verdict":"environment","evidence":""}`,
			[]string{"evidence: a verdict of environment quotes the line or lines of the gate's output that show it"},
		},
		{
			"flake quoting a line not in the tails fails on that line",
			`{"verdict":"flake","evidence":"nproc 32\nTestRace failed"}`,
			[]string{`evidence: "TestRace failed" does not appear in the gate's output; quote its lines exactly as ` +
				`they stand`},
		},
		{
			"change citing a line not in the tails fails",
			`{"verdict":"change","citation":"main.go:9: boom"}`,
			[]string{`citation: "main.go:9: boom" does not appear in the gate's output; cite the failing line ` +
				`exactly as it stands, or leave citation empty when the output shows none`},
		},
		{
			"unknown verdict fails",
			`{"verdict":"unsure"}`,
			[]string{`verdict: "unsure" is none of environment, flake and change`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := TriageFailures(triageOutput(), []byte(tc.ret)); !slices.Equal(got, tc.want) {
				t.Errorf("TriageFailures() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTriageText(t *testing.T) {
	t.Parallel()
	got := TriageText("\x1b[35;1mwarning:\x1b[0m a\r\nb\rc\x07\td")
	if want := "warning: a\nb\nc\td"; got != want {
		t.Errorf("TriageText() = %q, want %q", got, want)
	}
}
