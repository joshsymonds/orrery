package enginehost

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/ratecard"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestNativeUsageConversationStartedModel(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ledger.db")
	writer, err := ledger.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	manager := NewManager(Config{NativeUsage: writer, Now: func() time.Time { return time.Unix(1800000000, 0) }})
	live := &liveSession{
		id: "example-conversation", dir: "/home/user/project", hostName: "example-controller",
		sess: &session.Attached{Harness: roles.HarnessCodex}, rec: newRecorder("example-conversation"),
	}
	live.rec.harness = live.sess.Harness
	line := session.Line{Events: []session.Event{
		session.Started{SessionID: "example-native", Model: ratecard.Astra},
		session.Usage{ThreadID: "example-native", InputTokens: 2},
	}}
	manager.lineOps(ctx, live, live.rec, line, "")
	totals, err := ledger.NewReader(path).SessionTotals(ctx, "example-native")
	if err != nil || len(totals) != 1 || totals[0].AgentType != "" || totals[0].Model != ratecard.Astra ||
		totals[0].ListCostNanoUSD != 16000 || totals[0].Account != ledger.CodexAccount(live.hostName) {
		t.Fatalf("native conversation totals = %+v, %v; want the thread's started model and host", totals, err)
	}
}

func TestNativeUsageFromSessionLine(t *testing.T) {
	ctx := t.Context()
	st, storePath := openPlannerStore(t)
	path := ledger.Path(storePath)
	writer, err := ledger.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	now := time.Unix(1800000000, 0)
	manager := NewManager(Config{NativeUsage: writer, Now: func() time.Time { return now }})
	live := &liveSession{
		id: "example-step", dir: "/home/user/project", step: true, turning: true, agent: "example-role",
		sess: &session.Attached{Harness: roles.HarnessCodex}, rec: newRecorder("example-step"),
		hostName: "example-worker", model: "example-requested", effort: "high",
	}
	live.rec.harness = live.sess.Harness
	usage := session.Usage{
		ThreadID: "example-thread", TurnID: "example-turn", Model: ratecard.Astra,
		InputTokens: 100, CachedTokens: 30, OutputTokens: 7, ReasoningTokens: 4,
	}
	setup := []store.EngineOp{
		store.EngineAdd{ID: live.id, Dir: live.dir, Kind: store.KindStep, State: "working", Harness: live.sess.Harness},
		store.StepAdd{ID: live.id, Agent: live.agent, Workspace: live.dir, Epic: "example-epic"},
	}
	started := session.Line{Events: []session.Event{session.Started{SessionID: usage.ThreadID}}}
	initOps, _, _ := manager.lineOps(ctx, live, live.rec, started, "")
	if err = st.ApplyEngine(ctx, slices.Concat(setup, initOps), now); err != nil {
		t.Fatal(err)
	}
	limit := session.RateLimit{Status: "rejected", Kind: "codex-primary-300m", ResetsAt: now.Add(time.Hour)}
	allowed := session.RateLimit{Status: "allowed", Kind: "codex-secondary-10080m", Utilization: new(0.45)}
	line := session.Line{Events: []session.Event{usage, limit, allowed}}
	for range 2 {
		ops, _, _ := manager.lineOps(ctx, live, live.rec, line, "")
		want := store.EngineRateLimited{ID: live.id, Status: limit.Status, Kind: limit.Kind, ResetsAt: limit.ResetsAt}
		if len(ops) != 1 || ops[0] != want {
			t.Fatalf("rejected quota ops = %+v, want %+v", ops, want)
		}
		if err = st.ApplyEngine(ctx, ops, now); err != nil {
			t.Fatal(err)
		}
	}
	limitRow, found, err := st.StepRateLimit(ctx, live.id)
	if err != nil || !found || limitRow.Kind != limit.Kind || !limitRow.ResetsAt.Equal(limit.ResetsAt) {
		t.Fatalf("step quota = %+v, found %v, %v", limitRow, found, err)
	}
	live.sess.Harness = roles.HarnessClaude
	usage.InputTokens += 20
	manager.lineOps(ctx, live, live.rec, session.Line{Events: []session.Event{usage}}, "")
	reader := ledger.NewReader(path)
	readings, err := reader.Readings(ctx)
	if err != nil || len(readings) != 2 {
		t.Fatalf("native quota readings = %+v, %v; want primary and secondary", readings, err)
	}
	if readings[0].Reset == nil || *readings[0].Reset != limit.ResetsAt.Unix() || readings[1].Reset != nil ||
		readings[0].Status != limit.Status || readings[1].Status != allowed.Status {
		t.Fatalf("native reset and status = %+v", readings)
	}
	if readings[0].Utilization != nil || readings[1].Utilization == nil || *readings[1].Utilization != 0.45 {
		t.Fatalf("native quota fractions = %+v; want unknown and 0.45", readings)
	}
	totals, err := reader.SessionTotals(ctx, usage.ThreadID)
	if err != nil || len(totals) != 1 {
		t.Fatalf("native thread totals = %+v, %v; want one role", totals, err)
	}
	got := totals[0]
	if got.Account != ledger.CodexAccount(live.hostName) || readings[0].Account != got.Account ||
		readings[1].Account != got.Account {
		t.Fatalf("usage and quota account mismatch: usage %+v, limits %+v", got, readings)
	}
	if got.Model != ratecard.Astra || got.AgentType != live.agent || got.Requests != 1 ||
		got.InputTokens != 70 || got.CacheReadTokens != 30 || got.OutputTokens != 7 {
		t.Fatalf("native step = %+v; want exactly one reported Codex request", got)
	}
	models, err := reader.ModelSessionTotals(ctx, now.Unix(), now.Unix()+1)
	if err != nil || len(models) != 1 {
		t.Fatalf("model totals = %+v, %v", models, err)
	}
	thread := models[0].ClaudeSession
	uses, err := store.NewReader(storePath).SessionUses(ctx, []string{thread})
	if err != nil || uses[thread] != (store.SessionUse{Kind: store.KindStep, Agent: live.agent}) {
		t.Fatalf("model totals did not join to the step role: %+v, %v", uses, err)
	}
	epics, err := store.NewReader(storePath).StepEpics(ctx, []string{thread})
	if err != nil || len(epics[thread]) != 1 || epics[thread][0] != "example-epic" {
		t.Fatalf("thread did not join to the step epic: %+v, %v", epics, err)
	}
}
