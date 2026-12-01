package build

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// testOutput returns the output of a run in which test failed, with timing in its timings and addresses.
func testOutput(test, timing string) string {
	return strings.Join([]string{
		"=== RUN   " + test,
		"    --- FAIL: " + test + " (" + timing + "s)",
		"        x_test.go:12: got 3, want 4 at 0x" + timing,
		"FAIL\tgithub.com/x/pkg\t" + timing + "s",
	}, "\n")
}

// failedStep returns a step whose one check, named check, failed in its one round with stdout as its output, and
// whose id, reason and wording are the given ones.
func failedStep(id, check, stdout, reason string) store.StepRow {
	return store.StepRow{
		ID:     id,
		End:    endChecksFailed,
		Reason: reason,
		Checks: []store.StepCheck{{Round: 1, Name: check, OK: false, Stdout: stdout}},
	}
}

// evidenceRun returns a run of an item that runs the capture go test ./..., was judged on capture session capture-1 and
// exited with exit.
func evidenceRun(exit int) store.EvidenceRun {
	return store.EvidenceRun{
		Verdict: "fails",
		Capture: "capture-1",
		Exit:    exit,
		Spec:    evidence.Item{Capture: []string{"go", "test", "./..."}},
	}
}

// rungsOf returns the rung numbers of tries, in order.
func rungsOf(tries []store.TaskRung) []int64 {
	rungs := make([]int64, 0, len(tries))
	for _, try := range tries {
		rungs = append(rungs, try.Rung)
	}
	return rungs
}

func TestFailureSignatureIgnoresNoisyText(t *testing.T) {
	t.Parallel()
	first := failedStep("step-1", "test", testOutput("TestParse", "0.03"), "the model wanted more")
	again := failedStep("step-9", "test", testOutput("TestParse", "7.41"), "the model wrote something else")
	if a, b := signatureOf(checkFacts(first)), signatureOf(checkFacts(again)); a != b {
		t.Errorf("check signatures %q and %q differ, want them equal", a, b)
	}
	firstRun := evidenceRun(1)
	firstRun.JudgeReason = "the judge's first wording"
	againRun := evidenceRun(1)
	againRun.JudgeReason = "the judge's second wording"
	againRun.Capture = "capture-2"
	greenFirst := signatureOf(greenFacts(firstRun, testOutput("TestParse", "0.03")))
	greenAgain := signatureOf(greenFacts(againRun, testOutput("TestParse", "7.41")))
	if greenFirst != greenAgain {
		t.Errorf("green signatures %q and %q differ, want them equal", greenFirst, greenAgain)
	}
}

func TestFailureSignatureDiffersForAnotherTestGateOrExit(t *testing.T) {
	t.Parallel()
	log := testOutput("TestA", "1")
	otherCapture := evidenceRun(1)
	otherCapture.Spec.Capture = []string{"make", "check"}
	pairs := []struct {
		name          string
		first, second failureFacts
	}{
		{
			"another failing test",
			checkFacts(failedStep("s", "test", testOutput("TestA", "1"), "")),
			checkFacts(failedStep("s", "test", testOutput("TestB", "1"), "")),
		},
		{
			"another gate",
			checkFacts(failedStep("s", "test", log, "")),
			checkFacts(failedStep("s", "lint", log, "")),
		},
		{
			"another finding gate",
			findingFacts("security"),
			findingFacts("tests"),
		},
		{
			"another exit",
			greenFacts(evidenceRun(1), log),
			greenFacts(evidenceRun(2), log),
		},
		{
			"another failing test in the capture",
			greenFacts(evidenceRun(1), log),
			greenFacts(evidenceRun(1), testOutput("TestB", "1")),
		},
		{
			"another capture of the evidence item",
			greenFacts(evidenceRun(1), log),
			greenFacts(otherCapture, log),
		},
	}
	for _, pair := range pairs {
		t.Run(pair.name, func(t *testing.T) {
			t.Parallel()
			if a, b := signatureOf(pair.first), signatureOf(pair.second); a == b {
				t.Errorf("signatures both %q, want them apart", a)
			}
		})
	}
}

func TestFailureSignatureRepeatMatchesOnlyTheSameTree(t *testing.T) {
	t.Parallel()
	tries := []store.TaskRung{
		{Rung: 1, Outcome: store.RungFailed, Tree: "tree-a", Signature: "sig"},
		{Rung: 2, Outcome: store.RungFailed, Tree: "tree-b", Signature: "sig"},
		{Rung: 3, Outcome: store.RungAccepted, Tree: "tree-a", Signature: "sig"},
		{Rung: 4, Outcome: store.RungFailed, Tree: "tree-a", Signature: "sig"},
		{Rung: 5, Outcome: store.RungFailed, Tree: "", Signature: "sig"},
	}
	cases := []struct {
		name, tree, signature string
		want                  []int64
	}{
		{"the same tree", "tree-a", "sig", []int64{1, 4}},
		{"another tree", "tree-c", "sig", nil},
		{"another signature", "tree-a", "other", nil},
		{"an empty tree", "", "sig", nil},
		{"an empty signature", "tree-a", "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := rungsOf(repeatedTries(tries, tc.tree, tc.signature)); !slices.Equal(got, tc.want) {
				t.Errorf("repeatedTries rungs = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFailureSignatureABASequenceMatchesTheFirstA(t *testing.T) {
	t.Parallel()
	a := signatureOf(checkFacts(failedStep("s1", "test", testOutput("TestA", "1"), "")))
	b := signatureOf(checkFacts(failedStep("s2", "test", testOutput("TestB", "1"), "")))
	tries := []store.TaskRung{
		{Rung: 1, Outcome: store.RungFailed, Tree: "tree-1", Signature: a},
		{Rung: 2, Outcome: store.RungFailed, Tree: "tree-1", Signature: b},
	}
	if got := rungsOf(repeatedTries(tries, "tree-1", a)); !slices.Equal(got, []int64{1}) {
		t.Errorf("the third try A repeats rungs %v, want the first A, rung 1", got)
	}
	if got := rungsOf(repeatedTries(tries, "tree-1", b)); !slices.Equal(got, []int64{2}) {
		t.Errorf("a try B repeats rungs %v, want rung 2", got)
	}
}
