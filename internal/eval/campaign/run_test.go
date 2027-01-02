package campaign

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

func TestRunRetainsEveryAttempt(t *testing.T) {
	cfg, cases := fixture()
	plans, err := Plan(cfg, cases)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "campaign")
	var calls atomic.Int32
	price := 0.5
	work := func(_ context.Context, r Request) Worker {
		calls.Add(1)
		if strings.Contains(r.Prompt, "hidden") {
			t.Error("exposed gold")
		}
		if r.Prompt == "only performance" {
			return Worker{Status: "blocked"}
		}
		return Worker{
			Status:    "complete",
			RoutedUSD: &price,
			Response:  bench.Response{Findings: []bench.Finding{{ID: "model-id"}}},
		}
	}
	run := Run{Dir: dir, Plans: plans, Config: cfg, Fingerprint: "frozen"}
	if err = run.Execute(t.Context(), false, work); err != nil {
		t.Fatal(err)
	}
	if err = run.Execute(t.Context(), false, work); err == nil {
		t.Fatal("overwrote run")
	}
	if err = run.Execute(t.Context(), true, work); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 10 {
		t.Fatalf("dispatched %d times", calls.Load())
	}
	first, err := run.Read(0)
	if err != nil || first.Trial.Status != "blocked" || first.Trial.RoutedUSD != nil || len(first.Workers) != 5 {
		t.Fatalf("first: %+v %v", first, err)
	}
	second, err := run.Read(1)
	if err != nil || second.Trial.Status != "complete" || *second.Trial.RoutedUSD != 1.5 ||
		len(second.Response.Findings) != 3 ||
		second.Response.Findings[1].ID != "r2" {
		t.Fatalf("second: %+v %v", second, err)
	}
	run.Fingerprint = "modified"
	if err = run.Execute(t.Context(), true, work); err == nil {
		t.Fatal("resumed different inputs")
	}
	run.Fingerprint = "frozen"
	if err = os.WriteFile(filepath.Join(dir, "000001", "result.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = run.Read(0); err == nil {
		t.Fatal("accepted corrupt record")
	}
	if err = run.Execute(t.Context(), true, work); err == nil || calls.Load() != 10 {
		t.Fatal("replayed corrupt trial")
	}
}

func TestInterruptedReservationNeverRedispatched(t *testing.T) {
	cfg, cases := fixture()
	plans, err := Plan(cfg, cases)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "campaign")
	run := Run{Dir: dir, Config: cfg, Fingerprint: "frozen", Plans: plans}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	never := func(context.Context, Request) Worker { t.Error("started a worker"); return Worker{} }
	if err = run.Execute(ctx, false, never); err == nil {
		t.Fatal("ignored cancellation")
	}
	if err = os.Mkdir(filepath.Join(dir, "000001"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = run.Execute(t.Context(), true, never); err == nil {
		t.Fatal("ambiguous dispatch retried")
	}
}

func TestAmbiguousStepHoldsCampaign(t *testing.T) {
	cfg, cases := fixture()
	plans, err := Plan(cfg, cases)
	if err != nil {
		t.Fatal(err)
	}
	r := Run{Dir: filepath.Join(t.TempDir(), "out"), Config: cfg, Fingerprint: "test", Plans: plans[:1]}
	r.Config.Parallel = 1
	calls := 0
	work := func(context.Context, Request) Worker {
		calls++
		return Worker{Status: "infrastructure", Uncertain: true}
	}
	for _, resume := range []bool{false, true} {
		if err = r.Execute(t.Context(), resume, work); err == nil || calls != 1 {
			t.Fatalf("ran past uncertain launch: calls=%d err=%v", calls, err)
		}
	}
}

func TestArchivedGeneralistCannotRun(t *testing.T) {
	cfg, cases := fixture()
	cfg.Variants[3].Pipeline = "one"
	cases[0].Input.Specialists["controls"] = "only controls"
	plans, err := Archive(cfg, cases)
	if err != nil || len(plans) != 4 || len(plans[2].Jobs) != 0 || plans[2].Trial.Pipeline != "one" ||
		plans[3].Index != 1 {
		t.Fatalf("archived selection shifted: %v %v", plans, err)
	}
	r := Run{Dir: filepath.Join(t.TempDir(), "archived"), Config: cfg, Plans: plans, Fingerprint: "frozen"}
	for _, resume := range []bool{false, true} {
		if err = r.Execute(
			t.Context(),
			resume,
			func(context.Context, Request) Worker { t.Fatal("dispatched retired campaign"); return Worker{} },
		); err == nil {
			t.Fatal("accepted archived plan")
		}
	}
	if _, err = os.Stat(r.Dir); !os.IsNotExist(err) {
		t.Fatal("reserved archived run")
	}
}

func TestHarnessFailureRetainsSpend(t *testing.T) {
	got := combine(
		bench.Trial{Kind: "engineering"},
		[]Worker{
			{
				Status:      "harness_failure",
				RoutedUSD:   new(0.2),
				InputTokens: 42,
				Response:    bench.Response{Summary: "missing shell"},
			},
		},
	)
	if got.Trial.Status != "harness_failure" || *got.Trial.RoutedUSD != 0.2 || got.Workers[0].InputTokens != 42 ||
		got.Response.Summary != "missing shell" {
		t.Fatalf("lost failed attempt: %+v", got)
	}
}
