package server_test

import (
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/server"
)

// The synthetic span TestUsageDirectoryTotals asks for, in unix seconds. The span is half-open: a request that starts
// at directoryFrom counts, and one that starts at directoryTo does not. The directories are invented.
const (
	directoryFrom int64 = 1_800_000_100
	directoryTo   int64 = 1_800_000_200
	directoryA          = "synthetic-dir-a"
	directoryB          = "synthetic-dir-b"
	directoryC          = "synthetic-dir-c"
)

// directoryRequest is one invented request the directory test ledger holds. A nil cost is unknown. A request that is
// not done is in flight: it is never finished, so it has no completion, tokens or costs.
type directoryRequest struct {
	startedAt                            int64
	directory                            string
	input, output, cacheRead, cacheWrite int64
	billed, list                         *int64
	done                                 bool
}

// directoryCost returns a pointer to the cost v, for a directoryRequest.
func directoryCost(v int64) *int64 {
	return &v
}

// directoryRequests returns the invented requests. Directory A has one request before the span, one at its start, one
// inside it with an unknown list cost, one at its last second with an unknown billed cost, one at its end, and one in
// flight. Directory C has only an in-flight request. The request with no directory and directory B's requests are
// inside the span, and B's first has both costs unknown.
func directoryRequests() []directoryRequest {
	return []directoryRequest{
		{startedAt: directoryFrom - 1, directory: directoryA, input: 1000, output: 1000, cacheRead: 1000,
			cacheWrite: 1000, billed: directoryCost(1000), list: directoryCost(1000), done: true},
		{startedAt: directoryFrom, directory: directoryA, input: 10, output: 1, cacheRead: 100, cacheWrite: 1000,
			billed: directoryCost(5), list: directoryCost(5), done: true},
		{startedAt: 1_800_000_150, directory: directoryA, input: 20, output: 2, cacheRead: 200, cacheWrite: 2000,
			billed: directoryCost(6), done: true},
		{startedAt: directoryTo - 1, directory: directoryA, input: 30, output: 3, cacheRead: 300, cacheWrite: 3000,
			list: directoryCost(7), done: true},
		{startedAt: directoryTo, directory: directoryA, input: 5000, output: 5000, cacheRead: 5000, cacheWrite: 5000,
			billed: directoryCost(5000), list: directoryCost(5000), done: true},
		{startedAt: 1_800_000_160, directory: directoryA},
		{startedAt: 1_800_000_130, directory: directoryC},
		{startedAt: 1_800_000_120, directory: "", input: 40, output: 4, cacheRead: 400, cacheWrite: 4000,
			billed: directoryCost(8), list: directoryCost(8), done: true},
		{startedAt: 1_800_000_110, directory: directoryB, input: 60, output: 6, cacheRead: 600, cacheWrite: 6000,
			done: true},
		{startedAt: 1_800_000_180, directory: directoryB, input: 50, output: 5, cacheRead: 500, cacheWrite: 5000,
			billed: directoryCost(9), list: directoryCost(9), done: true},
	}
}

// seedDirectoryLedger writes directoryRequests into a new ledger at path through its writer, and closes the writer.
func seedDirectoryLedger(t *testing.T, path string) {
	t.Helper()
	ctx := t.Context()
	l, err := ledger.Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for _, r := range directoryRequests() {
		id, err := l.Start(ctx, ledger.Start{Directory: r.directory, StartedAt: r.startedAt})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if !r.done {
			continue
		}
		finish := ledger.Finish{
			CompletedAt:       r.startedAt + 5,
			ResolvedModel:     "synthetic-model",
			InputTokens:       r.input,
			OutputTokens:      r.output,
			CacheReadTokens:   r.cacheRead,
			CacheWriteTokens:  r.cacheWrite,
			BilledCostNanoUSD: r.billed,
			ListCostNanoUSD:   r.list,
		}
		if err := l.Finish(ctx, id, finish); err != nil {
			t.Fatalf("Finish: %v", err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// startedAtPlanOf returns the detail of each line of the query plan of query, run with args on the ledger file at
// ledgerPath. It fails the test when the plan cannot be read.
func startedAtPlanOf(t *testing.T, ledgerPath, query string, args ...any) []string {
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
	rows, err := db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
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

// requireStartedAtPlan fails the test when a line of plan scans requests in full, or when no line searches requests
// through requests_started_at, the index a span read is bounded by.
func requireStartedAtPlan(t *testing.T, plan []string) {
	t.Helper()
	var searched bool
	for _, detail := range plan {
		if fullScanOfRequests(detail) {
			t.Errorf("query plan scans requests in full: %q", detail)
		}
		if strings.Contains(detail, "requests_started_at") {
			searched = true
		}
	}
	if !searched {
		t.Errorf("query plan does not read through requests_started_at: %v", plan)
	}
}

func TestUsageDirectoryTotals(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ledger.db")
	seedDirectoryLedger(t, path)
	usage := usageClient(t, server.Config{Ledger: ledger.NewReader(path)})

	t.Run("directories over the half-open window", func(t *testing.T) {
		got, err := usage.DirectoryTotals(ctx, connect.NewRequest(&orreryv1.UsageDirectoryTotalsRequest{
			From: directoryFrom, To: directoryTo,
		}))
		if err != nil {
			t.Fatalf("DirectoryTotals: %v", err)
		}
		for _, total := range got.Msg.GetDirectories() {
			t.Logf("directory %q: %v", total.GetDirectory(), total)
		}
		want := []*orreryv1.UsageDirectoryTotal{
			{
				Directory: "", Requests: 1, InputTokens: 40, OutputTokens: 4, CacheReadTokens: 400,
				CacheWriteTokens: 4000, BilledCostNanoUsd: 8, UnknownCostRequests: 0,
			},
			{
				Directory: directoryA, Requests: 3, InputTokens: 60, OutputTokens: 6, CacheReadTokens: 600,
				CacheWriteTokens: 6000, BilledCostNanoUsd: 11, UnknownCostRequests: 2,
			},
			{
				Directory: directoryB, Requests: 2, InputTokens: 110, OutputTokens: 11, CacheReadTokens: 1100,
				CacheWriteTokens: 11000, BilledCostNanoUsd: 9, UnknownCostRequests: 1,
			},
		}
		if !slices.EqualFunc(got.Msg.GetDirectories(), want, func(a, b *orreryv1.UsageDirectoryTotal) bool {
			return proto.Equal(a, b)
		}) {
			t.Errorf("directories = %v, want %v", got.Msg.GetDirectories(), want)
		}
	})

	t.Run("query plan", func(t *testing.T) {
		plan := startedAtPlanOf(t, path, ledger.DirectoryTotalsQuery, directoryFrom, directoryTo)
		requireStartedAtPlan(t, plan)
	})

	t.Run("window ending before it starts", func(t *testing.T) {
		_, err := usage.DirectoryTotals(ctx, connect.NewRequest(&orreryv1.UsageDirectoryTotalsRequest{
			From: directoryTo, To: directoryFrom,
		}))
		if code := connect.CodeOf(err); code != connect.CodeInvalidArgument {
			t.Errorf("DirectoryTotals with to < from: code %v, want %v (err %v)",
				code, connect.CodeInvalidArgument, err)
		}
	})

	t.Run("absent ledger reads empty", func(t *testing.T) {
		absent := usageClient(t, server.Config{Ledger: ledger.NewReader(filepath.Join(t.TempDir(), "absent.db"))})
		got, err := absent.DirectoryTotals(ctx, connect.NewRequest(&orreryv1.UsageDirectoryTotalsRequest{
			From: directoryFrom, To: directoryTo,
		}))
		if err != nil {
			t.Fatalf("DirectoryTotals: %v", err)
		}
		if n := len(got.Msg.GetDirectories()); n != 0 {
			t.Errorf("directories = %d, want none", n)
		}
	})

	t.Run("no ledger", func(t *testing.T) {
		unavailable := usageClient(t, server.Config{})
		_, err := unavailable.DirectoryTotals(ctx, connect.NewRequest(&orreryv1.UsageDirectoryTotalsRequest{
			From: directoryFrom, To: directoryTo,
		}))
		if code := connect.CodeOf(err); code != connect.CodeUnavailable {
			t.Errorf("DirectoryTotals with no ledger: code %v, want %v (err %v)", code, connect.CodeUnavailable, err)
		}
	})
}
