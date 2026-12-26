package server_test

import (
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestUnreachablePanesStaleReport(t *testing.T) {
	t.Parallel()
	controller := controllerReport()
	controller.heartbeat = heartbeatWithPanes(&orreryv1.Pane{Id: "%1"})
	path := seedReports(t, controller, storedReport{
		host: routingHost, heard: time.Unix(reportStaleUnix, 0), heartbeat: reportedHeartbeat(),
		load: statusBLoad, memory: statusBMemory,
	})
	own := &orreryv1.Pane{Id: "%1", Host: routingController}
	requireUnreachableAnswers(
		t,
		path,
		append([]*orreryv1.Pane{own}, wantPanesOfB(true)...),
		storedControllerEntry(),
		&orreryv1.HostEntry{
			Name:          routingHost,
			LoadPercent:   statusBLoad,
			MemoryPercent: statusBMemory,
			Heard:         reportStaleUnix,
		},
	)
}

func TestUnreachablePanesUnreadableStore(t *testing.T) {
	t.Parallel()
	requireUnreachableAnswers(t, filepath.Join(t.TempDir(), "missing.db"), nil,
		&orreryv1.HostEntry{Name: routingController, StatsUnread: "no health received"},
		&orreryv1.HostEntry{Name: routingHost, StatsUnread: "no health received"},
	)
}

func requireUnreachableAnswers(
	t *testing.T, path string, wantPanes []*orreryv1.Pane, wantHosts ...*orreryv1.HostEntry,
) {
	t.Helper()
	cfg := server.Config{
		HostName: routingController,
		Hosts:    []string{routingHost},
		Sessions: store.NewReader(path),
		Fleet:    noFleetCalls(t),
		Now:      reportNow,
	}
	handler := statusHandler(t, cfg)
	requirePanes(t, wantPanes, listPanes(t, handler))
	requireHostEntries(t, wantHosts, statusEntries(t, handler))

	// A write still enters the host's inbox without waiting for it to come online.
	rig := newPaneWorkRig(t)
	cfg.Fleet = rig.fleet
	panes := panesClient(t, statusHandler(t, cfg))
	queued, err := answerAtOnce(t, rig.armed, "Rename of "+routingPane+" on "+routingHost,
		func() (bool, error) {
			resp, renameErr := panes.Rename(t.Context(), connect.NewRequest(&orreryv1.PanesRenameRequest{
				Pane: routingPane, Title: "unreachable title", Host: routingHost,
			}))
			if renameErr != nil {
				return false, renameErr
			}
			return resp.Msg.GetQueued(), nil
		})
	if err != nil {
		t.Fatalf("Rename of %s on %s: %v", routingPane, routingHost, err)
	}
	if !queued {
		t.Fatalf("Rename of %s on %s answered queued false, want queued true", routingPane, routingHost)
	}
	if got := rig.inboxKinds(t, routingHost); got["rename"] != 1 {
		t.Fatalf("inbox of %s = %v, want one rename", routingHost, got)
	}
}
