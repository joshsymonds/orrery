package interpret

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestTriageReadoptedStepKeepsItsReturnCheck: a triage step re-adopted after a restart gets the return check its start
// gave it, kinds.TriageFailures against the check it triages, its key lines included: it passes the quote and the
// citation the start's check passes, and refuses what that check refuses. A triage row whose check is not stored is
// an error, so it is not re-adopted.
func TestTriageReadoptedStepKeepsItsReturnCheck(t *testing.T) {
	t.Parallel()
	w, candidate, gate := longGateWorld(t)
	start := w.triageAt(candidate)
	row, err := w.s.Step(t.Context(), start.ID)
	if err != nil {
		t.Fatalf("Step %s: %v", start.ID, err)
	}
	readopt := ReadoptCheck(w.s, hostexec.LocalHosts())
	check, err := readopt(t.Context(), row)
	if err != nil || check == nil {
		t.Fatalf("ReadoptCheck of the triage row = %v, %v; want the triage's return check", check != nil, err)
	}
	for _, tc := range []struct {
		name     string
		ret      json.RawMessage
		failures int
	}{
		{"the load line", triageReturn(t, kinds.TriageEnvironment, loadLine, ""), 0},
		{"the failing test", triageReturn(t, kinds.TriageChange, "", longFailingTest), 0},
		{"a paraphrase", triageReturn(t, kinds.TriageEnvironment, "the load was high", ""), 1},
		{"an unknown verdict", json.RawMessage(`{"verdict":"maybe"}`), 1},
	} {
		got, want := check(t.Context(), tc.ret), start.ReturnCheck(t.Context(), tc.ret)
		if !slices.Equal(got, want) || len(got) != tc.failures {
			t.Errorf("re-adopted check of %s = %q, want %d failures as the start's check gives: %q", tc.name, got,
				tc.failures, want)
		}
	}

	earlier := row
	earlier.Schema = legacySchemaFixture(t, "triage")
	if earlier.Schema != unscopedTriageSchema {
		t.Fatal("unscoped triage schema differs from the stored offer")
	}
	restored, err := readopt(t.Context(), earlier)
	if err != nil || restored == nil {
		t.Fatalf("restore previous triage: %v", err)
	}
	partial := triageReturn(t, kinds.TriageEnvironment, "nproc 32", "")
	if len(restored(t.Context(), partial)) != 0 || len(check(t.Context(), partial)) == 0 {
		t.Error("expected only the original offer to accept a partial line")
	}
	failed, err := w.s.NodeCheck(t.Context(), gate)
	if err != nil {
		t.Fatal(err)
	}
	earlier.End, earlier.Status, earlier.Result = "done", "done", string(partial)
	if got := kinds.JudgeTriage(failed, earlier); got.Verdict != kinds.TriageEnvironment || got.Evidence != "nproc 32" {
		t.Errorf("lost stored environment verdict: %+v", got)
	}
	moved := row
	moved.Revision = "different"
	if _, err := readopt(t.Context(), moved); err == nil {
		t.Error("restored triage for another revision")
	}
	row.ID = "0123456789abcdef0123456789abcdef"
	if other, otherErr := readopt(t.Context(), row); other != nil || otherErr == nil {
		t.Errorf("ReadoptCheck of a triage row that triages no stored check = %v, %v; want an error", other != nil,
			otherErr)
	}
}

// TestTriageReadoptedRoundStepKeepsItsReturnCheck: the triage of a Done gate a task integrator round ran at its merged
// commit, under the round's own ids, is re-adopted with its return check too.
func TestTriageReadoptedRoundStepKeepsItsReturnCheck(t *testing.T) {
	t.Parallel()
	w := newRoundWorld(t)
	head := w.mergeRound(w.roundStart(1), "both\n")
	endTaskStep(t, w.s, w.roundID(1), "done", "done", taskReturn(verdictMerged, head, ""))
	w.pass()
	w.endGateAt(head, 1, "lint: unused import\n")
	w.pass()
	start := w.triageAt(head)
	row, err := w.s.Step(t.Context(), start.ID)
	if err != nil {
		t.Fatalf("Step %s: %v", start.ID, err)
	}
	check, err := ReadoptCheck(w.s, hostexec.LocalHosts())(t.Context(), row)
	if err != nil || check == nil {
		t.Fatalf("ReadoptCheck of the round's triage row = %v, %v; want the triage's return check", check != nil, err)
	}
	cited := triageReturn(t, kinds.TriageChange, "", "lint: unused import")
	invented := triageReturn(t, kinds.TriageChange, "", "lint: unused variable")
	if got := check(t.Context(), cited); len(got) != 0 {
		t.Errorf("re-adopted check of the gate's line = %q, want it to pass", got)
	}
	if got := check(t.Context(), invented); len(got) != 1 {
		t.Errorf("re-adopted check of a line the gate did not print = %q, want one failure", got)
	}
}

func TestTriageScopedAnswers(t *testing.T) {
	t.Parallel()
	check := store.NodeCheck{Stderr: loadedStderr}
	for _, raw := range []string{
		`{"status":"done","verdict":"change","item":1,"reason":"fix"}`,
		`{"status":"done","verdict":"change","evidence":"outside verdict","reason":"fix"}`,
		`{"status":"done","verdict":"change","reason":" "}`,
		`{"status":"done","verdict":"environment","evidence":"` + loadLine + `","citation":"unread","reason":"load"}`,
		`{"status":"done","verdict":"environment","evidence":"` + loadLine + `","item":-1,"reason":"load"}`,
		`{"status":"done","verdict":"flake","evidence":"` + loadLine + `","item":1,"identity":{},"reason":"timing"}`,
		`{"status":"done","verdict":"flake","evidence":"` + loadLine + `","identity":{"package":"unseen","kind":"other","description":"unknown"},"reason":"timing"}`,
	} {
		if got := kinds.ScopedTriageFailures(check, []byte(raw)); len(got) == 0 {
			t.Errorf("accepted %s", raw)
		}
	}
}
