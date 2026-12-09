package main

import (
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic values only. The host, the repository, the step ids and the epic are invented. The steps are open rows with
// no loop, so no agent is started.
const (
	noticesWiringHost  = "synthetic-host"
	noticesWiringRepo  = "/work/synthetic-repo"
	noticesWiringFree  = "notices-free-step"
	noticesWiringHeld  = "notices-held-step"
	noticesWiringEpic  = "synthetic-epic"
	noticesWiringStamp = 1_700_000_000
)

// startSessionsHost starts a --sessions host over st that routes its notices to router. It returns the host and the path
// of its session socket.
func startSessionsHost(
	t *testing.T,
	st *store.Store,
	getenv func(string) string,
	router enginehost.Router,
) (*sessionHost, string) {
	t.Helper()
	opts := options{
		socket: filepath.Join(t.TempDir(), "orreryd.sock"),
	}
	opts.fleet = controllerNodeFleet(t, st, noticesWiringHost, opts, getenv)
	host, err := startSessions(
		t.Context(), opts, noticesWiringHost, st, router, slog.New(slog.DiscardHandler), getenv,
	)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	return host, protocol.SessionSocketPath(opts.socket)
}

// addOpenStep stores an open step row with no loop, as a restart leaves a step. An empty epic leaves the step unnamed.
func addOpenStep(t *testing.T, st *store.Store, id, epic string) {
	t.Helper()
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.StepAdd{
			ID: id, Agent: "implementer", Prompt: "synthetic prompt", Schema: "{}", Workspace: noticesWiringRepo,
			ReadOnly: true, DoneValue: "done", Epic: epic,
		},
	}, time.Unix(noticesWiringStamp, 0)); err != nil {
		t.Fatalf("add step %s: %v", id, err)
	}
}

// TestQuietStepRestartTellsNoRestartedStep checks that a step an earlier run left open is told nothing at start, whether
// or not its row names an epic. Both end engine_restarted.
func TestQuietStepRestartTellsNoRestartedStep(t *testing.T) {
	t.Parallel()
	st, getenv := openLimitStore(t)
	addOpenStep(t, st, noticesWiringFree, "")
	addOpenStep(t, st, noticesWiringHeld, noticesWiringEpic)

	router := &recordingRouter{}
	host, _ := startSessionsHost(t, st, getenv, router)
	if got := router.received(); len(got) != 0 {
		t.Fatalf("notices at start = %+v, want none: a restart notices no step", got)
	}

	for _, id := range []string{noticesWiringFree, noticesWiringHeld} {
		row, err := st.Step(t.Context(), id)
		if err != nil {
			t.Fatalf("read step %s: %v", id, err)
		}
		if row.End != "engine_restarted" {
			t.Errorf("step %s end = %q, want engine_restarted", id, row.End)
		}
	}

	if err := host.stop(); err != nil {
		t.Fatalf("stop sessions: %v", err)
	}
}
