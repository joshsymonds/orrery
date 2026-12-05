package main

import (
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic values only. The epic, its repository and its texts are invented. No role file exists, so the planner's
// agent cannot be read and no planner step can start.
const (
	plannerWiringEpic  = "orrery-1a2b3c4/planner-wiring"
	plannerWiringRepo  = "/work/synthetic-repo"
	plannerWiringHost  = "synthetic-host"
	plannerWiringPoll  = 10 * time.Millisecond
	plannerWiringStamp = 1_700_000_000
)

// TestSessionsHostParksEpicWithoutRoleFile checks that a --sessions orreryd runs the planner over its store. The
// environment has no role file, so the planner's agent cannot be read, and the synthetic epic with a pending trigger
// parks with that reason. The park claims a turn that is freed with the same reason. The host then stops without
// error.
func TestSessionsHostParksEpicWithoutRoleFile(t *testing.T) {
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
	if err := st.CreateEpic(ctx, store.EpicRow{
		ID:          plannerWiringEpic,
		Repository:  repo,
		Base:        base,
		Title:       "Plan the wiring",
		Approved:    "approved text",
		Intent:      "plan the next tasks",
		Care:        "serious",
		Approach:    "one planner turn",
		ReleaseThen: "release it",
		Checks:      "just check",
		Phase:       "accepted",
		Created:     created,
		Changed:     created,
		Requirements: []store.EpicRequirement{
			{ID: "R1", Text: "the planner parks", Evidence: "wiring test", Kind: "test"},
		},
	}); err != nil {
		t.Fatalf("create epic: %v", err)
	}

	opts := options{
		socket: filepath.Join(t.TempDir(), "orreryd.sock"),
	}
	opts.fleet = controllerNodeFleet(t, st, plannerWiringHost, opts, getenv)
	host, err := startSessions(
		ctx, opts, plannerWiringHost, st, &recordingRouter{}, nil, slog.New(slog.DiscardHandler), getenv,
	)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}

	row := waitParked(t, st, host, plannerWiringEpic)
	if !strings.Contains(row.Parked, "no role file") {
		t.Errorf("parked = %q, want the reason %q", row.Parked, "no role file")
	}
	if len(row.Turns) != 1 {
		t.Fatalf("turns = %d, want 1: the park frees a claimed turn", len(row.Turns))
	}
	if turn := row.Turns[0]; turn.State != "free" || !strings.Contains(turn.Reason, "no role file") {
		t.Errorf("turn 1 = state %q reason %q, want free with the role error", turn.State, turn.Reason)
	}

	if err := host.stop(); err != nil {
		t.Fatalf("stop sessions: %v", err)
	}
}

// waitParked reads epic from st until it is parked, and returns that read. It has no deadline of its own.
func waitParked(t *testing.T, st *store.Store, host *sessionHost, epic string) store.EpicRow {
	t.Helper()
	for {
		row, err := st.Epic(t.Context(), epic)
		if err != nil {
			t.Fatalf("read epic %s: %v", epic, err)
		}
		if row.Parked != "" {
			return row
		}
		select {
		case <-host.flowDone:
			t.Fatalf("the flow loop ended before epic %s parked", epic)
		case <-time.After(plannerWiringPoll):
		}
	}
}
