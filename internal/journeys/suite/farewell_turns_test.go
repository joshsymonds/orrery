package suite

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// farewellPrompts returns, by role and form, the prompt production gives a turn of Change id. Where the builder is
// exported the prompt is its output; otherwise it is the part of the prompt the router reads, written as the cited
// builder writes it.
func farewellPrompts(t *testing.T, id string) map[string][2]string {
	t.Helper()
	epic := store.ChangeRow{ID: id, Title: "Greeting says goodbye"}
	task := store.ChangeTask{Seq: 1, Title: "Say goodbye after the greeting"}
	planned, err := planner.Prompt(epic, 1, nil, nil, nil, planner.Held{}, store.ParkHistory{})
	if err != nil {
		t.Fatalf("planner.Prompt: %v", err)
	}
	const base, revision = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"
	capture := `"/usr/bin/env","go","test","-count=1","-v","-run","^TestGreeting$","."`
	if id == director.JointChangeID {
		capture = strings.ReplaceAll(capture, "TestGreeting", workflow.FarewellTest)
	}
	request, err := prototext.Marshal(&v1.ProofRecord{
		Id: "green/" + id + "/review", Scope: &v1.ProofRecord_Scope{Change: id, Candidate: revision},
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Operation: &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{Assertion: "accepted-claim"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	reviewed := build.ReviewPrompt(epic, task, "floor", base, revision, store.StepCheck{}, nil)
	return map[string][2]string{
		"plan":   {"planner", planned},
		"gather": {"planner", "You are the evidence gatherer of epic " + id + ". Each brief below asks for evidence."},
		"write":  {"implementer", build.Brief(epic, task, gates.Gate{}, store.EvidenceRun{}, nil, nil, "")},
		"review": {"orrery-reviewer-floor", reviewed},
		"release": {
			"orrery-reviewer-release",
			"Release of epic " + id + " (Greeting says goodbye)\nThe release promises:",
		},
		"stage": {"orrery-reviewer-integration", "Epic " + id + " (Greeting says goodbye)\nRequirements:"},
		// interpret.verifyPrompt follows its role text with proof.Guide of the Change.
		"choose": {"judge", "You choose the verification one commit takes.\n" + proof.Guide(id) + "\n## Commit\n"},
		// enginehost.judgePrompt names the run's capture as a JSON array.
		"evidence": {"judge", "Read only the files listed below.\nCommand: [" + capture + "]\nExit: 1\n" +
			"Gate: evidence_judge"},
		// enginehost.ProofModel closes every verifier prompt with its request, citations and evidence.
		"verify": {"verifier", "Judge execution separately.\nRequest " + string(request) +
			"\nCitations []\nEvidence null"},
	}
}

// Every production prompt of the farewell Change routes to the farewell, and none of the greeting Change's does.
func TestFarewellOwnsOnlyTheFarewellChangesTurns(t *testing.T) {
	t.Parallel()
	for _, id := range []string{director.ChangeID, director.JointChangeID} {
		for form, asked := range farewellPrompts(t, id) {
			if got, want := farewellOwns(asked[0], asked[1]), id == director.JointChangeID; got != want {
				t.Errorf("%s %s turn of %s: farewellOwns = %v, want %v", form, asked[0], id, got, want)
			}
		}
	}
}

// The farewell's closing planner prompt, as planner.Prompt writes the sections the planner reads.
const farewellClosing = "## Tasks\n- T1 [done] Say goodbye after the greeting\n" +
	"## Unclaimed requirements\nNone.\n## Triggers\n- run:1: workflow node plan/S1/integrate passed: R2 green\n"

// The farewell plans once and closes once, after R2 is green, whatever the greeting Change's planner did.
func TestFarewellPlansOnceAndClosesOnR2(t *testing.T) {
	t.Parallel()
	f := newFarewell()
	raw, err := f.plan("## Tasks\nNone.\n")
	want, wantErr := workflow.FarewellPlanner()
	if err != nil || wantErr != nil || string(raw) != string(want) {
		t.Fatalf("first plan = %s, %v; want the farewell plan %s, %v", raw, err, want, wantErr)
	}
	if _, err = f.plan("## Tasks\n- T1 [open] Say goodbye after the greeting\n"); err == nil {
		t.Error("the farewell planned twice")
	}
	if _, err = f.plan(strings.ReplaceAll(farewellClosing, "R2 green", "R1 green")); err == nil {
		t.Error("the farewell closed on the greeting's R1")
	}
	raw, err = f.plan(farewellClosing)
	var closed struct {
		Status, Outcome string
		Tasks           []json.RawMessage
	}
	if err != nil || json.Unmarshal(raw, &closed) != nil || closed.Status != "done" || closed.Outcome != "complete" ||
		len(closed.Tasks) != 0 {
		t.Fatalf("closing = %s, %v; want a complete return with no tasks", raw, err)
	}
	if _, err = f.plan(farewellClosing); err == nil {
		t.Error("the farewell closed twice")
	}
}

// farewellLog is go test -v output of the farewell's capture.
func farewellLog(lines ...string) string {
	return strings.Join(lines, "\n") + "\n"
}

// The farewell's evidence judge holds a run only when TestFarewell passed and the run exited 0, and fails it only
// when TestFarewell was absent or failed on its own assertion. A build failure is no red witness.
func TestFarewellEvidenceJudgesOnlyTheFarewellsOwnResult(t *testing.T) {
	t.Parallel()
	red := farewellLog("=== RUN   TestFarewell",
		`    farewell_test.go:7: farewell() = "hello", want "hello, goodbye"`,
		"--- FAIL: TestFarewell (0.00s)", "FAIL", "exit status 1", "FAIL\tjourney.local/greeting\t0.002s")
	green := farewellLog("=== RUN   TestFarewell", "--- PASS: TestFarewell (0.00s)", "PASS",
		"ok  \tjourney.local/greeting\t0.002s")
	built := farewellLog("# journey.local/greeting [journey.local/greeting.test]",
		"./farewell_test.go:6:12: undefined: farewell", "FAIL\tjourney.local/greeting [build failed]")
	greeting := farewellLog("=== RUN   TestGreeting", "--- PASS: TestGreeting (0.00s)", "PASS")
	exited := func(code string) string { return "Command: [...]\nExit: " + code + "\nTimed out: false\n" }
	for _, tc := range []struct {
		name, prompt, log, result string
		findings                  int
	}{
		{"red on its own assertion", exited("1"), red, "fails", 1},
		{"no matching test", exited("0"), farewellLog("testing: warning: no tests to run", "PASS", "ok  \tjourney.local/greeting\t0.001s [no tests to run]"), "fails", 1},
		{"green", exited("0"), green, "holds", 0},
		{"build failure", exited("1"), built, "", 0},
		{"the greeting's test", exited("0"), greeting, "", 0},
		{"passed but exited 1", exited("1"), green, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw, err := farewellEvidence(tc.prompt, tc.log)
			if tc.result == "" {
				if err == nil {
					t.Errorf("farewellEvidence judged %s", raw)
				}
				return
			}
			var verdict struct {
				Status   string
				Findings []json.RawMessage
				Results  []struct{ Result string }
			}
			if err != nil || json.Unmarshal(raw, &verdict) != nil {
				t.Fatalf("farewellEvidence = %s, %v", raw, err)
			}
			results := make([]string, 0, len(verdict.Results))
			for _, r := range verdict.Results {
				results = append(results, r.Result)
			}
			if verdict.Status != "done" || !slices.Equal(results, []string{tc.result}) ||
				len(verdict.Findings) != tc.findings {
				t.Errorf("verdict = %s, want done, %s with %d findings", raw, tc.result, tc.findings)
			}
		})
	}
}
