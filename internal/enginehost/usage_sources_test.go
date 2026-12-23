package enginehost

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/ratecard"
	"github.com/joshsymonds/orrery/internal/roles"
)

type observedNativeWrites struct {
	ledger   *ledger.Ledger
	starts   []ledger.Start
	tokens   []session.Usage
	claims   []ledger.Claim
	accounts []string
	observed []int64
}

func (w *observedNativeWrites) RecordCodex(ctx context.Context, start ledger.Start, ev session.Usage) error {
	w.starts = append(w.starts, start)
	w.tokens = append(w.tokens, ev)
	return w.ledger.RecordCodex(ctx, start, ev)
}

func (w *observedNativeWrites) RecordCodexLimit(
	ctx context.Context,
	account string,
	at int64,
	claim ledger.Claim,
) error {
	w.claims = append(w.claims, claim)
	w.accounts = append(w.accounts, account)
	w.observed = append(w.observed, at)
	return w.ledger.RecordCodexLimit(ctx, account, at, claim)
}

func TestUsageSourcesNativeIngest(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "native.db")
	db, err := ledger.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	writer := &observedNativeWrites{ledger: db}
	manager := NewManager(Config{Now: func() time.Time { return time.Unix(700, 0) }})
	live := &liveSession{
		id: "step", hostName: "node-a", model: "requested", effort: "high", step: true, agent: "role",
		sess: &session.Attached{Harness: roles.HarnessCodex}, rec: newRecorder("step"),
	}
	live.rec.threadID, live.rec.model = "thread", ratecard.Astra
	write := func(event session.Event) { manager.writeNativeUsage(ctx, writer, live, event) }
	key := session.CodexQuotaKey("fixture-user", "fixture-workspace")
	limit := session.RateLimit{
		Kind: "codex-primary-300m", Slot: "primary", QuotaKey: key, Status: "rejected", Limited: new(true),
		DurationSeconds: new(int64(18000)), ResetsAt: time.Unix(900, 0), Utilization: new(1.0),
	}
	write(limit)
	if len(writer.starts) != 0 || len(writer.claims) != 1 || writer.observed[0] != 700 ||
		writer.accounts[0] != ledger.CodexAccount("node-a") {
		t.Fatal("quota did not arrive independently before usage")
	}
	claim := writer.claims[0]
	source := ledger.Attribution{
		Provider: ledger.ProviderCodex,
		Kind:     ledger.SourceNative,
		Host:     "node-a",
		QuotaKey: key,
	}
	if claim.Source != source || claim.Provider != ledger.ProviderCodex || claim.Name != limit.Kind ||
		claim.Slot != "primary" || claim.DurationSeconds == nil || *claim.DurationSeconds != 18000 ||
		claim.Limited == nil || !*claim.Limited || claim.Status != "rejected" || claim.Utilization == nil ||
		*claim.Utilization != 1 || claim.Reset == nil || *claim.Reset != 900 {
		t.Fatal(claim)
	}
	t.Log("Quota before tokens: standalone native source, primary slot, duration, reset and rejection preserved")
	usage := session.Usage{ThreadID: "thread", TurnID: "turn", InputTokens: 10, QuotaKey: key}
	write(usage)
	live.hostName = "node-b"
	write(usage)
	usage.InputTokens, usage.QuotaKey = 17, ""
	write(usage)
	if len(writer.starts) != 3 || writer.starts[0].Source != source || writer.starts[0].Account != writer.accounts[0] ||
		writer.starts[0].AgentID != live.id || writer.starts[0].AgentType != live.agent || writer.tokens[0].Model != ratecard.Astra ||
		writer.tokens[1] != writer.tokens[0] || writer.tokens[2].InputTokens != 17 {
		t.Fatal(writer.starts, writer.tokens)
	}
	source.Host = "node-b"
	if writer.starts[1].Source != source || writer.starts[1].Account != ledger.CodexAccount("node-b") ||
		writer.starts[1].Seat != writer.starts[1].Account || writer.starts[1].Account == writer.starts[0].Account {
		t.Fatal("shared quota merged distinct host spend", writer.starts)
	}
	source.QuotaKey = ""
	write(session.RateLimit{Kind: "codex-secondary", Slot: "secondary"})
	if len(writer.claims) != 2 || writer.claims[1].Source != source || writer.starts[2].Source != source ||
		writer.claims[1].DurationSeconds != nil || writer.claims[1].Reset != nil || writer.claims[1].Limited != nil {
		t.Fatal("a missing reading inherited a previous scope or manufactured clearance")
	}
	live.sess.Harness = roles.HarnessClaude
	write(limit)
	write(usage)
	if len(writer.starts) != 3 || len(writer.claims) != 2 {
		t.Fatal("non-native traffic reached native writer")
	}
	rows, err := ledger.NewReader(path).SessionTotals(ctx, usage.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	var requests, tokens int64
	for _, row := range rows {
		requests += row.Requests
		tokens += row.InputTokens
	}
	if requests != 2 || tokens != 17 {
		t.Fatalf("thread advance charged replay: %+v", rows)
	}
	t.Log(
		"Replay across hosts: same verified scope, distinct host spend keys, 10 + 7 tokens; model fallback and non-native isolation",
	)
}
