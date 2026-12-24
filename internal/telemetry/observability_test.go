package telemetry_test

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/telemetry"
)

func TestInferenceMetrics(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := ledger.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	p, err := telemetry.New()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err = telemetry.NewDaemon(ctx, p, now, telemetry.WithLedger(ledger.NewReader(path))); err != nil {
		t.Fatal(err)
	}
	u := session.Usage{ThreadID: "private", InputTokens: 4, OutputTokens: 1}
	start := ledger.NativeStart("private", ledger.Start{Context: "private", StartedAt: now.Unix()}, u)
	for range 2 {
		if err = l.RecordCodex(ctx, start, u); err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(
		`CREATE TRIGGER fail BEFORE INSERT ON codex_usage BEGIN SELECT RAISE(ABORT,'private'); END`,
	); err != nil {
		t.Fatal(err)
	}
	u.InputTokens++
	if err = l.RecordCodex(ctx, start, u); err == nil {
		t.Fatal("expected failed write")
	}
	f := scrape(t, p)
	for _, name := range []string{"orrery_llm_observations_total", "orrery_llm_write_failures_total"} {
		family := f[name]
		if len(family.GetMetric()) != 1 || family.GetMetric()[0].GetCounter().GetValue() != 1 {
			t.Fatalf("%s: %v", name, family)
		}
		for _, label := range family.GetMetric()[0].GetLabel() {
			if label.GetValue() == "private" {
				t.Fatalf("leaked %s", label)
			}
		}
	}
}
