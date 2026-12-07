package enginehost

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// gathererRiskGatherer is the gatherer step the GathererRisk tests record as the one that held their briefs.
const gathererRiskGatherer = "gatherer-risk-step"

// TestGathererRiskResumeWithUnknownRunnerSettlesTheBriefs restarts over a running capture whose runner the project no
// longer names, for a brief whose gatherer has ended. The capture's drive cannot rebuild its command, so the capture
// ends not captured with the runner and why, its end is delivered, and its brief goes back to waiting for the next
// gatherer, with the capture's reason in its history and the epic's gatherers woken. No clock is waited on: the test
// waits for the drive to return.
func TestGathererRiskResumeWithUnknownRunnerSettlesTheBriefs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, head := captureTestRepo(t)
	st := captureTestStore{Store: epicTestStore(t)}
	briefs := captureTestSeed(t, st, repo, head, 60)
	at := time.Unix(1700000001, 0)
	if _, err := st.StartEvidenceGatherer(ctx, captureTestEpic, gathererRiskGatherer, at); err != nil {
		t.Fatalf("StartEvidenceGatherer: %v", err)
	}
	const id = "capture-unknown-runner"
	if err := st.AddCapture(ctx, store.Capture{
		ID: id, Epic: captureTestEpic, Repository: repo, Step: captureTestStep, Role: captureRoleStep,
		Runner: "box", Commit: head, Argv: []string{"/bin/true"}, Briefs: briefs, Limit: 60, Created: at,
	}); err != nil {
		t.Fatalf("AddCapture: %v", err)
	}
	left := store.GathererLeft{Given: briefs, Ending: "done"}
	if _, err := st.EndEvidenceGatherer(ctx, captureTestEpic, gathererRiskGatherer, left, at); err != nil {
		t.Fatalf("EndEvidenceGatherer: %v", err)
	}
	rig := captureTestNewRig(t, st, "")
	gatherers := &evidenceBriefGatherers{}
	rig.briefs, _ = evidenceBriefNew(t, st.Store, &evidenceRunSteps{}, gatherers)
	c := rig.captures(t)

	if err := c.Resume(ctx); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	c.drives.Wait()

	reason := "could not resume: runner box is no longer named by the project at " + head
	stored := captureTestStored(t, st, id)
	if stored.State != "ended" || stored.NotCaptured != reason || !stored.Delivered {
		t.Fatalf("capture = %s, not captured %q, delivered %t; want ended %q and delivered",
			stored.State, stored.NotCaptured, stored.Delivered, reason)
	}
	run, err := st.EvidenceRun(ctx, briefs[0])
	if err != nil || run.State != store.RunWaiting || run.Gatherer != "" {
		t.Fatalf("brief = %s held by %q, %v; want it waiting with no gatherer", run.State, run.Gatherer, err)
	}
	history, err := st.BriefHistory(ctx, briefs[0])
	if err != nil {
		t.Fatalf("BriefHistory: %v", err)
	}
	if len(history.Captures) != 1 || history.Captures[0].ID != id || history.Captures[0].NotCaptured != reason {
		t.Fatalf("brief history captures = %+v, want %s with %q", history.Captures, id, reason)
	}
	if woken := gatherers.woken(); !slices.Equal(woken, []string{captureTestEpic}) {
		t.Fatalf("gatherers woken = %v, want the epic's once", woken)
	}
	delivered := rig.deliveries.requests()
	if len(delivered) != 1 || delivered[0].ID != captureTestStep || delivered[0].PromptID != captureEventPrefix+id {
		t.Fatalf("delivered = %+v, want the capture's end told to %s", delivered, captureTestStep)
	}
}

// gathererRiskBarNames fails the test unless the gatherer's judge bar over st, read for gathererRiskGatherer, names
// the briefs want and no other, in order.
func gathererRiskBarNames(t *testing.T, st *store.Store, moment string, want ...string) {
	t.Helper()
	lines, err := GathererJudgeBar(st)(t.Context(), gathererRiskGatherer, gathererTask)
	if err != nil {
		t.Fatalf("%s: bar: %v", moment, err)
	}
	got := make([]string, 0, len(lines))
	for _, line := range lines[min(1, len(lines)):] {
		id, _, _ := strings.Cut(strings.TrimSpace(line), ":")
		got = append(got, id)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s: bar lines = %q, want the briefs %q named", moment, lines, want)
	}
}

// TestGathererRiskSettledUndeliveredCaptureNoLongerPassesTheBar has the running gatherer hold a brief whose only capture
// ends not captured. While the capture's end waits to be settled, the brief is in flight and the bar does not name
// it. Once the capture's briefs are settled, the brief stays with the running gatherer, and the bar names it at once,
// though the capture's end has not been delivered, as when its step is busy or the delivery is left for a restart.
func TestGathererRiskSettledUndeliveredCaptureNoLongerPassesTheBar(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, "/repo", gathererDeliversCommit)
	gathererTestAddBrief(t, st, gathererDeliversUnserved, gathererDeliversCommit, []string{"go", "test", "./..."})
	at := time.Unix(1700000001, 0)
	if _, err := st.StartEvidenceGatherer(ctx, gathererTestEpic, gathererRiskGatherer, at); err != nil {
		t.Fatalf("StartEvidenceGatherer: %v", err)
	}
	const capture = "capture-not-captured"
	if err := st.AddCapture(ctx, store.Capture{
		ID: capture, Epic: gathererTestEpic, Repository: "/repo", Step: gathererRiskGatherer,
		Role: captureRoleGatherer, Runner: localRunnerName, Commit: gathererDeliversCommit,
		Argv: []string{"go", "test"}, Briefs: []string{gathererDeliversUnserved}, Limit: 60, Created: at,
	}); err != nil {
		t.Fatalf("AddCapture: %v", err)
	}
	gathererRiskBarNames(t, st, "the capture running")
	if err := st.RecordCaptureEnd(ctx, capture, store.EvidenceCapture{NotCaptured: "could not start: no worktree",
		At: at}); err != nil {
		t.Fatalf("RecordCaptureEnd: %v", err)
	}
	gathererRiskBarNames(t, st, "the capture ended, its briefs not yet settled")
	moved, err := st.SettleCaptureBriefs(ctx, capture, at)
	if err != nil || len(moved) != 0 {
		t.Fatalf("SettleCaptureBriefs = %+v, %v; want the brief left with its running gatherer", moved, err)
	}
	if stored := captureTestStored(t, captureTestStore{Store: st}, capture); stored.Delivered {
		t.Fatalf("capture %s is delivered, want its end undelivered", capture)
	}
	gathererRiskBarNames(t, st, "the capture settled and not delivered", gathererDeliversUnserved)
}
