package ledger_test

import (
	"database/sql"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/gateway"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/ratecard"
)

type observedLedger struct {
	path string
	*ledger.Ledger
	*ledger.Reader
}

func observations(t *testing.T) *observedLedger {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l := &observedLedger{path: path, Reader: ledger.NewReader(path)}
	l.reopen(t)
	t.Cleanup(func() {
		if err := l.Close(); err != nil {
			t.Error(err)
		}
	})
	return l
}

func (l *observedLedger) reopen(t *testing.T) {
	t.Helper()
	if l.Ledger != nil {
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	l.Ledger, err = ledger.Open(t.Context(), l.path)
	if err != nil {
		t.Fatal(err)
	}
}

func (l *observedLedger) inventory(t *testing.T) ledger.UsageInventory {
	t.Helper()
	inv, err := l.UsageInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func (l *observedLedger) limit(t *testing.T, host string, at int64, event session.RateLimit) {
	t.Helper()
	if err := l.RecordCodexLimit(
		t.Context(),
		ledger.CodexAccount(host),
		at,
		ledger.NativeClaim(host, event),
	); err != nil {
		t.Fatal(err)
	}
}

func (l *observedLedger) advance(t *testing.T, event session.Usage) {
	t.Helper()
	if err := l.RecordCodex(
		t.Context(),
		ledger.NativeStart("A", ledger.Start{StartedAt: 30}, event),
		event,
	); err != nil {
		t.Fatal(err)
	}
}

func (l *observedLedger) gateway(t *testing.T, src ledger.Attribution) int64 {
	t.Helper()
	ctx := t.Context()
	header := make(http.Header)
	header.Set("X-Codex-Primary-Used-Percent", "36")
	header.Set("X-Codex-Primary-Window-Minutes", "10080")
	header.Set("X-Codex-Primary-Reset-After-Seconds", "70")
	header.Set("X-Codex-Secondary-Used-Percent", "100")
	claims := gateway.UnifiedClaims(header, 30)
	if len(claims) != 2 {
		t.Fatalf("gateway claims: %+v", claims)
	}
	for i, slot := range []string{"primary", "secondary"} {
		claims[i].Provider, claims[i].Slot = ledger.ProviderCodex, slot
	}
	claims[0].DurationSeconds = new(int64(604800))
	id, err := l.Start(
		ctx,
		ledger.Start{Account: src.StoredAccountID, Seat: src.Seat, StartedAt: 30, Source: src, ClaudeSession: "same"},
	)
	if err != nil {
		t.Fatal(err)
	}
	finish := ledger.Finish{
		CompletedAt:       30,
		ResolvedModel:     ratecard.Astra,
		Claims:            claims,
		InputTokens:       8,
		CacheReadTokens:   2,
		OutputTokens:      3,
		BilledCostNanoUSD: new(int64(500)),
		ListCostNanoUSD:   new(int64(184800)),
	}
	if err = l.Finish(ctx, id, finish); err != nil {
		t.Fatal(err)
	}
	if err = l.Finish(ctx, id, finish); err == nil {
		t.Fatal("finalized request counted twice")
	}
	return id
}

func (l *observedLedger) raw(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", l.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func (l *observedLedger) sums(t *testing.T, kind string, want ledger.ModelTotal) {
	t.Helper()
	rows, err := l.ModelSessionTotals(t.Context(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var got ledger.ModelTotal
	for _, r := range rows {
		got.Add(r.ModelTotal)
	}
	if got != want {
		t.Fatalf("%s: %+v, want %+v", kind, got, want)
	}
	t.Logf(
		"%s: requests=%d tokens=%d (input=%d cache-read=%d cache-write=%d output=%d) billed=%d (%d unknown) list=%d nanoUSD",
		kind,
		got.Requests,
		got.InputTokens+got.CacheReadTokens+got.CacheWriteTokens+got.OutputTokens,
		got.InputTokens,
		got.CacheReadTokens,
		got.CacheWriteTokens,
		got.OutputTokens,
		got.BilledCostNanoUSD,
		got.UnbilledRequests,
		got.ListCostNanoUSD,
	)
}

func TestUsageSourcesLedger(t *testing.T) {
	first := session.CodexQuotaKey("one", "w")
	second := session.CodexQuotaKey("two", "w")
	common := session.RateLimit{Kind: "codex-primary", Slot: "primary", QuotaKey: first, Utilization: new(0.18)}
	gatewayPath := ledger.Attribution{
		Kind:            ledger.SourceGateway,
		Provider:        ledger.ProviderCodex,
		QuotaKey:        first,
		Seat:            "S",
		StoredKind:      ledger.StoredBilled,
		StoredAccountID: "paid",
	}
	t.Run("BeforeTraffic", func(t *testing.T) {
		l := observations(t)
		l.limit(t, "A", 10, common)
		l.reopen(t)
		inv := l.inventory(t)
		if len(inv.Windows) != 1 || len(inv.Sources) != 1 {
			t.Fatalf("standalone inventory: %+v", inv)
		}
		w := inv.Windows[0]
		if w.Key != string(first) || w.RequestID != 0 || w.ResetAt != nil || w.Status != nil || w.Limited != nil ||
			w.DurationSeconds != nil ||
			*w.Utilization != 0.18 ||
			*w.ObservedAt != 10 {
			t.Fatalf("standalone window: %+v", w)
		}
		l.sums(t, "native A primary 18% @10 unknown duration, reset, status and limit", ledger.ModelTotal{})
	})
	t.Run("SameHostSwitch", func(t *testing.T) {
		l := observations(t)
		l.limit(t, "A", 10, common)
		next := common
		next.QuotaKey = second
		next.Utilization = new(0.0)
		next.Limited = new(false)
		l.limit(t, "A", 20, next)
		l.reopen(t)
		inv := l.inventory(t)
		if len(inv.Windows) != 2 || len(inv.Sources) != 2 || inv.Sources[0].SourceKey != inv.Sources[1].SourceKey {
			t.Fatalf("scope switch: %+v", inv)
		}
		values := map[string]float64{}
		for _, w := range inv.Windows {
			values[w.Key] = *w.Utilization
			if w.Key == string(second) && (w.Limited == nil || *w.Limited) {
				t.Fatal("explicit false lost")
			}
		}
		if !reflect.DeepEqual(values, map[string]float64{string(first): .18, string(second): 0}) {
			t.Fatal("login switched history")
		}
		t.Log("A: scope 1 still 18%; scope 2 zero, limited=false; one path, two identities")
	})
	t.Run("CrossSourceMerge", func(t *testing.T) {
		l := observations(t)
		l.limit(t, "A", 10, common)
		l.limit(t, "B", 20, common)
		id := l.gateway(t, gatewayPath)
		l.limit(t, "A", 25, common)
		l.reopen(t)
		inv := l.inventory(t)
		if len(inv.Sources) != 3 || len(inv.Windows) != 2 {
			t.Fatalf("overlap: %+v", inv)
		}
		w, s := inv.Windows[0], inv.Windows[1]
		if w.Claim != "primary" || w.RequestID != id ||
			w.SourceKey != gatewayPath.Membership(ledger.ProviderCodex, 30).SourceKey ||
			*w.DurationSeconds != 604800 ||
			*w.Utilization != 0.36 ||
			*w.ResetAt != 100 ||
			s.Claim != "secondary" ||
			*s.Utilization != 1 ||
			s.Limited != nil ||
			s.Status != nil ||
			s.DurationSeconds != nil {
			t.Fatalf("overlap windows: %+v", inv.Windows)
		}
		l.sums(
			t,
			"confirmed overlap A+B+gateway: primary 36% weekly reset=100; secondary 100%, no invented rejection",
			ledger.ModelTotal{
				Requests:          1,
				InputTokens:       8,
				CacheReadTokens:   2,
				OutputTokens:      3,
				BilledCostNanoUSD: 500,
				ListCostNanoUSD:   184800,
			},
		)
	})
	t.Run("ReplayAndAdvance", func(t *testing.T) {
		l := observations(t)
		event := session.Usage{
			ThreadID:     "one",
			Model:        ratecard.Astra,
			QuotaKey:     first,
			InputTokens:  10,
			CachedTokens: 2,
			OutputTokens: 3,
		}
		l.advance(t, event)
		l.reopen(t)
		generation := l.inventory(t).Generation
		event.QuotaKey = second
		l.advance(t, event)
		if inv := l.inventory(t); inv.Generation != generation || len(inv.Sources) != 1 {
			t.Fatal("replay advanced or relabeled inventory")
		}
		event.InputTokens, event.CachedTokens, event.OutputTokens = 15, 4, 4
		l.advance(t, event)
		l.advance(t, event)
		if len(l.inventory(t).Sources) != 2 {
			t.Fatal("missing new source on advance")
		}
		raw := l.raw(t)
		var count int
		err := raw.QueryRowContext(t.Context(), `SELECT count(*) FROM request_sources s JOIN requests r ON r.id=s.request_id WHERE
   (quota_key=? AND input_tokens=8 AND cache_read_tokens=2) OR (quota_key=? AND input_tokens=3 AND cache_read_tokens=2)`, first, second).
			Scan(&count)
		if err != nil || count != 2 {
			t.Fatalf("scope history: %d %v", count, err)
		}
		l.sums(
			t,
			"confirmed native: scope 1 +13, replay +0, scope 2 advance +6",
			ledger.ModelTotal{
				Requests:         2,
				InputTokens:      11,
				ReasoningReports: 2, CompleteUsage: 2,
				OutputTokens:         4,
				CacheReadTokens:      4,
				ListInputNanoUSD:     88000,
				ListCacheReadNanoUSD: 1600,
				ListOutputNanoUSD:    160000,
				ListCostNanoUSD:      249600,
				UnbilledRequests:     2,
			},
		)
	})
	t.Run("UncertainOverlap", func(t *testing.T) {
		l := observations(t)
		l.gateway(t, gatewayPath)
		l.advance(
			t,
			session.Usage{
				ThreadID:     "same",
				Model:        ratecard.Astra,
				QuotaKey:     first,
				InputTokens:  10,
				CachedTokens: 2,
				OutputTokens: 3,
			},
		)
		inventory := l.inventory(t)
		if len(inventory.Sources) != 2 || inventory.Sources[0].Kind == inventory.Sources[1].Kind ||
			inventory.Sources[0].UsageScope != inventory.Sources[1].UsageScope ||
			len(inventory.Windows) != 2 {
			t.Fatalf("expected independent measurements sharing a single quota scope: %+v", inventory)
		}
		totals, err := l.WithAccounts(ledger.AccountMap{Billed: map[string]string{"S": "paid"}}).
			SessionTotals(t.Context(), "same")
		if err != nil || len(totals) != 2 {
			t.Fatalf("uncertain overlap: %+v %v", totals, err)
		}
		billed := map[string]int64{}
		for _, sum := range totals {
			if sum.Requests != 1 || sum.InputTokens != 8 || sum.CacheReadTokens != 2 || sum.OutputTokens != 3 ||
				sum.ListCostNanoUSD != 184800 {
				t.Fatalf("measurement %+v", sum)
			}
			billed[sum.Account] = sum.BilledCostNanoUSD
		}
		if !reflect.DeepEqual(billed, map[string]int64{"paid": 500, ledger.CodexAccount("A"): 0}) {
			t.Fatalf("independent spend: %v", billed)
		}
		t.Log(
			"UNCERTAIN overlap excluded from confirmed totals: same thread text, scope, time, model and counts are not an operation ID; native 1/13 tokens/list 184800 and gateway 1/13 tokens/list 184800 billed 500",
		)
		l.sums(
			t,
			"independent ledger measurements only (not unique upstream operations)",
			ledger.ModelTotal{
				Requests:         2,
				InputTokens:      16,
				ReasoningReports: 1, CompleteUsage: 1,
				CacheReadTokens:      4,
				OutputTokens:         6,
				ListCostNanoUSD:      369600,
				BilledCostNanoUSD:    500,
				UnbilledRequests:     1,
				ListInputNanoUSD:     64000,
				ListCacheReadNanoUSD: 800,
				ListOutputNanoUSD:    120000,
			},
		)
	})
	t.Run("ChangedDuration", func(t *testing.T) {
		l := observations(t)
		c := common
		c.DurationSeconds = new(int64(18000))
		c.Limited = new(true)
		c.Status = "rejected"
		l.limit(t, "A", 10, c)
		c.Utilization = nil
		c.DurationSeconds = new(int64(604800))
		c.Kind = "codex-primary-10080m"
		c.Status = "allowed"
		c.Limited = nil
		l.limit(t, "B", 20, c)
		inv := l.inventory(t)
		if len(inv.Windows) != 1 || *inv.Windows[0].DurationSeconds != 604800 || inv.Windows[0].Utilization != nil ||
			inv.Windows[0].Limited != nil ||
			*inv.Windows[0].Status != "allowed" {
			t.Fatalf("inherited before duration change: %+v", inv)
		}
		t.Log("primary 5h rejected -> 7d status-only allowed, no inherited fraction or limited bit")
	})
	t.Run("DurationOnlyChange", func(t *testing.T) {
		l := observations(t)
		old := common
		old.DurationSeconds = new(int64(18000))
		old.ResetsAt = time.Unix(100, 0)
		old.Status = "rejected"
		old.Limited = new(true)
		l.limit(t, "A", 10, old)
		windows := l.inventory(t).Windows
		if len(windows) != 1 {
			t.Fatalf("expected one initial window: %+v", windows)
		}
		w := windows[0]
		if w.Claim != "primary" || w.DurationSeconds == nil || *w.DurationSeconds != 18000 ||
			w.Utilization == nil || *w.Utilization != 0.18 || w.UtilizationObservedAt == nil || *w.UtilizationObservedAt != 10 ||
			w.ResetAt == nil || *w.ResetAt != 100 || w.PeriodKey != "100" ||
			w.Status == nil || *w.Status != "rejected" || w.Limited == nil || !*w.Limited {
			t.Fatalf("unexpected initial window: %+v", w)
		}
		l.limit(t, "A", 20, session.RateLimit{
			Kind: "codex-primary-10080m", Slot: "primary", QuotaKey: first, DurationSeconds: new(int64(604800)),
		})
		l.reopen(t)
		checkReplacement := func() {
			t.Helper()
			windows := l.inventory(t).Windows
			if len(windows) != 1 {
				t.Fatalf("expected one replacement window: %+v", windows)
			}
			w := windows[0]
			if w.Key != string(first) || w.Claim != "primary" || w.ObservedAt == nil || *w.ObservedAt != 20 ||
				w.UpdatedAt != 20 || w.DurationSeconds == nil || *w.DurationSeconds != 604800 ||
				w.Utilization != nil || w.UtilizationObservedAt != nil || w.ResetAt != nil || w.PeriodKey != "" ||
				w.Status != nil || w.Limited != nil {
				t.Fatalf("unexpected duration-only replacement: %+v", w)
			}
		}
		checkReplacement()
		l.limit(t, "A", 10, old)
		checkReplacement()
	})
	t.Run("Withdrawal", func(t *testing.T) {
		l := observations(t)
		l.limit(t, "A", 10, common)
		c := common
		c.Status = "withdrawn"
		c.Utilization = nil
		l.limit(t, "B", 20, c)
		l.reopen(t)
		l.limit(t, "A", 20, common)
		l.limit(t, "B", 19, common)
		inv := l.inventory(t)
		if len(inv.Withdrawals) != 1 || len(inv.Active().Windows) != 0 {
			t.Fatalf("revived claim: %+v", inv)
		}
		l.limit(t, "A", 21, common)
		if len(l.inventory(t).Active().Windows) != 1 {
			t.Fatal("new observation failed to restore claim")
		}
		t.Log("withdrawn @20 survived restart and replay @19/20; restored @21")
	})
	t.Run("Atomic", func(t *testing.T) {
		l := observations(t)
		ctx := t.Context()
		db := l.raw(t)
		if _, err := db.ExecContext(
			ctx,
			`CREATE TRIGGER reject_sample BEFORE INSERT ON usage_windows BEGIN SELECT RAISE(ABORT,'fixture'); END`,
		); err != nil {
			t.Fatal(err)
		}
		before := l.inventory(t)
		if err := l.RecordCodexLimit(ctx, ledger.CodexAccount("A"), 10, ledger.NativeClaim("A", common)); err == nil {
			t.Fatal("ignored failed projection")
		}
		id, err := l.Start(ctx, ledger.Start{Source: gatewayPath})
		if err != nil {
			t.Fatal(err)
		}
		if err = l.Finish(
			ctx,
			id,
			ledger.Finish{CompletedAt: 20, Claims: []ledger.Claim{{Name: "5h", Status: "rejected"}}},
		); err == nil {
			t.Fatal("ignored failed finish projection")
		}
		var n int
		err = db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM request_claims)+(SELECT count(*) FROM requests WHERE completed_at IS NOT NULL)+(SELECT count(*) FROM limit_readings)`).
			Scan(&n)
		if err != nil || n != 0 || !reflect.DeepEqual(l.inventory(t), before) {
			t.Fatalf("partial commit: n=%d err=%v", n, err)
		}
	})
}
