package server_test

import (
	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"path/filepath"
	"testing"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

// The invented billed account and subscription account the session account tests store, and the seats they name.
// sessionAccountCaller is an account id no stored account has.
const (
	sessionAccountBilled = "synthetic-account-session-billed"
	sessionAccountSub    = "synthetic-account-session-sub"
	sessionAccountSeat   = "synthetic-seat-session-billed"
	sessionAccountFwd    = "synthetic-seat-session-forward"
	sessionAccountCaller = "synthetic-caller-session"
)

// accountTotalRequest is one invented request the session account tests ledger holds: a request claude made on seat, as
// account, for model and agent, with the billed and list costs given. A request that is not done is in flight, so it is
// never finished.
type accountTotalRequest struct {
	claude, seat, account, model, agent string
	billed, list                        int64
	done                                bool
}

// sessionAccountRequests returns the invented requests of usageClaudeA, which is orrery-1. Its requests ran on a billed
// account, on a subscription account, and on none, so its session moved accounts. A request the billed seat carries
// counts for the billed account whatever account its row names. The in-flight request must not count.
func sessionAccountRequests() []accountTotalRequest {
	return []accountTotalRequest{
		{claude: usageClaudeA, seat: sessionAccountSeat, account: "", model: usageModelOne, agent: usageAgentOne,
			billed: 100, list: 200, done: true},
		{claude: usageClaudeA, seat: sessionAccountSeat, account: sessionAccountSub, model: usageModelOne,
			agent: usageAgentOne, billed: 10, list: 20, done: true},
		{claude: usageClaudeA, seat: sessionAccountFwd, account: sessionAccountSub, model: usageModelOne,
			agent: usageAgentOne, billed: 1000, list: 2000, done: true},
		{claude: usageClaudeA, seat: sessionAccountFwd, account: "", model: usageModelOne, agent: usageAgentOne,
			billed: 5, list: 5, done: true},
		{claude: usageClaudeA, seat: sessionAccountFwd, account: sessionAccountSub, model: usageModelTwo,
			agent: usageAgentTwo, billed: 7, list: 7, done: true},
		{claude: usageClaudeA, seat: sessionAccountFwd, account: sessionAccountCaller, model: usageModelOne,
			agent: usageAgentOne, billed: 3, list: 3, done: true},
		{claude: usageClaudeA, seat: sessionAccountFwd, account: sessionAccountSub, model: usageModelOne,
			agent: usageAgentOne, billed: 4000, list: 4000},
	}
}

// epicAccountRequests returns the invented requests of the two step sessions of usageEpicSteered. usageClaudeStepA's
// requests ran on the billed account, on the subscription account and on none. usageClaudeStepB's ran on the
// subscription account.
func epicAccountRequests() []accountTotalRequest {
	return []accountTotalRequest{
		{claude: usageClaudeStepA, seat: sessionAccountSeat, account: "", model: usageModelOne, agent: usageAgentOne,
			billed: 5, list: 9, done: true},
		{claude: usageClaudeStepA, seat: sessionAccountFwd, account: sessionAccountSub, model: usageModelOne,
			agent: usageAgentOne, billed: 7, list: 11, done: true},
		{claude: usageClaudeStepA, seat: sessionAccountFwd, account: "", model: usageModelTwo, agent: usageAgentTwo,
			billed: 2, list: 40, done: true},
		{claude: usageClaudeStepA, seat: sessionAccountSeat, account: "", model: usageModelOne, agent: usageAgentOne,
			billed: 900, list: 900},
		{claude: usageClaudeStepB, seat: sessionAccountFwd, account: sessionAccountSub, model: usageModelOne,
			agent: usageAgentOne, billed: 13, list: 17, done: true},
	}
}

// insertSessionAccounts writes the billed account, which names sessionAccountSeat, and the subscription account into
// the store at storePath. The subscription account holds a token, and the billed account holds none.
func insertSessionAccounts(t *testing.T, storePath string) {
	t.Helper()
	raw, err := pgtest.Open(t, storePath)
	if err != nil {
		t.Fatalf("open raw handle: %v", err)
	}
	t.Cleanup(func() {
		if err := raw.Close(); err != nil {
			t.Errorf("close raw handle: %v", err)
		}
	})
	accounts := []struct{ id, kind, seat, token string }{
		{sessionAccountBilled, "billed", sessionAccountSeat, ""},
		{sessionAccountSub, "subscription", "", sessionAccountSub + "-token"},
	}
	for _, a := range accounts {
		execEpicRow(t, raw, `INSERT INTO llm_accounts
			(id, name, provider, plan, token, fingerprint, created, kind, seat)
			VALUES ($1, $2, 'synthetic-provider', '', $3, '', 1700000000, $4, $5)`,
			a.id, a.id, a.token, a.kind, a.seat)
	}
}

// seedSessionAccountLedger writes the requests in requests into a new ledger beside the store at storePath, and returns
// its path. Every request starts at usageStarted and completes at usageDone, and reads one input token.
func seedSessionAccountLedger(t *testing.T, storePath string, requests []accountTotalRequest) string {
	t.Helper()
	path := ledger.Path(storePath)
	l, err := ledger.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	for _, r := range requests {
		start := ledger.Start{
			Account: r.account, Seat: r.seat, Context: usageContext, RequestedModel: usageRequested,
			ClaudeSession: r.claude, AgentID: "synthetic-agent-id", AgentType: r.agent, StartedAt: usageStarted,
		}
		if !r.done {
			startRequest(t, l, start)
			continue
		}
		finishRequest(t, l, start, ledger.Finish{
			CompletedAt: usageDone, ResolvedModel: r.model, InputTokens: 1,
			BilledCostNanoUSD: new(r.billed), ListCostNanoUSD: new(r.list),
		})
	}
	if err = l.Close(); err != nil {
		t.Fatalf("Close ledger: %v", err)
	}
	return path
}

// wantSessionAccountTotals returns the totals of orrery-1, in account, model then agent type order. The billed account
// holds the two requests on its seat, whatever their rows name. The subscription account holds one request for each
// model, and none holds the two requests on the forward seat that name no billed account and no stored one. The
// in-flight request is not counted.
func wantSessionAccountTotals() []*orreryv1.UsageSessionTotal {
	return []*orreryv1.UsageSessionTotal{
		{
			Account: "", Model: usageModelOne, AgentType: usageAgentOne, Requests: 2, InputTokens: 2,
			BilledCostNanoUsd: 8, ListCostNanoUsd: 8,
		},
		{
			Account: sessionAccountBilled, Model: usageModelOne, AgentType: usageAgentOne, Requests: 2, InputTokens: 2,
			BilledCostNanoUsd: 110, ListCostNanoUsd: 220,
		},
		{
			Account: sessionAccountSub, Model: usageModelOne, AgentType: usageAgentOne, Requests: 1, InputTokens: 1,
			BilledCostNanoUsd: 1000, ListCostNanoUsd: 2000,
		},
		{
			Account: sessionAccountSub, Model: usageModelTwo, AgentType: usageAgentTwo, Requests: 1, InputTokens: 1,
			BilledCostNanoUsd: 7, ListCostNanoUsd: 7,
		},
	}
}

// wantEpicAccountSessions returns the sessions of usageEpicSteered that have requests, each with its totals by account.
// usageStepA's request on the billed seat that names no account counts for the billed account, and its in-flight
// request does not count at all.
func wantEpicAccountSessions() []*orreryv1.UsageEpicSession {
	return []*orreryv1.UsageEpicSession{
		{
			Session: usageStepA,
			Totals: []*orreryv1.UsageSessionTotal{
				{
					Account: "", Model: usageModelTwo, AgentType: usageAgentTwo, Requests: 1, InputTokens: 1,
					BilledCostNanoUsd: 2, ListCostNanoUsd: 40,
				},
				{
					Account: sessionAccountBilled, Model: usageModelOne, AgentType: usageAgentOne, Requests: 1,
					InputTokens: 1, BilledCostNanoUsd: 5, ListCostNanoUsd: 9,
				},
				{
					Account: sessionAccountSub, Model: usageModelOne, AgentType: usageAgentOne, Requests: 1,
					InputTokens: 1, BilledCostNanoUsd: 7, ListCostNanoUsd: 11,
				},
			},
		},
		{
			Session: usageStepB,
			Totals: []*orreryv1.UsageSessionTotal{
				{
					Account: sessionAccountSub, Model: usageModelOne, AgentType: usageAgentOne, Requests: 1,
					InputTokens: 1, BilledCostNanoUsd: 13, ListCostNanoUsd: 17,
				},
			},
		},
	}
}

func TestUsageSessionAccount(t *testing.T) {
	sessionStore := filepath.Join(t.TempDir(), "orrery.db")
	seedUsageSessions(t, sessionStore)
	insertSessionAccounts(t, sessionStore)
	sessionLedger := seedSessionAccountLedger(t, sessionStore, sessionAccountRequests())
	sessionClient := usageClient(t, server.Config{
		Sessions: store.NewReader(sessionStore),
		Ledger:   ledger.NewReader(sessionLedger),
	})

	epicStore := filepath.Join(t.TempDir(), "orrery.db")
	seedEpicStore(t, epicStore)
	insertSessionAccounts(t, epicStore)
	epicLedger := seedSessionAccountLedger(t, epicStore, epicAccountRequests())
	epicClient := usageClient(t, server.Config{
		Sessions: store.NewReader(epicStore),
		Ledger:   ledger.NewReader(epicLedger),
	})

	t.Run("SessionTotals answers each request's account, and a session that moved accounts a row for each",
		func(t *testing.T) {
			requireTotals(t, sessionTotals(t, sessionClient, "orrery-1"), wantSessionAccountTotals())
		})
	t.Run("EpicTotals answers each step's rows with the account each request ran on", func(t *testing.T) {
		requireEpicSessions(t, epicTotals(t, epicClient, usageEpicSteered), wantEpicAccountSessions())
	})
	t.Run("query plan of SessionTotals searches requests through the session index", func(t *testing.T) {
		requireIndexedPlan(t, queryPlanOf(t, sessionLedger, usageClaudeA))
	})
	t.Run("query plan of EpicTotals searches requests through the session index", func(t *testing.T) {
		plan := epicQueryPlanOf(t, epicLedger, []string{usageClaudeSteerer, usageClaudeStepA, usageClaudeStepB})
		requireIndexedPlan(t, plan)
	})
}
