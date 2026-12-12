package enginehost

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// The gatherer the GathererDelivers tests end and the briefs it holds: a capture it started, gathererDeliversCapture,
// answers gathererDeliversServed, and nothing answers gathererDeliversUnserved.
const (
	gathererDeliversStep     = "gatherer-delivers-step"
	gathererDeliversServed   = "brief-served"
	gathererDeliversUnserved = "brief-unserved"
	gathererDeliversCapture  = "capture-served"
	gathererDeliversCommit   = "abc1234"
)

// gathererDeliversNote is the note of the gatherer's kept return, its last report.
const gathererDeliversNote = "started capture-served for brief-served"

// gathererDeliversStore returns a store that holds the epic gathererTestEpic with the two briefs waiting, then started
// gathererDeliversStep as its gatherer, which takes both, and gathererDeliversCapture by that step for the served brief,
// so the gatherer has made progress.
func gathererDeliversStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := t.Context()
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, "/repo", gathererDeliversCommit)
	for _, id := range []string{gathererDeliversServed, gathererDeliversUnserved} {
		gathererTestAddBrief(t, st, id, gathererDeliversCommit, []string{"/bin/sh", "-c", "go test ./..."})
	}
	if _, err := st.StartEvidenceGatherer(
		ctx,
		gathererTestEpic,
		gathererDeliversStep,
		time.Unix(1700000001, 0),
	); err != nil {
		t.Fatalf("StartEvidenceGatherer: %v", err)
	}
	if err := st.AddCapture(ctx, store.Capture{
		ID: gathererDeliversCapture, Epic: gathererTestEpic, Repository: "/repo", Step: gathererDeliversStep,
		Role: "evidence gatherer", Runner: "local", Commit: gathererDeliversCommit, Argv: []string{"go", "test"},
		Briefs: []string{gathererDeliversServed}, Limit: 60, Created: time.Unix(1700000002, 0),
	}); err != nil {
		t.Fatalf("AddCapture: %v", err)
	}
	return st
}

// gathererDeliversRun returns the stored run id, failing the test when it cannot be read.
func gathererDeliversRun(t *testing.T, st *store.Store, id string) store.EvidenceRun {
	t.Helper()
	run, err := st.EvidenceRun(t.Context(), id)
	if err != nil {
		t.Fatalf("EvidenceRun %s: %v", id, err)
	}
	return run
}

// TestGathererDeliversEndWithoutACaptureHandsTheRunBack ends a gatherer that made progress, started a capture for one
// brief, and left the other with no capture, once for each way its step can end. The brief with no capture goes back to
// waiting with no gatherer, so the next gatherer takes it, and its history carries the gatherer's end and the note of
// its last kept return, which the next gatherer reads in the brief's block. The brief a running capture answers stays
// gathering for that capture.
func TestGathererDeliversEndWithoutACaptureHandsTheRunBack(t *testing.T) {
	t.Parallel()
	kept := `{"status":"done","note":"` + gathererDeliversNote + `"}`
	cases := []struct {
		name string
		row  store.StepRow
		want string
	}{
		{
			name: "done without attaching",
			row:  store.StepRow{End: stepLoopEndDone, Status: "done", Result: kept},
			want: "done; its note says: " + gathererDeliversNote,
		},
		{
			name: "goal_unmet after its judge found a brief with no capture",
			row:  store.StepRow{End: judgeLoopEndGoalUnmet, Reason: "brief-unserved has no capture", Result: kept},
			want: "goal_unmet: brief-unserved has no capture; its note says: " + gathererDeliversNote,
		},
		{
			name: "failed after a kept return",
			row:  store.StepRow{End: stepLoopEndFailed, Reason: "claude exited 1", Result: kept},
			want: "failed: claude exited 1; its note says: " + gathererDeliversNote,
		},
		{
			name: "failed with no return kept",
			row:  store.StepRow{End: stepLoopEndFailed, Reason: "claude exited 1"},
			want: "failed: claude exited 1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			st := gathererDeliversStore(t)
			g := NewGatherers(GatherersConfig{Store: st})
			t.Cleanup(g.Close)
			row := tc.row
			row.ID = gathererDeliversStep

			g.recordEnd(ctx, gathererTestEpic, gathererDeliversStep, row,
				map[string]bool{gathererDeliversServed: true, gathererDeliversUnserved: true})

			back := gathererDeliversRun(t, st, gathererDeliversUnserved)
			if back.State != store.RunWaiting || back.Gatherer != "" || back.NotCaptured != "" {
				t.Fatalf("unserved brief = %s held by %q, not captured %q; want it waiting with no gatherer",
					back.State, back.Gatherer, back.NotCaptured)
			}
			served := gathererDeliversRun(t, st, gathererDeliversServed)
			if served.State != store.RunGathering || served.Gatherer != gathererDeliversStep {
				t.Fatalf("served brief = %s held by %q, want it gathering for its running capture", served.State,
					served.Gatherer)
			}
			history, err := st.BriefHistory(ctx, gathererDeliversUnserved)
			if err != nil {
				t.Fatalf("BriefHistory: %v", err)
			}
			if len(history.Gatherers) != 1 || history.Gatherers[0].EndReason != tc.want {
				t.Fatalf("history gatherers = %+v, want %s ended %q", history.Gatherers, gathererDeliversStep, tc.want)
			}
			line := "    " + gathererDeliversStep + " ended: " + tc.want
			if lines := briefHistoryLines(history); !slices.Contains(lines, line) {
				t.Fatalf("brief block history = %q, want the line %q", lines, line)
			}
		})
	}
}

// gathererDeliversBar is a GathererBarStore whose UnservedBriefsOf answers each call with the next of answers, and with
// the last once they run out. It records the step of each call.
type gathererDeliversBar struct {
	mu      sync.Mutex
	answers [][]store.EvidenceRun
	steps   []string
}

// UnservedBriefsOf records step and returns the next answer.
func (b *gathererDeliversBar) UnservedBriefsOf(_ context.Context, step string) ([]store.EvidenceRun, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.steps = append(b.steps, step)
	answer := b.answers[0]
	if len(b.answers) > 1 {
		b.answers = b.answers[1:]
	}
	return answer, nil
}

// asked returns the steps the bar was asked about, in order.
func (b *gathererDeliversBar) asked() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.steps)
}

// gathererDeliversBrief is the brief the judge tests' bar names.
func gathererDeliversBrief() store.EvidenceRun {
	return store.EvidenceRun{
		ID: gathererDeliversUnserved, Item: "R1", Phase: evidence.PhaseRed, Revision: gathererDeliversCommit,
		Spec: evidence.Item{Capture: []string{"go", "test", "./..."}, Conclusion: "the parser rejects a bad flag"},
	}
}

// gathererDeliversBarText is the reason the judge gives while gathererDeliversBrief has no capture.
const gathererDeliversBarText = "These briefs you hold have no capture: none you started, attached or joined for them is " +
	"queued, running or waiting to be settled, and you did not leave them. Start, attach or join a capture for each, " +
	"or leave it with evidence_leave (the MCP tool, or `orrery tool evidence_leave` with its JSON on stdin) and a " +
	"reason, then return again:\n" +
	`  brief-unserved: item R1, phase red, commit abc1234, capture argv ["go","test","./..."]; ` +
	"conclusion: the parser rejects a bad flag"

// block returns the text a gatherer is told of run alone among judged, as briefLines gives it for a brief no capture at
// its commit is shown: the brief's lines, with the earlier judged runs of its item. The brief block that
// TestBypassFormsGoneInGathererText reads is this text.
func (g *Gatherers) block(
	ctx context.Context, row store.ChangeRow, run store.EvidenceRun, judged []store.EvidenceRun,
) (string, error) {
	lines, err := g.briefLines(ctx, row, []store.EvidenceRun{run}, judged, map[string]bool{})
	if err != nil {
		return "", err
	}
	return strings.Join(lines, "\n"), nil
}

// gathererDeliversJudged returns a step loop fixture of a gatherer step, labeled with the gatherer's task, whose judge
// bar is GathererJudgeBar over bar and whose Haiku judge is haiku.
func gathererDeliversJudged(t *testing.T, haiku haikuCaller, bar *gathererDeliversBar) *stepLoopFixture {
	t.Helper()
	judgeBar := GathererJudgeBar(bar)
	return newJudgeLoopFixture(t, haiku, func(cfg *stepRunConfig) {
		cfg.judgeBar = func(ctx context.Context) ([]string, error) {
			return judgeBar(ctx, stepLoopID, gathererTask)
		}
	})
}

// TestGathererDeliversJudgeRefusesMetWhileARunLacksACapture: a gatherer's done return while it holds a brief with no
// capture is judged unmet with no Haiku call, whatever Haiku would say, and the session is sent back with the brief
// named. Once the brief has a capture, the next done return goes to the Haiku judge, whose met ends the step done.
func TestGathererDeliversJudgeRefusesMetWhileARunLacksACapture(t *testing.T) {
	t.Parallel()
	bar := &gathererDeliversBar{answers: [][]store.EvidenceRun{{gathererDeliversBrief()}, nil}}
	haiku := &judgeLoopHaiku{replies: []judgeLoopReply{judgeLoopVerdict("met", "every brief has a capture")}}
	f := gathererDeliversJudged(t, haiku, bar)
	_, done := f.start(t)

	f.run.Return(judgeLoopDone("first"))
	f.run.Return(judgeLoopDone("second"))
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndDone {
		t.Fatalf("end = %q (%s), want done once the brief has a capture", row.End, row.Reason)
	}
	if len(row.Verdicts) != 2 {
		t.Fatalf("stored %d verdicts, want 2: %+v", len(row.Verdicts), row.Verdicts)
	}
	judgeLoopCheckVerdict(t, row.Verdicts[0], 1, "unmet", gathererDeliversBarText, "continue")
	judgeLoopCheckVerdict(t, row.Verdicts[1], 2, "met", "every brief has a capture", "end")
	if calls := haiku.callInputs(); len(calls) != 1 {
		t.Fatalf("Haiku judge called %d times, want once, for the return with no brief barred", len(calls))
	}
	continued := f.sessions.continuedTexts()
	if len(continued) != 1 || !strings.Contains(continued[0], gathererDeliversBarText) {
		t.Fatalf("Continue texts = %q, want one naming the brief with no capture", continued)
	}
	if asked := bar.asked(); !slices.Equal(asked, []string{stepLoopID, stepLoopID}) {
		t.Fatalf("bar asked about %q, want the gatherer's step at each done return", asked)
	}
}

// TestGathererDeliversJudgeEndsGoalUnmetWhenTheRunStillLacksACapture: a gatherer that returns done twice while the same
// brief has no capture is sent back once and then ends goal_unmet, as any read-only step's second unmet does, with the
// bar's text as its reason and its last return kept, and no Haiku call. Its end then carries that reason and its last
// note to the briefs it leaves.
func TestGathererDeliversJudgeEndsGoalUnmetWhenTheRunStillLacksACapture(t *testing.T) {
	t.Parallel()
	bar := &gathererDeliversBar{answers: [][]store.EvidenceRun{{gathererDeliversBrief()}}}
	haiku := &judgeLoopHaiku{}
	f := gathererDeliversJudged(t, haiku, bar)
	_, done := f.start(t)

	f.run.Return(judgeLoopDone("first"))
	f.run.Return(judgeLoopDone("second"))
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != judgeLoopEndGoalUnmet || row.Reason != gathererDeliversBarText {
		t.Fatalf("end = %q reason %q, want goal_unmet with the bar's text", row.End, row.Reason)
	}
	if calls := haiku.callInputs(); len(calls) != 0 {
		t.Fatalf("Haiku judge called %d times, want none while the bar holds", len(calls))
	}
	if len(row.Verdicts) != 2 {
		t.Fatalf("stored %d verdicts, want 2: %+v", len(row.Verdicts), row.Verdicts)
	}
	judgeLoopCheckVerdict(t, row.Verdicts[0], 1, "unmet", gathererDeliversBarText, "continue")
	judgeLoopCheckVerdict(t, row.Verdicts[1], 2, "unmet", gathererDeliversBarText, "end")
	left := gathererLeft(row)
	if left.Ending != "goal_unmet: "+gathererDeliversBarText || left.Note != "second" {
		t.Fatalf("gatherer left = %+v, want its goal_unmet end and the note of its last return", left)
	}
}

// TestGathererDeliversJudgeBarNamesTheBriefsWithNoCaptureInFlight reads the bar from the store as a gatherer serves its
// briefs. Each brief it holds with no capture is named; a brief a capture it started answers, or one it joined to a
// running capture, is not, and neither is one whose capture has ended until that end is delivered, since the capture
// settles its briefs first. A step that is not a gatherer has no bar.
func TestGathererDeliversJudgeBarNamesTheBriefsWithNoCaptureInFlight(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, "/repo", gathererDeliversCommit)
	for _, id := range []string{gathererDeliversServed, gathererDeliversUnserved} {
		gathererTestAddBrief(t, st, id, gathererDeliversCommit, []string{"/bin/sh", "-c", "go test ./..."})
	}
	if _, err := st.StartEvidenceGatherer(
		ctx,
		gathererTestEpic,
		gathererDeliversStep,
		time.Unix(1700000001, 0),
	); err != nil {
		t.Fatalf("StartEvidenceGatherer: %v", err)
	}
	bar := GathererJudgeBar(st)
	named := func(moment string, want ...string) {
		t.Helper()
		lines, err := bar(ctx, gathererDeliversStep, gathererTask)
		if err != nil {
			t.Fatalf("%s: bar: %v", moment, err)
		}
		listed := lines[min(1, len(lines)):]
		got := make([]string, 0, len(listed))
		for _, line := range listed {
			id, _, _ := strings.Cut(strings.TrimSpace(line), ":")
			got = append(got, id)
		}
		if !slices.Equal(got, want) || (len(want) == 0) != (len(lines) == 0) {
			t.Fatalf("%s: bar lines = %q, want the briefs %q named", moment, lines, want)
		}
	}

	named("no capture started", gathererDeliversServed, gathererDeliversUnserved)
	if lines, err := bar(ctx, gathererDeliversStep, "T1"); err != nil || lines != nil {
		t.Fatalf("bar of a build step = %q, %v; want none", lines, err)
	}
	if err := st.AddCapture(ctx, store.Capture{
		ID: gathererDeliversCapture, Epic: gathererTestEpic, Repository: "/repo", Step: gathererDeliversStep,
		Role: "evidence gatherer", Runner: "local", Commit: gathererDeliversCommit, Argv: []string{"go", "test"},
		Briefs: []string{gathererDeliversServed}, Limit: 60, Created: time.Unix(1700000002, 0),
	}); err != nil {
		t.Fatalf("AddCapture: %v", err)
	}
	named("a capture started for one brief", gathererDeliversUnserved)
	if _, err := st.AttachCapture(ctx, gathererDeliversCapture, []string{gathererDeliversUnserved},
		time.Unix(1700000003, 0)); err != nil {
		t.Fatalf("AttachCapture joins the running capture: %v", err)
	}
	named("the other brief joined to the running capture")
	if err := st.RecordCaptureEnd(
		ctx,
		gathererDeliversCapture,
		store.EvidenceCapture{At: time.Unix(1700000004, 0)},
	); err != nil {
		t.Fatalf("RecordCaptureEnd: %v", err)
	}
	named("the capture ended, its briefs not yet settled")
	if err := st.RecordWorkEnd(ctx, captureKindName, gathererDeliversCapture, time.Unix(1700000004, 0)); err != nil {
		t.Fatalf("RecordWorkEnd: %v", err)
	}
	named("the capture's end recorded with its briefs never settled", gathererDeliversServed, gathererDeliversUnserved)
}
