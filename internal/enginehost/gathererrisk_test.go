package enginehost

import (
	"slices"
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
