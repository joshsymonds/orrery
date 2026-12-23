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

// The span TestUsageAccountUse asks for, in unix seconds. It is half-open: a request that starts at accountUseFrom
// counts, and one that starts at accountUseTo does not.
const (
	accountUseFrom int64 = 1_800_000_000
	accountUseTo   int64 = 1_800_001_000
)

// The invented subscription accounts, and the billed account that names accountUseSeatMetered. accountUseSubB has no
// request in the span. accountUseCaller is an account id no stored account has.
const (
	accountUseSubA        = "synthetic-account-sub-a"
	accountUseSubB        = "synthetic-account-sub-b"
	accountUseBilled      = "synthetic-account-billed"
	accountUseSeatForward = "synthetic-seat-forward"
	accountUseSeatMetered = "synthetic-seat-metered"
	accountUseCaller      = "synthetic-caller-uuid"
)

// The invented directories. accountUseDirThree has one request, made with no Claude session.
const (
	accountUseDirOne    = "/synthetic/work/one"
	accountUseDirOneAPI = "/synthetic/work/one/api"
	accountUseDirTwo    = "/synthetic/work/two"
	accountUseDirThree  = "/synthetic/work/three"
)

// The invented Claude sessions. The engine ones belong to an engine session, and the pane ones to a pane. The late
// engine session has its requests only outside the span or in flight. The stray session made one request before the
// span, for accountUseSubB. The no-session one made a request for accountUseCaller, and no orrery session carries it.
const (
	accountUseClaudeEngineOne   = "synthetic-claude-engine-one"
	accountUseClaudePaneTwo     = "synthetic-claude-pane-two"
	accountUseClaudeEngineThree = "synthetic-claude-engine-three"
	accountUseClaudePaneFour    = "synthetic-claude-pane-four"
	accountUseClaudeEngineLate  = "synthetic-claude-engine-late"
	accountUseClaudePaneSeven   = "synthetic-claude-pane-seven"
	accountUseClaudeStray       = "synthetic-claude-stray"
	accountUseClaudeNoSession   = "synthetic-claude-no-session"
)

// accountUseRequest is one invented request the account use test ledger holds. A request that is not done is in
// flight: it is never finished.
type accountUseRequest struct {
	seat, account, directory, claude string
	startedAt                        int64
	done                             bool
}

// accountUseRequests returns the invented requests. Inside the span, subscription account A has requests in two
// directories and one in a third with no session, and a request whose seat is billed counts for the billed account
// instead, whatever its account names. Outside the span, or in flight, there are requests that must not count.
func accountUseRequests() []accountUseRequest {
	return []accountUseRequest{
		{seat: accountUseSeatForward, account: accountUseSubA, directory: accountUseDirOne,
			claude: accountUseClaudeEngineOne, startedAt: accountUseFrom + 100, done: true},
		{seat: accountUseSeatForward, account: accountUseSubA, directory: accountUseDirOne,
			claude: accountUseClaudeEngineOne, startedAt: accountUseFrom + 200, done: true},
		{seat: accountUseSeatForward, account: accountUseSubA, directory: accountUseDirOne,
			claude: accountUseClaudePaneTwo, startedAt: accountUseFrom + 300, done: true},
		{seat: accountUseSeatForward, account: accountUseSubA, directory: accountUseDirOneAPI,
			claude: accountUseClaudePaneTwo, startedAt: accountUseFrom + 400, done: true},
		{seat: accountUseSeatMetered, account: accountUseSubA, directory: accountUseDirTwo,
			claude: accountUseClaudeEngineThree, startedAt: accountUseFrom + 500, done: true},
		{seat: accountUseSeatMetered, account: "", directory: accountUseDirTwo,
			claude: accountUseClaudeEngineThree, startedAt: accountUseFrom + 600, done: true},
		{seat: accountUseSeatForward, account: "", directory: "",
			claude: accountUseClaudePaneFour, startedAt: accountUseFrom + 700, done: true},
		{seat: accountUseSeatForward, account: accountUseCaller, directory: accountUseDirTwo,
			claude: accountUseClaudeNoSession, startedAt: accountUseFrom + 800, done: true},
		{seat: accountUseSeatForward, account: accountUseSubA, directory: accountUseDirThree,
			claude: "", startedAt: accountUseFrom + 900, done: true},
		{seat: accountUseSeatForward, account: accountUseSubA, directory: accountUseDirOne,
			claude: accountUseClaudeEngineLate, startedAt: accountUseFrom - 1, done: true},
		{seat: accountUseSeatForward, account: accountUseSubB, directory: accountUseDirOne,
			claude: accountUseClaudeStray, startedAt: accountUseFrom - 1, done: true},
		{seat: accountUseSeatForward, account: accountUseSubA, directory: accountUseDirOne,
			claude: accountUseClaudePaneSeven, startedAt: accountUseTo, done: true},
		{seat: accountUseSeatForward, account: accountUseSubA, directory: accountUseDirOne,
			claude: accountUseClaudeEngineLate, startedAt: accountUseFrom + 950},
	}
}

// seedAccountUseLedger writes accountUseRequests into a new ledger beside the store at storePath, and returns its path.
func seedAccountUseLedger(t *testing.T, storePath string) string {
	t.Helper()
	path := ledger.Path(storePath)
	l, err := ledger.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	for _, r := range accountUseRequests() {
		start := ledger.Start{
			Account: r.account, Seat: r.seat, Context: usageContext, RequestedModel: usageRequested,
			ClaudeSession: r.claude, AgentID: "synthetic-agent-id", AgentType: usageAgentOne,
			Directory: r.directory, StartedAt: r.startedAt,
		}
		id := startRequest(t, l, start)
		if !r.done {
			continue
		}
		if err = l.Finish(t.Context(), id, ledger.Finish{
			CompletedAt: r.startedAt + 5, ResolvedModel: usageModelOne, InputTokens: 1,
		}); err != nil {
			t.Fatalf("Finish: %v", err)
		}
	}
	if err = l.Close(); err != nil {
		t.Fatalf("Close ledger: %v", err)
	}
	return path
}

// seedAccountUseStore writes the stored accounts and the orrery sessions the account use test reads into the store at
// storePath. Subscription accounts A and B hold a token, and the billed
// account names accountUseSeatMetered and holds none.
func seedAccountUseStore(t *testing.T, storePath string) {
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
	accounts := []struct{ id, kind, seat string }{
		{accountUseSubA, "subscription", ""},
		{accountUseSubB, "subscription", ""},
		{accountUseBilled, "billed", accountUseSeatMetered},
	}
	for _, a := range accounts {
		execStoreRow(t, raw, `INSERT INTO llm_accounts
			(id, name, provider, plan, token, fingerprint, created, kind, seat)
			VALUES ($1, $2, 'synthetic-provider', '', $3, '', 1700000000, $4, $5)`,
			a.id, a.id, a.id+"-token", a.kind, a.seat)
	}
	sessions := []struct{ id, kind, claude string }{
		{"account-engine-one", store.KindEngine, accountUseClaudeEngineOne},
		{"account-pane-two", "", accountUseClaudePaneTwo},
		{"account-engine-three", store.KindEngine, accountUseClaudeEngineThree},
		{"account-pane-four", "", accountUseClaudePaneFour},
		{"account-engine-late", store.KindEngine, accountUseClaudeEngineLate},
		{"account-pane-seven", "", accountUseClaudePaneSeven},
	}
	for _, s := range sessions {
		execStoreRow(
			t,
			raw,
			`INSERT INTO sessions (id, server, pane, kind, claude_session) VALUES ($1, '', '', $2, $3)`,
			s.id,
			s.kind,
			s.claude,
		)
	}
}

// wantAccountUses returns the use the account use test expects in the span: the accounts in account id order, with
// the directories each ran in and its sessions in each.
func wantAccountUses() []*orreryv1.UsageAccountUse {
	return []*orreryv1.UsageAccountUse{
		{
			// The caller's own login and the account nothing stores both run on none.
			Account: "",
			Directories: []*orreryv1.UsageAccountDirectory{
				{Directory: "", Sessions: 1},
				{Directory: accountUseDirTwo, Sessions: 1},
			},
		},
		{
			// The billed account names the metered seat, so its two requests count for it, whatever their account.
			Account: accountUseBilled,
			Directories: []*orreryv1.UsageAccountDirectory{
				{Directory: accountUseDirTwo, Sessions: 1},
			},
		},
		{
			// The late engine session's requests are outside the span or in flight, so it is not counted. The request at
			// the span's end is not counted, so its pane session is not either. The request with no Claude session is in
			// its directory but counts toward no session.
			Account: accountUseSubA,
			Directories: []*orreryv1.UsageAccountDirectory{
				{Directory: accountUseDirOne, Sessions: 2},
				{Directory: accountUseDirOneAPI, Sessions: 1},
				{Directory: accountUseDirThree, Sessions: 0},
			},
		},
	}
}

// accountUseClient serves the Usage API over the store at storePath and the ledger at ledgerPath. A nil ledger path
// serves no ledger, and a nil store path serves no store.
func accountUseClient(t *testing.T, storePath, ledgerPath string) orreryv1connect.UsageClient {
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

// accountUseSpan asks the Usage API for the accounts that ran over [from, to) and returns what it answers. It fails the
// test on any error.
func accountUseSpan(t *testing.T, client orreryv1connect.UsageClient, from, to int64) []*orreryv1.UsageAccountUse {
	t.Helper()
	req := connect.NewRequest(&orreryv1.UsageAccountUseRequest{From: from, To: to})
	resp, err := client.AccountUse(t.Context(), req)
	if err != nil {
		t.Fatalf("AccountUse(%d, %d): %v", from, to, err)
	}
	return resp.Msg.GetAccounts()
}

// requireAccountUses fails the test unless got holds the accounts of want, in order.
func requireAccountUses(t *testing.T, got, want []*orreryv1.UsageAccountUse) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("accounts: got %d, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Errorf("accounts[%d] = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestUsageAccountUse(t *testing.T) {
	ctx := t.Context()
	storePath := filepath.Join(t.TempDir(), "orrery.db")
	seedAccountUseStore(t, storePath)
	ledgerPath := seedAccountUseLedger(t, storePath)
	client := accountUseClient(t, storePath, ledgerPath)

	t.Run("accounts over the half-open span", func(t *testing.T) {
		got := accountUseSpan(t, client, accountUseFrom, accountUseTo)
		for _, use := range got {
			t.Logf("account %q: directories %v", use.GetAccount(), use.GetDirectories())
		}
		requireAccountUses(t, got, wantAccountUses())
	})

	t.Run("query plan", func(t *testing.T) {
		plan := startedAtPlanOf(t, ledgerPath, ledger.AccountUseQuery, accountUseFrom, accountUseTo)
		requireStartedAtPlan(t, plan)
	})

	t.Run("span ending before it starts", func(t *testing.T) {
		_, err := client.AccountUse(ctx, connect.NewRequest(&orreryv1.UsageAccountUseRequest{
			From: accountUseTo, To: accountUseFrom,
		}))
		if code := connect.CodeOf(err); code != connect.CodeInvalidArgument {
			t.Errorf("AccountUse with to < from: code %v, want %v (err %v)", code, connect.CodeInvalidArgument, err)
		}
	})

	t.Run("absent ledger reads empty", func(t *testing.T) {
		absent := accountUseClient(t, storePath, filepath.Join(t.TempDir(), "absent.db"))
		if got := accountUseSpan(t, absent, accountUseFrom, accountUseTo); len(got) != 0 {
			t.Errorf("accounts = %d, want none", len(got))
		}
	})

	t.Run("no ledger", func(t *testing.T) {
		req := connect.NewRequest(&orreryv1.UsageAccountUseRequest{From: accountUseFrom, To: accountUseTo})
		_, err := accountUseClient(t, storePath, "").AccountUse(ctx, req)
		if code := connect.CodeOf(err); code != connect.CodeUnavailable {
			t.Errorf("AccountUse with no ledger: code %v, want %v (err %v)", code, connect.CodeUnavailable, err)
		}
	})

	t.Run("no store", func(t *testing.T) {
		req := connect.NewRequest(&orreryv1.UsageAccountUseRequest{From: accountUseFrom, To: accountUseTo})
		_, err := accountUseClient(t, "", ledgerPath).AccountUse(ctx, req)
		if code := connect.CodeOf(err); code != connect.CodeUnavailable {
			t.Errorf("AccountUse with no store: code %v, want %v (err %v)", code, connect.CodeUnavailable, err)
		}
	})
}
