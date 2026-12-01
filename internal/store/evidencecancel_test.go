package store

import (
	"context"
	"slices"
	"testing"
)

// The captures and reason the warden cancel test settles: the warden cancels cancelCapture, which answers the test's briefs,
// while cancelOtherCapture still runs for one of them.
const (
	cancelCapture      = "cancel-capture"
	cancelOtherCapture = "cancel-other-capture"
	cancelReason       = "the gate's budget is spent"
)

// TestWardenChoiceCarriedOutCancelBriefs has the warden cancel a capture that answers three briefs: one a running gatherer
// holds, one that waits, and one that another running capture also answers. The held and the waiting brief go back to
// waiting with no gatherer and are returned, and the brief the other capture answers stays gathering for its gatherer. Each
// returned brief's history names the cancelled capture with the warden's reason.
func TestWardenChoiceCarriedOutCancelBriefs(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	ctx := context.Background()
	settleSeed(t, s, "brief-answered", "brief-held")
	waiting := newRun("brief-waiting", runCreatedAt())
	waiting.State = RunWaiting
	if err := s.AddEvidenceRun(ctx, waiting); err != nil {
		t.Fatalf("AddEvidenceRun brief-waiting: %v", err)
	}
	settleAddCaptureBy(t, s, cancelOtherCapture, settleGatherer, "brief-answered")
	settleAddCaptureBy(t, s, cancelCapture, settleGatherer, "brief-waiting", "brief-held", "brief-answered")

	moved := settleEndNamedCapture(t, s, cancelCapture,
		EvidenceCapture{NotCaptured: NotCapturedWardenCancel + cancelReason})

	want := []string{"brief-held", "brief-waiting"}
	if ids := settleIDs(moved); !slices.Equal(ids, want) {
		t.Fatalf("SettleCaptureBriefs moved %v, want %v", ids, want)
	}
	for _, run := range moved {
		if run.State != RunWaiting || run.Gatherer != "" {
			t.Fatalf(
				"moved run %s = state %q gatherer %q, want waiting with no gatherer",
				run.ID,
				run.State,
				run.Gatherer,
			)
		}
	}
	settleWant(t, s, "brief-held", RunWaiting, "", "")
	settleWant(t, s, "brief-waiting", RunWaiting, "", "")
	settleWant(t, s, "brief-answered", RunGathering, settleGatherer, "")

	for _, id := range want {
		history, err := s.BriefHistory(ctx, id)
		if err != nil {
			t.Fatalf("BriefHistory %s: %v", id, err)
		}
		if len(history.Captures) != 1 || history.Captures[0].ID != cancelCapture ||
			history.Captures[0].NotCaptured != NotCapturedWardenCancel+cancelReason {
			t.Fatalf("BriefHistory %s captures = %+v, want %s not captured %q",
				id, history.Captures, cancelCapture, NotCapturedWardenCancel+cancelReason)
		}
	}
}
