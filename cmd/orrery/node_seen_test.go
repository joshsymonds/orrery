package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/exectest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/paneregistry"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// seenFleet is the controller's Fleet service of the seen test. Its ReportSeen hands each request to seen, and its
// other RPCs are not served, since the node's panes call only this one.
type seenFleet struct {
	fleetv1connect.FleetClient
	seen chan *fleetv1.ReportSeenRequest
}

// ReportSeen hands req to seen, and answers as the controller does.
func (f seenFleet) ReportSeen(
	_ context.Context, req *connect.Request[fleetv1.ReportSeenRequest],
) (*connect.Response[fleetv1.ReportSeenResponse], error) {
	f.seen <- req.Msg
	return connect.NewResponse(&fleetv1.ReportSeenResponse{}), nil
}

// seenTime is the clock of the seen test, so the seen time the node reports is one the test names.
func seenTime() time.Time { return time.Unix(1, 0) }

// seenViewer is the auto-seen check of the seen test: every done pane is viewed.
func seenViewer(context.Context, *tmuxctl.Client, string, time.Time) (bool, error) { return true, nil }

// tmuxSocketPath returns the socket path of the tmux server that server names, as $TMUX names it.
func tmuxSocketPath(t *testing.T, server tmuxctl.Server) string {
	t.Helper()
	client, err := tmuxctl.New(server)
	if err != nil {
		t.Fatalf("tmuxctl.New: %v", err)
	}
	out, err := client.Run(t.Context(), "display", "-p", "#{socket_path}")
	if err != nil {
		t.Fatalf("display socket_path: %v", err)
	}
	return strings.TrimSpace(out)
}

// startSessionProcess starts a process that stands for a claude session in pane on the tmux server at socket, and
// returns its pid. Its environment names the pane, as the registry watch reads it, and it is stopped at the test's end.
func startSessionProcess(t *testing.T, socket, pane string) int {
	t.Helper()
	proc := exec.Command(nodeAgentLookPath(t, "sleep"), "300")
	proc.Env = []string{"TMUX=" + socket + ",1,0", "TMUX_PANE=" + pane}
	if err := proc.Start(); err != nil {
		t.Fatalf("start the session process: %v", err)
	}
	t.Cleanup(func() {
		if err := proc.Process.Kill(); err != nil {
			t.Errorf("kill the session process: %v", err)
		}
		var exitErr *exec.ExitError
		if err := proc.Wait(); err != nil && !errors.As(err, &exitErr) {
			t.Errorf("wait for the session process: %v", err)
		}
	})
	return proc.Process.Pid
}

// writeSessionEntry writes entry into dir as the registry file <pid>.json. It renames the file into place, so the watch
// reads the entry whole.
func writeSessionEntry(t *testing.T, dir string, entry paneregistry.Entry) {
	t.Helper()
	data, err := json.Marshal(entry)
	if err != nil {
		t.Fatalf("marshal entry: %v", err)
	}
	name := filepath.Join(dir, fmt.Sprintf("%d.json", entry.PID))
	exectest.WriteFile(t, name+".tmp", data, 0o600)
	if err := os.Rename(name+".tmp", name); err != nil {
		t.Fatalf("rename entry: %v", err)
	}
}

// awaitPaneTransition returns the transition of the first event that moves a pane to state. Events it passes over are
// dropped.
func awaitPaneTransition(events <-chan node.PaneEvent, state protocol.State) {
	for event := range events {
		if event.Transition != nil && event.Transition.To == state {
			return
		}
	}
}

// TestPaneNoticesEveryHostNodeSeenToFleet runs the pane host that orrery node runs over a tmux server of the test. Its
// session process goes done, and the pane is viewed, so the host marks the pane seen, and the node reports the mark to
// the controller's Fleet.ReportSeen with the pane and the seen time.
func TestPaneNoticesEveryHostNodeSeenToFleet(t *testing.T) {
	server, pane := nodeAgentTmux(t)
	socket := tmuxSocketPath(t, server)
	home := t.TempDir()
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte("#!/bin/sh\nexit 0\n"), 0o700)
	logs := newNodeAgentLog(t)
	fleet := seenFleet{seen: make(chan *fleetv1.ReportSeenRequest, 4)}
	local := localSockets{fleet: fleet, logger: logs.logger()}
	cfg := nodeConfig{server: tmuxctl.Server{Socket: socket}}
	cfg.seams = nodeSeams{now: seenTime, viewer: seenViewer}
	getenv := envFrom(map[string]string{"HOME": home})
	host, err := nodePanes(t.Context(), cfg, claude, logs.logger(), getenv, local)
	if err != nil {
		t.Fatalf("nodePanes: %v", err)
	}
	pid := startSessionProcess(t, socket, pane)
	dir := filepath.Join(home, ".claude", "sessions")

	ctx, cancel := context.WithCancel(t.Context())
	runErr := make(chan error, 1)
	go func() { runErr <- host.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-runErr; err != nil {
			t.Errorf("Run: %v", err)
		}
	})
	events := make(chan node.PaneEvent)
	watchErr := make(chan error, 1)
	go func() {
		watchErr <- host.Watch(ctx, func(event node.PaneEvent) error {
			select {
			case events <- event:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-watchErr; !errors.Is(err, context.Canceled) {
			t.Errorf("Watch: %v", err)
		}
	})
	if first := <-events; !first.Full {
		t.Fatalf("first event = %+v, want a full listing", first)
	}

	session := paneregistry.Entry{
		PID:        pid,
		SessionID:  "seen-session",
		Cwd:        t.TempDir(),
		Entrypoint: paneregistry.EntrypointCLI,
		Status:     paneregistry.StatusBusy,
	}
	writeSessionEntry(t, dir, session)
	awaitPaneTransition(events, protocol.StateWorking)
	session.Status = paneregistry.StatusIdle
	writeSessionEntry(t, dir, session)
	awaitPaneTransition(events, protocol.StateDone)

	got := <-fleet.seen
	if got.GetPane() != pane || got.GetSeen() != seenTime().Unix() {
		t.Errorf("ReportSeen got pane %q at %d, want pane %q at %d",
			got.GetPane(), got.GetSeen(), pane, seenTime().Unix())
	}
}
