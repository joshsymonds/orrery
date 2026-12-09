package main

import (
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// rehomeWiringAt is the second the start's rehome stamps its closes at, a fake clock the test sets through rehomeNow.
var rehomeWiringAt = time.Unix(attentionWiringStamp+60, 0)

// rehomeWiringReason is the reason of the orchestrator park the test puts over the open question.
const rehomeWiringReason = "the orchestrator role does not resolve"

// TestParkQuestionsRehomedStartRunsThePass checks that a --sessions orreryd runs the rehome as it starts. The synthetic
// epic is handed over, which opens its park question, and then parked by an orchestrator, a class the steerer answers
// now, so the question is left open for the rehome to find. Its start closes the question as overtaken and logs how
// many it closed, before the start returns, so the store already holds the close when the test reads it.
func TestParkQuestionsRehomedStartRunsThePass(t *testing.T) {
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
	createAttentionEpic(t, st, "")
	openOwnerPark(t, st)
	if err := st.ParkEpic(
		ctx, attentionWiringEpic, store.ParkClassOrchestrator, rehomeWiringReason, time.Unix(attentionWiringStamp, 0),
	); err != nil {
		t.Fatalf("park epic %s as orchestrator: %v", attentionWiringEpic, err)
	}
	// The epic is paused, so the planner takes no turn for it and the rehome is the only write under test.
	pauseAttentionEpic(t, st)

	logs := &logBuffer{}
	opts := options{
		socket:    filepath.Join(t.TempDir(), "orreryd.sock"),
		rehomeNow: func() time.Time { return rehomeWiringAt },
	}
	opts.fleet = controllerNodeFleet(t, st, attentionWiringHost, opts, getenv)
	host, err := startSessions(
		ctx, opts, attentionWiringHost, st, &recordingRouter{}, slog.New(slog.NewTextHandler(logs, nil)), getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	stop := sync.OnceValue(host.stop)
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	})

	if !strings.Contains(logs.String(), `msg="park questions rehomed" closed=1`) {
		t.Errorf("start logs = %q, want the rehome's line closing one question", logs.String())
	}
	open, err := st.OpenQuestions(ctx, attentionWiringEpic)
	if err != nil {
		t.Fatalf("open questions of epic %s: %v", attentionWiringEpic, err)
	}
	if len(open) != 0 {
		t.Errorf("open questions of epic %s after the start = %+v, want none", attentionWiringEpic, open)
	}
	row, err := st.Epic(ctx, attentionWiringEpic)
	if err != nil {
		t.Fatalf("read epic %s: %v", attentionWiringEpic, err)
	}
	overtaken := 0
	for _, decision := range row.Decisions {
		if decision.ID == "overtaken:Q1" {
			overtaken++
		}
	}
	if overtaken != 1 {
		t.Errorf("overtaken decisions of epic %s after the start = %d, want 1", attentionWiringEpic, overtaken)
	}
}
