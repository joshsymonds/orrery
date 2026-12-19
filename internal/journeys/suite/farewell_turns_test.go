package suite

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFarewellOwnsOnlyTheFarewellChangesTurns(t *testing.T) {
	t.Parallel()
	for _, id := range []string{director.ChangeID, director.JointChangeID} {
		planned, err := planner.Prompt(store.ChangeRow{ID: id}, 1, nil, nil, nil, planner.Held{}, store.ParkHistory{})
		if err != nil {
			t.Fatal(err)
		}
		review := ordinaryTestPrompt(t, ordinaryTestBrief, "accepted-claim", "greeting-test")
		for role, prompt := range map[string]string{
			"planner":     planned,
			"implementer": "You implement task T1 of epic " + id + " (Greeting) in this worktree, whose task base is " + jointFirstRevision + ".",
			"verifier":    strings.ReplaceAll(review, `"c"`, `"`+id+`"`),
		} {
			if got, want := farewellOwns(role, prompt), id == director.JointChangeID; got != want {
				t.Errorf("%s of %s: farewellOwns = %v, want %v", role, id, got, want)
			}
		}
	}
}

const farewellRed = "=== RUN   TestFarewell\n" +
	"    farewell_test.go:7: farewell() = \"hello\", want \"hello, goodbye\"\n" +
	"--- FAIL: TestFarewell (0.00s)\nFAIL\n"

func TestFarewellPlansOnceWithVerification(t *testing.T) {
	t.Parallel()
	f := newFarewell()
	raw, err := f.plan()
	want, wantErr := workflow.FarewellPlanner()
	if err != nil || wantErr != nil || string(raw) != string(want) {
		t.Fatalf("first plan = %s, %v, want %s, %v", raw, err, want, wantErr)
	}
	if _, err = f.plan(); err == nil {
		t.Error("planned twice")
	}
}

func TestFarewellStartsOnlyOnReleasedGreetingFailure(t *testing.T) {
	t.Parallel()
	brief := "You implement task T1 of epic " + director.JointChangeID + " (Greeting) in this worktree, whose task base is " + jointFirstRevision + ".\n" +
		"Capture: /usr/bin/env go test -overlay=farewell-overlay.json -count=1 -v -run '^TestFarewell$' . (limit 300s)\n" +
		"Baseline receipt 0123456789abcdef0123456789abcdef at " + jointFirstRevision + ": exit 1\nIts stdout ends:\n```\n" + farewellRed + "```\n"
	if !farewellBaseline(brief, jointFirstRevision) {
		t.Fatal("rejected the intended red witness")
	}
	for _, bad := range []string{
		strings.Replace(brief, "exit 1", "exit 0", 1),
		strings.Replace(brief, jointFirstRevision, jointOldRevision, 1),
		strings.ReplaceAll(brief, "TestFarewell", "TestGreeting"),
		strings.Replace(brief, "hello, goodbye", "bye", 1),
		strings.Replace(brief, farewellRed, "[build failed]", 1),
		strings.Replace(brief, farewellRed, "[no tests to run]", 1),
	} {
		if farewellBaseline(bad, jointFirstRevision) {
			t.Errorf("accepted incorrect baseline %q", bad)
		}
	}
}

func TestFarewellReviewNeedsTheNamedFailurePassAndReproduction(t *testing.T) {
	t.Parallel()
	text := "red receipt a at base: exit 1, ran\nstdout ends:\n" + farewellRed +
		"green receipt b at tip: exit 0, ran\nstdout ends:\n--- PASS: TestFarewell (0.00s)\n" +
		fmt.Sprintf(
			"Reproduction R2 at id with tests from tip on base base (overlay rev), exit 1, stdout %q, stderr %q\n",
			farewellRed,
			"",
		)
	if !farewellReceipts(text) {
		t.Fatal("rejected complete receipts")
	}
	for _, bad := range []string{
		strings.ReplaceAll(text, "TestFarewell", "TestGreeting"),
		strings.Replace(text, "exit 0", "exit 1", 1),
		strings.Replace(text, "PASS", "SKIP", 1),
		strings.Replace(text, "R2", "R1", 1),
		strings.Replace(text, farewellRed, "[no tests to run]", 1),
		strings.Replace(text, fmt.Sprintf("%q", farewellRed), `"[build failed]"`, 1),
		strings.Replace(text, "hello, goodbye", "bye", 1),
	} {
		if farewellReceipts(bad) {
			t.Errorf("accepted wrong evidence %q", bad)
		}
	}
}
