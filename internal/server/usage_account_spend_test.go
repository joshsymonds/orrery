package server_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// execStoreRow runs one insert of an invented row on raw, and fails the test on error.
func execStoreRow(t *testing.T, raw *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := pgtest.ExecContext(t.Context(), raw, query, args...); err != nil {
		t.Fatalf("insert row: %v", err)
	}
}

// The end the account spend test asks its windows before, in unix seconds, and the spans they reach back. Each window
// is half-open: a request that starts at a window's start counts, and one that starts at the end does not.
const (
	accountSpendTo    int64 = 1_800_000_000
	accountSpendDay   int64 = 24 * 60 * 60
	accountSpendWeek        = 7 * accountSpendDay
	accountSpendMonth       = 31 * accountSpendDay
)

// The invented billed accounts, each naming the seat its name carries, and the subscription account.
// accountSpendBilledC names a seat with no request. accountSpendCaller is an id no stored account has.
const (
	accountSpendBilledA = "synthetic-account-billed-a"
	accountSpendBilledB = "synthetic-account-billed-b"
	accountSpendBilledC = "synthetic-account-billed-c"
	accountSpendSub     = "synthetic-account-sub"
	accountSpendCaller  = "synthetic-caller-uuid"
	accountSpendSeatA   = "synthetic-seat-a"
	accountSpendSeatB   = "synthetic-seat-b"
	accountSpendSeatC   = "synthetic-seat-c"
	accountSpendSeatFwd = "synthetic-seat-forward"
)

// accountSpendRequest is one invented request the account spend test ledger holds. A nil cost is unknown. A request
// that is not done is in flight: it is never finished, so it has no completion and no costs.
type accountSpendRequest struct {
	seat, account string
	startedAt     int64
	billed, list  *int64
	done          bool
}

// accountSpendRequests returns the invented requests. Seat A's rows name no account, as rows written before its billed
// account was stored do, except where noted. Each window's edges and the end are among them, and so are the requests
// that must not count: the ones before the 31 days, at the end and in flight.
func accountSpendRequests() []accountSpendRequest {
	to := accountSpendTo
	return []accountSpendRequest{
		{seat: accountSpendSeatA, startedAt: to - 1, billed: new(int64(100)), list: new(int64(100)), done: true},
		{seat: accountSpendSeatA, startedAt: to - accountSpendDay,
			billed: new(int64(1000)), list: new(int64(1000)), done: true},
		{seat: accountSpendSeatA, startedAt: to - accountSpendDay - 1,
			billed: new(int64(10000)), list: new(int64(10000)), done: true},
		{seat: accountSpendSeatA, account: accountSpendCaller, startedAt: to - accountSpendWeek,
			billed: new(int64(100000)), list: new(int64(100000)), done: true},
		{seat: accountSpendSeatA, startedAt: to - accountSpendWeek - 1,
			billed: new(int64(1000000)), list: new(int64(1000000)), done: true},
		{seat: accountSpendSeatA, startedAt: to - accountSpendMonth, billed: nil, list: new(int64(5)), done: true},
		{seat: accountSpendSeatA, startedAt: to - accountSpendMonth - 1,
			billed: new(int64(9999999)), list: new(int64(9999999)), done: true},
		{seat: accountSpendSeatA, startedAt: to, billed: new(int64(77)), list: new(int64(77)), done: true},
		{seat: accountSpendSeatA, startedAt: to - 2, billed: new(int64(50)), list: nil, done: true},
		{seat: accountSpendSeatA, startedAt: to - 3, billed: new(int64(4000)), list: new(int64(4000))},
		// The seat is billed A's, so this request counts for A although its row names a subscription account.
		{seat: accountSpendSeatA, account: accountSpendSub, startedAt: to - 4,
			billed: new(int64(200)), list: new(int64(200)), done: true},
		{seat: accountSpendSeatB, startedAt: to - 5, billed: new(int64(4)), list: new(int64(4)), done: true},
		// No billed account names the forward seat, so its requests belong to no entry.
		{seat: accountSpendSeatFwd, account: accountSpendSub, startedAt: to - 1,
			billed: new(int64(999)), list: new(int64(999)), done: true},
		{seat: accountSpendSeatFwd, startedAt: to - 1, billed: new(int64(888)), list: new(int64(888)), done: true},
	}
}

// seedAccountSpendStore writes the stored accounts the account spend test reads into the store at storePath. The three
// billed accounts each name their seat and hold no token. The subscription account holds one.
func seedAccountSpendStore(t *testing.T, storePath string) {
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
	accounts := []struct{ id, kind, seat, token string }{
		{accountSpendBilledA, "billed", accountSpendSeatA, ""},
		{accountSpendBilledB, "billed", accountSpendSeatB, ""},
		{accountSpendBilledC, "billed", accountSpendSeatC, ""},
		{accountSpendSub, "subscription", "", accountSpendSub + "-token"},
	}
	for _, a := range accounts {
		execStoreRow(t, raw, `INSERT INTO llm_accounts
			(id, name, provider, plan, token, fingerprint, created, kind, seat)
			VALUES ($1, $2, 'synthetic-provider', '', $3, '', 1700000000, $4, $5)`,
			a.id, a.id, a.token, a.kind, a.seat)
	}
}

// seedAccountSpendLedger writes accountSpendRequests into a new ledger beside the store at storePath, and returns its
// path.
func seedAccountSpendLedger(t *testing.T, storePath string) string {
	t.Helper()
	path := ledger.Path(storePath)
	l, err := ledger.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	for _, r := range accountSpendRequests() {
		start := ledger.Start{Account: r.account, Seat: r.seat, StartedAt: r.startedAt}
		if !r.done {
			startRequest(t, l, start)
			continue
		}
		finishRequest(t, l, start, ledger.Finish{
			CompletedAt: r.startedAt + 5, ResolvedModel: usageModelOne,
			BilledCostNanoUSD: r.billed, ListCostNanoUSD: r.list,
		})
	}
	if err = l.Close(); err != nil {
		t.Fatalf("Close ledger: %v", err)
	}
	return path
}

// wantAccountSpend returns the spend the account spend test expects at accountSpendTo, one for each billed account in
// account id order. Seat A's 1-day spend is its requests from the last day, its 7-day spend its requests from the last
// week, and its 31-day spend adds the requests from the last 31 days. Two of those 31-day requests have an unknown cost.
func wantAccountSpend() []*orreryv1.UsageAccountSpend {
	return []*orreryv1.UsageAccountSpend{
		{
			Account:                 accountSpendBilledA,
			Billed_1DNanoUsd:        100 + 1000 + 50 + 200,
			Billed_7DNanoUsd:        100 + 1000 + 50 + 200 + 10000 + 100000,
			Billed_31DNanoUsd:       100 + 1000 + 50 + 200 + 10000 + 100000 + 1000000,
			UnknownCostRequests_31D: 2,
		},
		{
			Account:           accountSpendBilledB,
			Billed_1DNanoUsd:  4,
			Billed_7DNanoUsd:  4,
			Billed_31DNanoUsd: 4,
		},
		{Account: accountSpendBilledC},
	}
}

// accountSpendClient serves the Usage API over the store at storePath and the ledger at ledgerPath. A nil ledger path
// serves no ledger, and a nil store path serves no store.
func accountSpendClient(t *testing.T, storePath, ledgerPath string) orreryv1connect.UsageClient {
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

// accountSpendAt asks the Usage API for the billed accounts' spend at the end to, and returns what it answers. It fails
// the test on any error.
func accountSpendAt(t *testing.T, client orreryv1connect.UsageClient, to int64) []*orreryv1.UsageAccountSpend {
	t.Helper()
	req := connect.NewRequest(&orreryv1.UsageAccountSpendRequest{To: to})
	resp, err := client.AccountSpend(t.Context(), req)
	if err != nil {
		t.Fatalf("AccountSpend(%d): %v", to, err)
	}
	return resp.Msg.GetAccounts()
}

// requireAccountSpend fails the test unless got holds the spend of want, in order.
func requireAccountSpend(t *testing.T, got, want []*orreryv1.UsageAccountSpend) {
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

// accountSpendPlanOf returns the detail of each line of the query plan of ledger.AccountSpendQuery for the three seats
// of the test, read from the ledger file at ledgerPath.
func accountSpendPlanOf(t *testing.T, ledgerPath string) []string {
	t.Helper()
	db, err := sql.Open("sqlite3", ledgerPath)
	if err != nil {
		t.Fatalf("open ledger for EXPLAIN QUERY PLAN: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close ledger: %v", err)
		}
	})
	args := []any{
		accountSpendTo - accountSpendDay, accountSpendTo - accountSpendWeek,
		accountSpendSeatA, accountSpendSeatB, accountSpendSeatC,
		accountSpendTo - accountSpendMonth, accountSpendTo,
	}
	rows, err := db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+ledger.AccountSpendQuery(3), args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Errorf("close EXPLAIN QUERY PLAN rows: %v", err)
		}
	}()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatalf("scan EXPLAIN QUERY PLAN: %v", err)
		}
		t.Logf("plan: %s", detail)
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read EXPLAIN QUERY PLAN: %v", err)
	}
	if len(plan) == 0 {
		t.Fatal("EXPLAIN QUERY PLAN returned no rows")
	}
	return plan
}

// requireAccountSpendPlan fails the test when a line of plan scans requests in full, or when no line searches requests
// through requests_seat_started_at, the index the seat spend is read by.
func requireAccountSpendPlan(t *testing.T, plan []string) {
	t.Helper()
	var searched bool
	for _, detail := range plan {
		if fullScanOfRequests(detail) {
			t.Errorf("query plan scans requests in full: %q", detail)
		}
		if strings.Contains(detail, "requests_seat_started_at") {
			searched = true
		}
	}
	if !searched {
		t.Errorf("query plan does not read through requests_seat_started_at: %v", plan)
	}
}

// wantAccountSpendEmpty returns the spend the test expects when no request is read: each billed account with zeros.
func wantAccountSpendEmpty() []*orreryv1.UsageAccountSpend {
	return []*orreryv1.UsageAccountSpend{
		{Account: accountSpendBilledA},
		{Account: accountSpendBilledB},
		{Account: accountSpendBilledC},
	}
}

func TestUsageAccountSpend(t *testing.T) {
	ctx := t.Context()
	storePath := filepath.Join(t.TempDir(), "orrery.db")
	seedAccountSpendStore(t, storePath)
	ledgerPath := seedAccountSpendLedger(t, storePath)
	client := accountSpendClient(t, storePath, ledgerPath)

	t.Run("each billed account answers its seat's spend over the three windows", func(t *testing.T) {
		requireAccountSpend(t, accountSpendAt(t, client, accountSpendTo), wantAccountSpend())
	})
	t.Run("a subscription account has no entry", func(t *testing.T) {
		for _, a := range accountSpendAt(t, client, accountSpendTo) {
			if a.GetAccount() == accountSpendSub {
				t.Errorf("AccountSpend lists subscription account %q, want no entry", a.GetAccount())
			}
		}
	})
	t.Run("query plan reads the seat index without scanning requests", func(t *testing.T) {
		requireAccountSpendPlan(t, accountSpendPlanOf(t, ledgerPath))
	})
	t.Run("an absent ledger answers each billed account zeros", func(t *testing.T) {
		absent := accountSpendClient(t, storePath, filepath.Join(t.TempDir(), "absent.db"))
		requireAccountSpend(t, accountSpendAt(t, absent, accountSpendTo), wantAccountSpendEmpty())
	})
	t.Run("no ledger answers unavailable", func(t *testing.T) {
		noLedger := accountSpendClient(t, storePath, "")
		_, err := noLedger.AccountSpend(ctx, connect.NewRequest(&orreryv1.UsageAccountSpendRequest{To: accountSpendTo}))
		if code := connect.CodeOf(err); code != connect.CodeUnavailable {
			t.Errorf("AccountSpend with no ledger: code %v, want %v (err %v)", code, connect.CodeUnavailable, err)
		}
	})
	t.Run("no store answers unavailable", func(t *testing.T) {
		noStore := accountSpendClient(t, "", ledgerPath)
		_, err := noStore.AccountSpend(ctx, connect.NewRequest(&orreryv1.UsageAccountSpendRequest{To: accountSpendTo}))
		if code := connect.CodeOf(err); code != connect.CodeUnavailable {
			t.Errorf("AccountSpend with no store: code %v, want %v (err %v)", code, connect.CodeUnavailable, err)
		}
	})
}
