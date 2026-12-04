package fleetagent_test

import (
	"slices"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// watchWorkAt is the watch_conversation Work with id, which watches pane %3.
func watchWorkAt(id string) *fleetv1.Work {
	return &fleetv1.Work{Id: id, Kind: &fleetv1.Work_WatchConversation{
		WatchConversation: &orreryv1.WatchConversationRequest{Pane: "%3"},
	}}
}

// TestPaneWorkMessagesNodeNumbersDeltas checks that the host numbers the deltas of each run of a watch from 1, as the seq of the
// PaneDelta it pushes. Two watches that run at once each push their own deltas numbered 1, 2 and 3, in the order the handler
// streams them.
func TestPaneWorkMessagesNodeNumbersDeltas(t *testing.T) {
	t.Parallel()
	panes := newPanesService()
	panes.deltas = []*orreryv1.WatchConversationResponse{watchDelta(1), watchDelta(2), watchDelta(3)}
	panes.hold = true
	controller := newPaneController(nil, takeStream{
		works: []*fleetv1.Work{watchWorkAt("5"), watchWorkAt("6")},
		hold:  true,
	})
	_, cancel, done := startPaneHost(t, newPanesHost(panes), nil, t.TempDir(), controller)
	seqs := make(map[string][]uint64)
	for range 6 {
		report := <-controller.reports
		pushed := report.GetPaneDelta()
		if pushed == nil {
			t.Fatalf("report = %v, want a pushed delta", report)
		}
		seqs[pushed.GetWatch()] = append(seqs[pushed.GetWatch()], pushed.GetSeq())
	}
	endPaneHost(t, cancel, done)
	for _, watch := range []string{"5", "6"} {
		if !slices.Equal(seqs[watch], []uint64{1, 2, 3}) {
			t.Errorf("seqs of watch %s = %v, want 1, 2, 3: each run numbers its deltas from 1", watch, seqs[watch])
		}
	}
}
