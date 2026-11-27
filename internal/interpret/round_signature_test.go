package interpret

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestTaskRoundSignaturesComeFromHowTheRoundEnded: recording a round through the runner gives it the signature of how
// it ended, with none of its free text: a step that ended stopped gives `end stopped`, a return that does not decode,
// a clash with no explanation and a verdict that is neither merged nor clash each give theirs, and a merged commit the
// engine refuses gives `commit refused:` and the names of the refused checks.
func TestTaskRoundSignaturesComeFromHowTheRoundEnded(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		end    func(w roundWorld)
		wanted string
	}{
		{name: "a stopped step", wanted: "end stopped", end: func(w roundWorld) {
			endTaskStep(w.t, w.s, w.roundID(1), "stopped", "", nil)
		}},
		{name: "a return that does not decode", wanted: kinds.RoundUndecodable, end: func(w roundWorld) {
			if err := w.s.ApplyEngine(w.t.Context(), []store.EngineOp{
				store.StepReturn{ID: w.roundID(1), Result: "not json"},
				store.StepEnd{ID: w.roundID(1), End: "done", Status: "done"},
			}, runClock()); err != nil {
				w.t.Fatalf("end step: %v", err)
			}
		}},
		{name: "a clash with no explanation", wanted: kinds.RoundClashRefused, end: func(w roundWorld) {
			endTaskStep(w.t, w.s, w.roundID(1), "done", "done", taskReturn(verdictClash, "", ""))
		}},
		{name: "a verdict neither merged nor clash", wanted: kinds.RoundBadVerdict, end: func(w roundWorld) {
			endTaskStep(w.t, w.s, w.roundID(1), "done", "done", taskReturn("maybe", "", "unsure"))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newRoundWorld(t)
			w.roundStart(1)
			tc.end(w)
			w.pass()
			if got := w.roundRecord(1); got.Verdict != kinds.RoundEnded || got.Signature != tc.wanted {
				t.Errorf("round 1 = %+v, want ended with the signature %q", got, tc.wanted)
			}
		})
	}
}

// TestTaskRoundCommitRefusedSignatureNamesItsChecks: a merged return whose commit has the task before the candidate is
// refused, and its round's signature is `commit refused:` and the refused check's name, parents, with no commit id in it.
func TestTaskRoundCommitRefusedSignatureNamesItsChecks(t *testing.T) {
	t.Parallel()
	w := newRoundWorld(t)
	start := w.roundStart(1)
	candidate := w.candidate(integrateBatch)
	nodeWrite(t, start.Workspace, "b.go", "both\n")
	nodeGit(t, start.Workspace, "add", "b.go")
	tree := nodeGit(t, start.Workspace, "write-tree")
	reversed := nodeGit(t, start.Workspace, "commit-tree", tree, "-p", w.second, "-p", candidate, "-m", "reversed")
	endTaskStep(t, w.s, w.roundID(1), "done", "done", taskReturn(verdictMerged, reversed, ""))
	w.pass()
	got := w.roundRecord(1)
	if !strings.HasPrefix(got.Signature, kinds.RoundCommitRefused+" ") || !strings.Contains(got.Signature, "parents") ||
		strings.Contains(got.Signature, reversed) {
		t.Errorf("round 1 signature = %q, want %q and the refused checks' names, with no commit id",
			got.Signature, kinds.RoundCommitRefused)
	}
}

// TestTaskRoundNotStartedSignature: a runner with no state directory cannot make a round's worktree, so the round is
// recorded ended with the signature kinds.RoundNotStarted, and the next round, which cannot start either, repeats it,
// which ends the rounds.
func TestTaskRoundNotStartedSignature(t *testing.T) {
	t.Parallel()
	w := newIntegrateWorld(t)
	w.mergeIdentity()
	w.runner.getenv = integratorRoles(t)
	first := w.commit(w.base, "b.go", "one\n")
	second := w.commit(w.base, "b.go", "two\n")
	w.pass()
	w.planTurn()
	w.accept(1, w.base, first)
	w.accept(2, w.base, second)
	w.pass()
	rw := roundWorld{integrateWorld: w, second: second}
	for round := int64(1); round <= 2; round++ {
		got := rw.roundRecord(round)
		if got.Verdict != kinds.RoundEnded || got.Signature != kinds.RoundNotStarted ||
			!strings.Contains(got.Explanation, "did not start") {
			t.Errorf("round %d = %+v, want ended not started", round, got)
		}
	}
	flow, err := w.s.EpicFlow(t.Context(), runEpic)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	for _, record := range flow.Rounds {
		if record.Round > 2 {
			t.Errorf("round %d recorded, want the rounds ended on round 2's repeat", record.Round)
		}
	}
}
