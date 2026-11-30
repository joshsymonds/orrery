package enginehost

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// The invented epics, step and captures of the shared capture test.
const (
	sharedJudgeAlpha  = "shared-alpha"
	sharedJudgeBeta   = "shared-beta"
	sharedJudgeStep   = "shared-gatherer"
	sharedJudgeShared = "shared-capture"
	sharedJudgeSolo   = "solo-capture"
)

// sharedJudgeTestOutput is the go test -json output the shared capture keeps. Alpha's first brief's test passes, its second's
// fails, and beta's brief's test passes, so the capture exits 1 for the failing test alone.
const sharedJudgeTestOutput = `{"Action":"run","Package":"example.test/shared","Test":"TestAlphaFirst"}
{"Action":"pass","Package":"example.test/shared","Test":"TestAlphaFirst","Elapsed":0.01}
{"Action":"run","Package":"example.test/shared","Test":"TestAlphaSecond"}
{"Action":"fail","Package":"example.test/shared","Test":"TestAlphaSecond","Elapsed":0.01}
{"Action":"run","Package":"example.test/shared","Test":"TestBetaFirst"}
{"Action":"pass","Package":"example.test/shared","Test":"TestBetaFirst","Elapsed":0.01}
{"Action":"fail","Package":"example.test/shared","Elapsed":0.02}
`

// sharedJudgeCreated returns the time every stored step of the shared capture test is filed at. The runner reads the same time
// from its clock, so the test waits on no clock of its own.
func sharedJudgeCreated() time.Time {
	return time.Unix(1700000000, 0)
}

// sharedJudgeAfter is the After of the runner under test. No judge of the shared capture test pauses, so no wait on it starts,
// and one that did would fail the test rather than wait on the wall clock.
func sharedJudgeAfter(t *testing.T) func(time.Duration) <-chan time.Time {
	t.Helper()
	return func(time.Duration) <-chan time.Time {
		t.Error("the evidence runner waited on its clock, though no judge is paused")
		return make(chan time.Time)
	}
}

// sharedJudgeArgv is the command of the shared capture: it prints the kept output and exits 1, as a failing suite does.
func sharedJudgeArgv() []string {
	return []string{"/bin/sh", "-c", "cat marker; exit 1"}
}

// sharedJudgeItem returns the evidence item of a green brief of the shared capture test, whose command is argv and whose
// conclusion is conclusion. Each brief has its own conclusion, so no brief takes another's verdict (see reusedVerdict).
func sharedJudgeItem(conclusion string, argv []string) evidence.Item {
	return evidence.Item{Capture: argv, Limit: 60, Conclusion: conclusion, Judge: "reviewer"}
}

// sharedJudgeLines returns the lines a judge prompt of a capture that answers other briefs too holds, whatever the other briefs.
func sharedJudgeLines() []string {
	return []string{judgeSharedHeading, judgeSharedExitLine, judgeSharedTestsLine, judgeSharedExitConclusionLine}
}

// sharedJudgeSteps is the EvidenceSteps of the shared capture test. The judge of each evidence run ends with the row the test
// gives that run by id, so verdicts do not depend on the order the judges start in. Each start is recorded.
type sharedJudgeSteps struct {
	mu     sync.Mutex
	judges map[string]store.StepRow
	ended  map[string]store.StepRow
	starts []StepStart
}

// Start records start, and ends the judge of the run it judges with the row the test gave that run. A run the test gave no
// judge refuses its start, so that run records no judge.
func (f *sharedJudgeSteps) Start(_ context.Context, start StepStart) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, start)
	row, ok := f.judges[strings.TrimPrefix(start.Task, "evidence-")]
	if !ok {
		return "", fmt.Errorf("shared judge test: no judge for %s", start.Task)
	}
	row.ID = start.ID
	f.ended[start.ID] = row
	return start.ID, nil
}

// Subscribe returns a subscription offered the row of the judge with the id it names, when that judge has ended.
func (f *sharedJudgeSteps) Subscribe(_ context.Context, ids []string) (*StepSubscription, error) {
	sub := NewStepSubscription(ids)
	f.mu.Lock()
	row, ended := f.ended[ids[0]]
	f.mu.Unlock()
	if ended {
		sub.Offer(row)
	}
	return sub, nil
}

// startsOf returns the judge starts of the evidence run with id, in order.
func (f *sharedJudgeSteps) startsOf(id string) []StepStart {
	f.mu.Lock()
	defer f.mu.Unlock()
	var starts []StepStart
	for _, start := range f.starts {
		if start.Task == "evidence-"+id {
			starts = append(starts, start)
		}
	}
	return starts
}

// sharedJudgeNew returns an Evidence over st and steps, with the fake clock and the After sharedJudgeAfter gives. Close runs when
// the test ends.
func sharedJudgeNew(t *testing.T, st *store.Store, steps EvidenceSteps) *Evidence {
	t.Helper()
	ev := NewEvidence(EvidenceConfig{
		Store:    st,
		Steps:    steps,
		StateDir: t.TempDir(),
		Now:      sharedJudgeCreated,
		After:    sharedJudgeAfter(t),
		Briefs:   st,
	})
	t.Cleanup(ev.Close)
	return ev
}

// sharedJudgeAddBrief stores brief id as a waiting captured green run of item of epic, at base, with spec.
func sharedJudgeAddBrief(t *testing.T, st *store.Store, epic, id, item, base string, spec evidence.Item) {
	t.Helper()
	if err := st.AddEvidenceRun(t.Context(), store.EvidenceRun{
		ID: id, Epic: epic, Item: item, Revision: base, Phase: evidence.PhaseGreen,
		Source: evidence.SourceCaptured, State: store.RunWaiting, Spec: spec, Created: sharedJudgeCreated(),
	}); err != nil {
		t.Fatalf("AddEvidenceRun %s: %v", id, err)
	}
}

// sharedJudgeCapture stores capture id of epic, asked for by sharedJudgeStep at base for briefs, and ends it with exit and the
// log hash, as its end records them. It returns the capture as stored.
func sharedJudgeCapture(
	t *testing.T, st *store.Store, repo, base, id, epic string, briefs, argv []string, exit int, logHash string,
) store.Capture {
	t.Helper()
	if err := st.AddCapture(t.Context(), store.Capture{
		ID: id, Epic: epic, Repository: repo, Step: sharedJudgeStep, Role: captureRoleGatherer, Runner: localRunnerName,
		Commit: base, Argv: argv, Briefs: briefs, Limit: 60, Created: sharedJudgeCreated(),
	}); err != nil {
		t.Fatalf("AddCapture %s: %v", id, err)
	}
	if err := st.RecordCaptureEnd(t.Context(), id, store.EvidenceCapture{
		Exit: exit, LogHash: logHash, LogBytes: int64(len(sharedJudgeTestOutput)), At: sharedJudgeCreated(),
	}); err != nil {
		t.Fatalf("RecordCaptureEnd %s: %v", id, err)
	}
	capture, err := st.Capture(t.Context(), id)
	if err != nil {
		t.Fatalf("Capture %s: %v", id, err)
	}
	return capture
}

// TestSharedCaptureJudgedPerBrief stores one capture that answers two green briefs of epic alpha and one green brief of epic
// beta, all at one commit. Its output is go test -json output in which alpha's first brief's test passes and its second's
// fails, and it exits 1. Once it is settled, each brief starts its own judge, and the verdict each judge gives is that brief's:
// the first passes and the second does not. Each judge's prompt names the other two briefs' epics and items. A capture that
// answers one brief, settled too, gives its judge a prompt that names none of them.
func TestSharedCaptureJudgedPerBrief(t *testing.T) {
	t.Parallel()
	repo, base := captureTestRepo(t)
	st := epicTestStore(t)
	evidenceAttachAddEpic(t, st, sharedJudgeAlpha, repo, base)
	evidenceAttachAddEpic(t, st, sharedJudgeBeta, repo, base)
	argv := sharedJudgeArgv()
	briefs := []struct {
		id, epic, item string
		spec           evidence.Item
	}{
		{"alpha-first", sharedJudgeAlpha, "R1", sharedJudgeItem("the first alpha brief's test passes", argv)},
		{"alpha-second", sharedJudgeAlpha, "R2", sharedJudgeItem("the second alpha brief's test passes", argv)},
		{"beta-first", sharedJudgeBeta, "R1", sharedJudgeItem("the beta brief's test passes", argv)},
	}
	steps := &sharedJudgeSteps{
		judges: map[string]store.StepRow{
			"alpha-first":  evidenceRunHolds().end,
			"alpha-second": evidenceRunFails().end,
			"beta-first":   evidenceRunHolds().end,
			"alpha-solo":   evidenceRunHolds().end,
		},
		ended: map[string]store.StepRow{},
	}
	ev := sharedJudgeNew(t, st, steps)
	ids := make([]string, 0, len(briefs))
	for _, b := range briefs {
		sharedJudgeAddBrief(t, st, b.epic, b.id, b.item, base, b.spec)
		ids = append(ids, b.id)
	}
	hash := evidenceLogsBlob(t, ev, sharedJudgeTestOutput, ".log")
	shared := sharedJudgeCapture(t, st, repo, base, sharedJudgeShared, sharedJudgeAlpha, ids, argv, 1, hash)
	if err := ev.Settle(t.Context(), shared); err != nil {
		t.Fatalf("Settle %s: %v", shared.ID, err)
	}

	// Each other brief of the capture, named by its epic and item, which the judge of each brief is told of.
	others := map[string][]string{
		"alpha-first":  {"- epic shared-alpha, item R2", "- epic shared-beta, item R1"},
		"alpha-second": {"- epic shared-alpha, item R1", "- epic shared-beta, item R1"},
		"beta-first":   {"- epic shared-alpha, item R1", "- epic shared-alpha, item R2"},
	}
	want := []struct {
		id, verdict string
		passed      bool
	}{
		{"alpha-first", evidence.VerdictHolds, true},
		{"alpha-second", evidence.VerdictFails, false},
		{"beta-first", evidence.VerdictHolds, true},
	}
	for _, w := range want {
		run := evidenceRunSettled(t, engineOf(ev), st, w.id)
		if run.Capture != shared.ID || run.Exit != 1 || run.Verdict != w.verdict ||
			run.Passed != w.passed || run.Judges != 1 {
			t.Fatalf(
				"run %s = capture %q exit %d verdict %q passed %t judges %d, want capture %q, %q, passed %t, one judge",
				w.id, run.Capture, run.Exit, run.Verdict, run.Passed, run.Judges, shared.ID, w.verdict, w.passed,
			)
		}
		starts := steps.startsOf(w.id)
		if len(starts) != 1 {
			t.Fatalf("%d judge steps started for %s, want one", len(starts), w.id)
		}
		lines := strings.Split(starts[0].Prompt, "\n")
		for _, line := range append(sharedJudgeLines(), others[w.id]...) {
			if !slices.Contains(lines, line) {
				t.Errorf("judge prompt of %s lacks the line %q:\n%s", w.id, line, starts[0].Prompt)
			}
		}
	}

	solo := sharedJudgeSoloCapture(t, st, ev, repo, base, hash)
	run := evidenceRunSettled(t, engineOf(ev), st, "alpha-solo")
	if run.Capture != solo || run.Verdict != evidence.VerdictHolds || run.Judges != 1 {
		t.Fatalf("run alpha-solo = capture %q verdict %q judges %d, want capture %q, holds, one judge",
			run.Capture, run.Verdict, run.Judges, solo)
	}
	starts := steps.startsOf("alpha-solo")
	if len(starts) != 1 {
		t.Fatalf("%d judge steps started for alpha-solo, want one", len(starts))
	}
	prompt := starts[0].Prompt
	for _, line := range sharedJudgeLines() {
		if strings.Contains(prompt, line) {
			t.Errorf("the judge prompt of a single-brief capture names %q:\n%s", line, prompt)
		}
	}
	if strings.Contains(prompt, "- epic ") {
		t.Errorf("the judge prompt of a single-brief capture names another brief:\n%s", prompt)
	}
}

// sharedJudgeSoloCapture stores a capture of epic alpha that answers only its brief alpha-solo, exits 0, and is settled. It
// returns the capture's id.
func sharedJudgeSoloCapture(t *testing.T, st *store.Store, ev *Evidence, repo, base, hash string) string {
	t.Helper()
	argv := evidenceAttachCat()
	sharedJudgeAddBrief(t, st, sharedJudgeAlpha, "alpha-solo", "R3", base,
		sharedJudgeItem("the solo alpha brief's marker says head", argv))
	solo := sharedJudgeCapture(
		t, st, repo, base, sharedJudgeSolo, sharedJudgeAlpha, []string{"alpha-solo"}, argv, 0, hash,
	)
	if err := ev.Settle(t.Context(), solo); err != nil {
		t.Fatalf("Settle %s: %v", solo.ID, err)
	}
	return solo.ID
}
