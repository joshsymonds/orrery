package main

import (
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// Synthetic values only. The epics and their texts are invented, and no role file exists, so a planner turn can only
// park its epic.
const (
	flowWiringEpic    = "orrery-7c8d9e0/flow-completed"
	flowWiringControl = "orrery-7c8d9e0/flow-control"
	flowWiringRepo    = "/work/synthetic-repo"
	flowWiringHost    = "synthetic-host"
)

// TestSessionsHostLeavesCompletedEpicUnparked checks that a --sessions orreryd runs every epic through the interpreter.
// The synthetic epic's plan run has ended complete and its trigger is pending, so the interpreter gives its plan no
// turn: the epic stays unparked with no turn claimed. The control epic has an open plan run, so the interpreter
// passes the planner for it, and the planner parks it for the missing role file. The planner is passed only after
// every epic is decided, so the control's park shows the pass covered the synthetic epic too. The host then stops
// without error.
func TestSessionsHostLeavesCompletedEpicUnparked(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := map[string]string{
		"XDG_STATE_HOME":  t.TempDir(),
		"XDG_CONFIG_HOME": t.TempDir(),
	}
	getenv := func(key string) string { return env[key] }
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	st := openPaneStore(t, path)
	created := time.Unix(plannerWiringStamp, 0)
	repo, base := buildWiringRepo(t)
	// Wait for startup reconciliation before introducing a running step.
	const startup = "orrery-7c8d9e0/flow-startup"
	createFlowWiringEpic(t, st, startup, repo, base, created)
	opts := options{
		socket: filepath.Join(t.TempDir(), "orreryd.sock"),
	}
	opts.fleet = controllerNodeFleet(t, st, flowWiringHost, opts, getenv)
	host, err := startSessions(
		ctx, opts, flowWiringHost, st, &recordingRouter{}, slog.New(slog.DiscardHandler), getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}

	waitParked(t, st, host, startup)
	// Prepare both fixtures without notifying the host between writes.
	// The single wake below must pass both complete fixtures together.
	seed, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := seed.Close(); err != nil {
			t.Error(err)
		}
	})
	createFlowWiringEpic(t, seed, flowWiringEpic, repo, base, created)
	createFlowWiringEpic(t, seed, flowWiringControl, repo, base, created)
	wireFlowPlan(t, seed, flowWiringControl, created, false)
	wireFlowPlan(t, seed, flowWiringEpic, created, true)
	// Keep a labeled step in flight so the independent stall detector has
	// no reason to wake a planner after the plan ends.
	step := store.StepAdd{
		ID: "in-flight", Agent: "reviewer", Epic: flowWiringEpic, Workspace: repo, Revision: base, ReadOnly: true,
	}
	if err := seed.ApplyEngine(ctx, []store.EngineOp{step}, created); err != nil {
		t.Fatal(err)
	}
	read, err := st.EpicFlow(ctx, flowWiringEpic)
	if err != nil {
		t.Fatalf("read epic flow: %v", err)
	}
	if read.Pending != 1 {
		t.Fatalf("pending triggers = %d, want 1: the synthetic epic's trigger is pending", read.Pending)
	}

	host.flowWake.Wake([]string{flowWiringEpic, flowWiringControl})
	waitParked(t, st, host, flowWiringControl)
	if err := host.stop(); err != nil {
		t.Fatalf("stop sessions: %v", err)
	}

	row, err := st.Epic(ctx, flowWiringEpic)
	if err != nil {
		t.Fatalf("read epic: %v", err)
	}
	if row.Parked != "" {
		t.Errorf("parked = %q, want the epic unparked: its plan run is complete", row.Parked)
	}
	if len(row.Turns) != 0 {
		t.Errorf("turns = %d, want 0: a complete plan run claims no planner turn", len(row.Turns))
	}
}

// createFlowWiringEpic creates the synthetic accepted epic id over repo at base, with one requirement, as the planner
// wiring test does.
func createFlowWiringEpic(t *testing.T, st *store.Store, id, repo, base string, created time.Time) {
	t.Helper()
	// Stop at the plan so review of the synthetic Change cannot independently
	// request a correction turn for its missing integration.
	const flow = `name: wiring
nodes:
  - id: cost
    kind: cost
    at: base
  - id: plan
    kind: plan
    body:
      - id: build
        kind: build
      - id: integrate
        kind: integrate
`
	pinned, err := workflow.Load("wiring", func(string) ([]byte, bool, error) { return []byte(flow), true, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateEpic(t.Context(), store.ChangeRow{
		Workflow: store.EpicWorkflow{
			Name:   pinned.Name,
			Text:   pinned.Text,
			SHA256: pinned.SHA256,
			Nodes:  routingNodeRows(pinned.Workflow.Nodes, ""),
		},
		ID:          id,
		Repository:  repo,
		Base:        base,
		Title:       "Run the flow",
		Approved:    "approved text",
		Intent:      "plan the next tasks",
		Care:        "serious",
		Approach:    "one planner turn",
		ReleaseThen: "release it",
		Checks:      "just check",
		Phase:       "accepted",
		Created:     created,
		Changed:     created,
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: "the flow runs", Evidence: "wiring test", Kind: "test"},
		},
	}); err != nil {
		t.Fatalf("create epic %s: %v", id, err)
	}
}

// wireFlowPlan passes the cost node and starts the plan. A pending
// planning turn keeps an open Change stable for the wake routing test.
func wireFlowPlan(t *testing.T, st *store.Store, epic string, at time.Time, complete bool) {
	t.Helper()
	ctx := t.Context()
	nodes := []struct{ path, kind, outcome string }{
		{"cost", "cost", "passed"}, {"plan", "plan", "complete"},
	}
	runs := make([]store.NodeRun, 0, len(nodes))
	ends := make([]store.NodeEnd, 0, len(nodes))
	for _, node := range nodes {
		runs = append(runs, store.NodeRun{
			Path: node.path, ID: store.NodeRunID(epic, node.path, 0, "start"), Node: node.path, Kind: node.kind,
			Started: at,
		})
		ends = append(ends, store.NodeEnd{Path: node.path, Outcome: node.outcome})
	}
	if err := st.StartNodes(ctx, epic, runs, nil, at); err != nil {
		t.Fatalf("start node runs of %s: %v", epic, err)
	}
	if !complete {
		ends = ends[:1]
	}
	if err := st.EndNodes(ctx, epic, ends, at); err != nil {
		t.Fatalf("end node runs of %s: %v", epic, err)
	}
	read, err := st.NodeRuns(ctx, epic)
	if err != nil {
		t.Fatalf("read node runs of %s: %v", epic, err)
	}
	if len(read) != len(nodes) {
		t.Fatalf("node runs of %s = %+v, want %d runs", epic, read, len(nodes))
	}
	byPath := make(map[string]store.NodeRun, len(read))
	for _, run := range read {
		byPath[run.Path] = run
	}
	if !complete && byPath["plan"].State != store.NodeRunning {
		t.Fatal("expected a running plan")
	}
	for _, node := range nodes[:len(ends)] {
		if run := byPath[node.path]; run.State != store.NodeEnded || run.Outcome != node.outcome {
			t.Fatalf("node run %s of %s = %+v, want ended %s", node.path, epic, run, node.outcome)
		}
	}
}
