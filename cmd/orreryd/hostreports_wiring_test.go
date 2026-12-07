package main

import (
	"log/slog"
	"path/filepath"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// waitingPaneReport returns the report of host's pane %3, which moves from working to waiting. The pane's texts name
// host, so each host's notice can be told from the other's, as remoteEvent's texts do.
func waitingPaneReport(host string) *fleetv1.ReportRequest {
	return &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Pane{Pane: &fleetv1.PaneReport{
		Pane: &fleetv1.HostPane{
			Server: "-L synthetic-server",
			Pane: &orreryv1.Pane{
				Id:       noticeHostPane,
				OrreryId: "synthetic-id-" + host,
				Session:  "synthetic-session-" + host,
				Window:   2,
				State:    string(protocol.StateWaiting),
				Question: "synthetic question of " + host,
				Summary:  "synthetic summary of " + host,
				Label:    "synthetic label of " + host,
			},
		},
		Transition: &fleetv1.PaneTransition{
			FromState: fleetv1.PaneState_PANE_STATE_WORKING,
			ToState:   fleetv1.PaneState_PANE_STATE_WAITING,
			Cwd:       noticeHostCwd,
		},
	}}}
}

// TestHostReportsTransitionReachesHub checks that a pane report of host a whose transition is to waiting reaches the
// controller's router as a remote pane notice, as observeRemote routes an event of a's pane watch. The desk gets the
// waiting notice of a's pane, and that notice is held at the desk until it escalates.
func TestHostReportsTransitionReachesHub(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	sinks := newPaneSinks(noticeHostStart, true)
	sender := &recordSender{}
	notices := notice.New(noticeHostController, sender, sinks.Now, slog.New(slog.DiscardHandler))
	hub := newNoticeHostRelay(t, sinks, notices)
	st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	noHosts := func(string) string { return "" }
	keeper, err := newHostKeeper(ctx, st, hub, sinks.Now, slog.New(slog.DiscardHandler), noHosts)
	if err != nil {
		t.Fatalf("newHostKeeper: %v", err)
	}

	if _, err := keeper.Report(ctx, noticeHostA, waitingPaneReport(noticeHostA)); err != nil {
		t.Fatalf("Report of %s: %v", noticeHostA, err)
	}
	hub.router.Wait()
	wantDesk(t, sinks, waitingDesk(noticeHostA))
	if got := sinks.activeTimers(route.Escalation); got != 1 {
		t.Errorf("escalations waiting = %d, want 1: the notice of %s's pane is held", got, noticeHostA)
	}
}

// TestHostReportsTransitionReachesHubWhenStoreFails checks that a pane report of host a whose store write fails still
// routes its transition: the node does not retry a failed report, so the notice is routed once here, and the store
// error goes back to the node, which the next heartbeat's rows then repair.
func TestHostReportsTransitionReachesHubWhenStoreFails(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	sinks := newPaneSinks(noticeHostStart, true)
	sender := &recordSender{}
	notices := notice.New(noticeHostController, sender, sinks.Now, slog.New(slog.DiscardHandler))
	hub := newNoticeHostRelay(t, sinks, notices)
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	noHosts := func(string) string { return "" }
	keeper, err := newHostKeeper(ctx, st, hub, sinks.Now, slog.New(slog.DiscardHandler), noHosts)
	if err != nil {
		t.Fatalf("newHostKeeper: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	if _, err := keeper.Report(ctx, noticeHostA, waitingPaneReport(noticeHostA)); err == nil {
		t.Fatalf("Report of %s with its store closed: no error, want the store error", noticeHostA)
	}
	hub.router.Wait()
	wantDesk(t, sinks, waitingDesk(noticeHostA))
	if got := sinks.activeTimers(route.Escalation); got != 1 {
		t.Errorf("escalations waiting = %d, want 1: the notice of %s's pane is held", got, noticeHostA)
	}
}
