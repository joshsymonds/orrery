package server_test

import (
	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The synthetic span TestUsageModelTotals asks for, in unix seconds, with the invented models, step roles and Claude
// sessions its requests carry. The span is half-open: a request that starts at modelFrom counts, and one that starts at
// modelTo does not.
const (
	modelFrom int64 = 1_800_100_000
	modelTo   int64 = 1_800_100_100

	modelA           = "synthetic-model-a"
	modelB           = "synthetic-model-b"
	modelReviewer    = "synthetic-role-reviewer"
	modelImplementer = "synthetic-role-implementer"

	modelClaudeStepOne   = "model-claude-step-one"
	modelClaudeStepTwo   = "model-claude-step-two"
	modelClaudeStepThree = "model-claude-step-three"
	modelClaudeEngine    = "model-claude-engine"
	modelClaudePane      = "model-claude-pane"
	modelClaudeOutside   = "model-claude-outside"
)

// modelCosts is one request's list cost by kind. A nil *modelCosts is an unknown list cost.
type modelCosts struct {
	input, output, cacheRead, cacheWrite int64
}

// modelRequest is one invented request the model totals ledger holds. A nil billed cost is unknown. A request that is
// not done is in flight.
type modelRequest struct {
	startedAt                            int64
	claude, model                        string
	input, output, cacheRead, cacheWrite int64
	billed                               *int64
	list                                 *modelCosts
	done                                 bool
}

// modelBilled returns a pointer to the billed cost v, for a modelRequest.
func modelBilled(v int64) *int64 {
	return &v
}

// modelRequests returns the invented requests. Two steps share the reviewer role and the third is the implementer;
// the implementer's model A request has no list cost and its model B request no billed cost. The request from a Claude
// session no orrery session carries and the one that carries none fall in one total with no session kind. Three of step
// one's requests are not counted: one before the span, one at its end, and one in flight.
func modelRequests() []modelRequest {
	return []modelRequest{
		{startedAt: modelFrom, claude: modelClaudeStepOne, model: modelA, input: 10, output: 1, cacheRead: 100,
			cacheWrite: 1000, billed: modelBilled(0), list: &modelCosts{10, 20, 5, 15}, done: true},
		{startedAt: modelFrom + 10, claude: modelClaudeStepTwo, model: modelA, input: 20, output: 2, cacheRead: 200,
			cacheWrite: 2000, billed: modelBilled(0), list: &modelCosts{20, 30, 10, 10}, done: true},
		{startedAt: modelFrom + 20, claude: modelClaudeStepThree, model: modelA, input: 30, output: 3, cacheRead: 300,
			cacheWrite: 3000, billed: modelBilled(0), done: true},
		{startedAt: modelFrom + 30, claude: modelClaudeStepThree, model: modelB, input: 40, output: 4, cacheRead: 400,
			cacheWrite: 4000, list: &modelCosts{2, 3, 1, 3}, done: true},
		{startedAt: modelFrom + 40, claude: modelClaudeEngine, model: modelB, input: 50, output: 5, cacheRead: 500,
			cacheWrite: 5000, billed: modelBilled(100), list: &modelCosts{40, 40, 10, 10}, done: true},
		{startedAt: modelFrom + 50, claude: modelClaudePane, model: modelA, input: 60, output: 6, cacheRead: 600,
			cacheWrite: 6000, billed: modelBilled(0), list: &modelCosts{1, 2, 1, 1}, done: true},
		{startedAt: modelFrom + 60, claude: modelClaudeOutside, model: modelA, input: 70, output: 7, cacheRead: 700,
			cacheWrite: 7000, billed: modelBilled(0), list: &modelCosts{1, 1, 0, 1}, done: true},
		{startedAt: modelTo - 1, claude: "", model: modelA, input: 80, output: 8, cacheRead: 800,
			cacheWrite: 8000, billed: modelBilled(0), list: &modelCosts{1, 1, 1, 1}, done: true},
		{startedAt: modelFrom - 1, claude: modelClaudeStepOne, model: modelA, input: 9000, output: 9000,
			cacheRead: 9000, cacheWrite: 9000, billed: modelBilled(9000), list: &modelCosts{9000, 0, 0, 0}, done: true},
		{startedAt: modelTo, claude: modelClaudeStepOne, model: modelA, input: 9000, output: 9000,
			cacheRead: 9000, cacheWrite: 9000, billed: modelBilled(9000), list: &modelCosts{9000, 0, 0, 0}, done: true},
		{startedAt: modelFrom + 70, claude: modelClaudeStepOne, model: modelA},
	}
}

// seedModelLedger writes modelRequests into a new ledger beside the store at storePath, and returns its path.
func seedModelLedger(t *testing.T, storePath string) string {
	t.Helper()
	path := ledger.Path(storePath)
	l, err := ledger.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	for _, r := range modelRequests() {
		id := startRequest(t, l, ledger.Start{
			ClaudeSession: r.claude, RequestedModel: r.model, StartedAt: r.startedAt,
		})
		if !r.done {
			continue
		}
		finish := ledger.Finish{
			CompletedAt: r.startedAt + 5, ResolvedModel: r.model, InputTokens: r.input, OutputTokens: r.output,
			CacheReadTokens: r.cacheRead, CacheWriteTokens: r.cacheWrite, BilledCostNanoUSD: r.billed,
		}
		if r.list != nil {
			c := *r.list
			total := c.input + c.output + c.cacheRead + c.cacheWrite
			finish.ListCostNanoUSD = &total
			finish.ListInputCostNanoUSD = &c.input
			finish.ListOutputCostNanoUSD = &c.output
			finish.ListCacheReadCostNanoUSD = &c.cacheRead
			finish.ListCacheWriteCostNanoUSD = &c.cacheWrite
		}
		if err = l.Finish(t.Context(), id, finish); err != nil {
			t.Fatalf("Finish: %v", err)
		}
	}
	if err = l.Close(); err != nil {
		t.Fatalf("Close ledger: %v", err)
	}
	return path
}

// seedModelStore writes the orrery sessions the model totals test reads into the store at storePath: three step
// sessions, two of them in the reviewer role, an engine session and a pane session.
func seedModelStore(t *testing.T, storePath string) {
	t.Helper()
	storetest.Seed(t, storePath)
	raw, err := pgtest.Open(t, storePath)
	if err != nil {
		t.Fatalf("open raw handle: %v", err)
	}
	t.Cleanup(func() {
		if err := raw.Close(); err != nil {
			t.Errorf("close raw handle: %v", err)
		}
	})
	sessions := []struct{ id, kind, claude, agent string }{
		{"model-step-one", store.KindStep, modelClaudeStepOne, modelReviewer},
		{"model-step-two", store.KindStep, modelClaudeStepTwo, modelReviewer},
		{"model-step-three", store.KindStep, modelClaudeStepThree, modelImplementer},
		{"model-engine", store.KindEngine, modelClaudeEngine, ""},
		{"model-pane", "", modelClaudePane, ""},
	}
	for _, s := range sessions {
		execEpicRow(t, raw, `INSERT INTO sessions (id, server, pane, kind, claude_session) VALUES ($1, '', '', $2, $3)`,
			s.id, s.kind, s.claude)
		if s.kind != store.KindStep {
			continue
		}
		execEpicRow(t, raw, `INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision, worktree,
			done_value, read_only, owned, gate, gate_limit, started, checks, result, status, end_value, reason, ended,
			epic, caller)
			VALUES ($1, $2, 'Do the task', '{}', '/work/ws', 'abc1234', '/work/wt', 'done', FALSE, '[]', '[]', 0,
			1700000000, '[]', '{}', 'passed', '', '', 1700000600, '', '')`, s.id, s.agent)
	}
}

// wantModelTotals returns the totals the model totals test expects in the span, in model, session kind then role
// order.
func wantModelTotals() []*orreryv1.UsageModelTotal {
	return []*orreryv1.UsageModelTotal{
		{
			// The Claude session no orrery session carries and the request that carries none.
			Model: modelA, Requests: 2, InputTokens: 150, OutputTokens: 15, CacheReadTokens: 1500,
			CacheWriteTokens: 15000, ListCostNanoUsd: 7, ListInputNanoUsd: 2, ListOutputNanoUsd: 2,
			ListCacheReadNanoUsd: 1, ListCacheWriteNanoUsd: 2,
		},
		{
			Model: modelA, SessionKind: "pane", Requests: 1, InputTokens: 60, OutputTokens: 6, CacheReadTokens: 600,
			CacheWriteTokens: 6000, ListCostNanoUsd: 5, ListInputNanoUsd: 1, ListOutputNanoUsd: 2,
			ListCacheReadNanoUsd: 1, ListCacheWriteNanoUsd: 1,
		},
		{
			// The implementer's model A request has no list cost, so its list costs are 0 and it counts unpriced.
			Model: modelA, SessionKind: store.KindStep, Role: modelImplementer, Requests: 1, InputTokens: 30,
			OutputTokens: 3, CacheReadTokens: 300, CacheWriteTokens: 3000, UnpricedRequests: 1,
		},
		{
			// Steps one and two share the reviewer role. Step one's requests outside the span or in flight are not
			// counted.
			Model: modelA, SessionKind: store.KindStep, Role: modelReviewer, Requests: 2, InputTokens: 30,
			OutputTokens: 3, CacheReadTokens: 300, CacheWriteTokens: 3000, ListCostNanoUsd: 120,
			ListInputNanoUsd: 30, ListOutputNanoUsd: 50, ListCacheReadNanoUsd: 15, ListCacheWriteNanoUsd: 25,
		},
		{
			Model: modelB, SessionKind: store.KindEngine, Requests: 1, InputTokens: 50, OutputTokens: 5,
			CacheReadTokens: 500, CacheWriteTokens: 5000, BilledCostNanoUsd: 100, ListCostNanoUsd: 100,
			ListInputNanoUsd: 40, ListOutputNanoUsd: 40, ListCacheReadNanoUsd: 10, ListCacheWriteNanoUsd: 10,
		},
		{
			// The implementer's model B request has no billed cost.
			Model: modelB, SessionKind: store.KindStep, Role: modelImplementer, Requests: 1, InputTokens: 40,
			OutputTokens: 4, CacheReadTokens: 400, CacheWriteTokens: 4000, ListCostNanoUsd: 9, ListInputNanoUsd: 2,
			ListOutputNanoUsd: 3, ListCacheReadNanoUsd: 1, ListCacheWriteNanoUsd: 3, UnbilledRequests: 1,
		},
	}
}

// modelTotalsClient serves the Usage API over the store at storePath and the ledger at ledgerPath. An empty ledger
// path serves no ledger, and an empty store path serves no store.
func modelTotalsClient(t *testing.T, storePath, ledgerPath string) orreryv1connect.UsageClient {
	t.Helper()
	cfg := server.Config{}
	if storePath != "" {
		cfg.Sessions = store.NewReader(storePath)
	}
	if ledgerPath != "" {
		cfg.Ledger = ledger.NewReader(ledgerPath)
	}
	return usageClient(t, cfg)
}

// modelTotalsRequest is the Usage API's model totals request for [from, to).
func modelTotalsRequest(from, to int64) *connect.Request[orreryv1.UsageModelTotalsRequest] {
	return connect.NewRequest(&orreryv1.UsageModelTotalsRequest{From: from, To: to})
}

// modelTotalsSpan asks the Usage API for the model totals over [from, to) and returns what it answers. It fails the
// test on any error.
func modelTotalsSpan(t *testing.T, client orreryv1connect.UsageClient, from, to int64) []*orreryv1.UsageModelTotal {
	t.Helper()
	resp, err := client.ModelTotals(t.Context(), modelTotalsRequest(from, to))
	if err != nil {
		t.Fatalf("ModelTotals(%d, %d): %v", from, to, err)
	}
	return resp.Msg.GetTotals()
}

// modelTotalsCode asks the Usage API for the model totals over [from, to) and returns the Connect code it answers
// with, with the error for the log.
func modelTotalsCode(t *testing.T, client orreryv1connect.UsageClient, from, to int64) (connect.Code, error) {
	t.Helper()
	_, err := client.ModelTotals(t.Context(), modelTotalsRequest(from, to))
	return connect.CodeOf(err), err
}

func TestUsageModelTotals(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "orrery.db")
	seedModelStore(t, storePath)
	ledgerPath := seedModelLedger(t, storePath)
	client := modelTotalsClient(t, storePath, ledgerPath)

	t.Run("models, kinds and roles over the half-open span", func(t *testing.T) {
		got := modelTotalsSpan(t, client, modelFrom, modelTo)
		want := wantModelTotals()
		if len(got) != len(want) {
			t.Fatalf("totals: got %d, want %d: %v", len(got), len(want), got)
		}
		for i := range want {
			if !proto.Equal(got[i], want[i]) {
				t.Errorf("totals[%d] = %v, want %v", i, got[i], want[i])
			}
		}
	})

	t.Run("query plan", func(t *testing.T) {
		plan := startedAtPlanOf(t, ledgerPath, ledger.ModelSessionTotalsQuery, modelFrom, modelTo)
		requireStartedAtPlan(t, plan)
	})

	t.Run("span ending before it starts", func(t *testing.T) {
		if code, err := modelTotalsCode(t, client, modelTo, modelFrom); code != connect.CodeInvalidArgument {
			t.Errorf("ModelTotals with to < from: code %v, want %v (err %v)", code, connect.CodeInvalidArgument, err)
		}
	})

	t.Run("absent ledger reads empty", func(t *testing.T) {
		absent := modelTotalsClient(t, storePath, filepath.Join(t.TempDir(), "absent.db"))
		if got := modelTotalsSpan(t, absent, modelFrom, modelTo); len(got) != 0 {
			t.Errorf("totals = %v, want none", got)
		}
	})

	for _, c := range []struct {
		name                  string
		storePath, ledgerPath string
	}{
		{"no ledger", storePath, ""},
		{"no store", "", ledgerPath},
	} {
		t.Run(c.name, func(t *testing.T) {
			client := modelTotalsClient(t, c.storePath, c.ledgerPath)
			if code, err := modelTotalsCode(t, client, modelFrom, modelTo); code != connect.CodeUnavailable {
				t.Errorf("ModelTotals with %s: code %v, want %v (err %v)", c.name, code, connect.CodeUnavailable, err)
			}
		})
	}
}
