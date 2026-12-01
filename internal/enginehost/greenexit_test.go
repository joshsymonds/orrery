package enginehost

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// greenExitNow returns the time the green exit tests' runner reads from its clock. It reads no wall clock.
func greenExitNow() time.Time {
	return time.Unix(1700000000, 0)
}

// greenExitNew returns an Evidence over st and steps that reads greenExitNow as its clock. Its After fails the test
// when it is waited on: no judge of these tests pauses, so a wait on it would be a wait on the wall clock. Close runs
// when the test ends.
func greenExitNew(t *testing.T, st *store.Store, steps EvidenceSteps) *Evidence {
	t.Helper()
	ev := NewEvidence(EvidenceConfig{
		Store:    st,
		Steps:    steps,
		StateDir: t.TempDir(),
		Now:      greenExitNow,
		After: func(time.Duration) <-chan time.Time {
			t.Error("the evidence runner waited on its clock, though no judge is paused")
			return make(chan time.Time)
		},
		Briefs: st,
	})
	t.Cleanup(ev.Close)
	return ev
}

// TestGreenJudgedWithExitPromptNamesTheExitMeaning builds the judge prompt of a captured green run that exited 2
// without timing out. The exit line is followed by the timeout line, and the timeout line by the line that says what
// the exit means.
func TestGreenJudgedWithExitPromptNamesTheExitMeaning(t *testing.T) {
	t.Parallel()
	run := judgeTestRun()
	run.Exit, run.TimedOut = 2, false
	prompt, err := judgePrompt(run, evidenceBlobs{dir: judgeTestBlobDir})
	if err != nil {
		t.Fatalf("judgePrompt: %v", err)
	}
	lines := strings.Split(prompt, "\n")
	timedOut := slices.Index(lines, "Timed out: false")
	if timedOut < 1 || timedOut+1 >= len(lines) || lines[timedOut-1] != "Exit: 2" ||
		lines[timedOut+1] != judgeExitMeaningLine {
		t.Errorf("prompt does not give Exit: 2, the timeout line, then the exit meaning line:\n%s", prompt)
	}
}

// TestGreenJudgedWithExitPromptOmitsExitMeaningForSupplied builds the judge prompt of a supplied run, which has no
// capture and exited 2. The prompt keeps its exit line and names no exit meaning.
func TestGreenJudgedWithExitPromptOmitsExitMeaningForSupplied(t *testing.T) {
	t.Parallel()
	run := judgeTestRun()
	run.Spec = evidence.Item{
		Supplied:   []string{"out/store.json"},
		Conclusion: "the build passes",
		Judge:      "reviewer",
	}
	run.Source = evidence.SourceSupplied
	run.Exit = 2
	prompt, err := judgePrompt(run, evidenceBlobs{dir: judgeTestBlobDir})
	if err != nil {
		t.Fatalf("judgePrompt: %v", err)
	}
	if !slices.Contains(strings.Split(prompt, "\n"), "Exit: 2") {
		t.Errorf("supplied run's prompt lacks its exit line:\n%s", prompt)
	}
	if strings.Contains(prompt, judgeExitMeaningLine) {
		t.Errorf("supplied run's prompt names the exit meaning, though it has no capture:\n%s", prompt)
	}
}

// TestGreenJudgedWithExitUnjudgedVerdictGivesNone gives a captured green run that exited 2 and has no earlier run of
// its item to match. No verdict is reused, so the run goes to its judge.
func TestGreenJudgedWithExitUnjudgedVerdictGivesNone(t *testing.T) {
	t.Parallel()
	repo, head := evidenceRunRepo(t, "exit 2\n")
	st := epicTestStore(t)
	evidenceRunSeed(t, st, repo, evidenceRunItem(), evidenceRunItem())
	ev := greenExitNew(t, st, &evidenceRunSteps{})
	run := store.EvidenceRun{
		ID: "exited-green", Epic: evidenceRunEpic, Item: "R1", Revision: head, Phase: evidence.PhaseGreen,
		Source: evidence.SourceCaptured, Spec: evidenceRunItem(), Exit: 2,
	}

	verdict, reason, ok := ev.unjudgedVerdict(t.Context(), repo, run)
	if ok || verdict != "" || reason != "" {
		t.Fatalf("unjudgedVerdict = %q %q %t, want no verdict, so a judge rules", verdict, reason, ok)
	}
}

// TestGreenJudgedWithExitJudgeDecidesThePass runs a green item whose capture exits 2, and whose judge holds or fails.
// The judge starts, and its verdict is the one recorded, which passes only when it holds.
func TestGreenJudgedWithExitJudgeDecidesThePass(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		judge       evidenceRunJudge
		wantVerdict string
		wantPassed  bool
	}{
		{name: "judge holds", judge: evidenceRunHolds(), wantVerdict: evidence.VerdictHolds, wantPassed: true},
		{name: "judge fails", judge: evidenceRunFails(), wantVerdict: evidence.VerdictFails, wantPassed: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo, head := evidenceRunRepo(t, "exit 2\n")
			st := epicTestStore(t)
			evidenceRunSeed(t, st, repo, evidenceRunItem(), evidenceRunItem())
			steps := &evidenceRunSteps{judges: []evidenceRunJudge{tc.judge}}
			ev := greenExitNew(t, st, steps)

			_, got := evidenceRunOnce(t, ev, st, head, evidence.PhaseGreen)
			if got.Exit != 2 || got.Verdict != tc.wantVerdict || got.Passed != tc.wantPassed || got.Judges != 1 {
				t.Fatalf("run = exit %d verdict %q passed %t judges %d, want exit 2, %q, passed %t, one judge",
					got.Exit, got.Verdict, got.Passed, got.Judges, tc.wantVerdict, tc.wantPassed)
			}
			if n := steps.startCount(); n != 1 {
				t.Fatalf("%d judge steps started, want one", n)
			}
		})
	}
}
