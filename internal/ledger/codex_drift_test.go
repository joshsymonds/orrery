package ledger_test

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/ledger"
)

func TestCodexResetDrift(t *testing.T) {
	const reset = int64(1797701756)
	l := observations(t)
	report := func(host string, at, end int64, used float64) {
		t.Helper()
		l.limit(t, host, at, session.RateLimit{
			Kind: "codex-primary-10080m", Slot: "primary", QuotaKey: session.CodexQuotaKey("one", "w"),
			DurationSeconds: new(int64(604800)), ResetsAt: time.Unix(end, 0), Utilization: &used,
		})
	}

	// Two hosts see the same weekly quota. Only the first one sees the high reset estimate.
	report("A", reset-40000, reset, .71)
	report("B", reset-20000, reset-3, .83)
	l.reopen(t)
	if got := *l.inventory(t).Windows[0].Utilization; got != .83 {
		t.Errorf("shared quota after host B = %.2f, want .83", got)
	}
	report("A", reset-19000, reset-5, .84)
	report("A", reset-19500, reset-2, .82)  // delayed
	report("A", reset-18000, reset-60, .12) // distinct earlier boundary
	report("A", reset-4, reset-5, .99)      // already expired

	w := l.inventory(t).Windows[0]
	if *w.Utilization != .84 || *w.UtilizationObservedAt != reset-19000 || w.PeriodKey != "1797701756" {
		t.Errorf("shared quota = %.2f at %d, period %s", *w.Utilization, *w.UtilizationObservedAt, w.PeriodKey)
	}
	rows, err := l.Readings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("got %d host readings, want 2", len(rows))
	}
	for _, r := range rows {
		if r.Account == ledger.CodexAccount("A") &&
			(*r.Utilization != .84 || r.Observed != reset-19000 || *r.Reset != reset) {
			t.Errorf("host A = %.2f at %d, reset %d", *r.Utilization, r.Observed, *r.Reset)
		}
	}
}
