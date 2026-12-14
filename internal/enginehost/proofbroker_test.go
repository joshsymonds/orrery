package enginehost

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestProofBrokerPlacement(t *testing.T) {
	f := newPhysicalFixture(t)
	st, _ := openStore(t)
	broker := grants.NewBroker(grants.Config{
		Host: "origin", Store: st, Now: commandTestTime,
		Sample: func(context.Context, string) (grants.HostState, error) {
			return grants.HostState{PressureRead: true, MemTotal: 8 << 30, MemAvailable: 8 << 30, CPUs: 4}, nil
		},
		AfterFunc: func(time.Duration, func()) func() bool { return func() bool { return true } },
	})
	t.Cleanup(broker.Close)
	ctx := t.Context()
	if err := broker.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	f.executor.Captures.captures.pools = broker
	home := stepGetenv(f.executor.Captures.captures.environ)("XDG_CONFIG_HOME")
	stepGateWriteFile(
		t,
		filepath.Join(home, "orrery", "pools.toml"),
		strings.NewReplacer("test-host", "origin", `"status"`, `"true"`, `"wake"`, `"true"`, `"admit"`, `"true"`).
			Replace(stepGatePoolsText("gate")),
	)
	work := f.work("ordinary")
	result := f.execute(ctx, work)
	if result.err != nil {
		t.Fatal(result.err)
	}
	saved := f.saved[work.Fence]
	if saved.Broker == nil || !saved.authorized() || result.record.Actor != "broker" ||
		result.record.GetObservation().Coverage.Basis != saved.Initial.Capture || f.calls.Load() != 1 {
		t.Fatalf("ordinary broker placement %+v, observation %v", saved, result.record)
	}
	work.Attempt = result.end.Attempt
	saved.Broker.Members[0].Host = "elsewhere"
	if _, err := f.executor.Launch(ctx, f.auth, work); !errors.Is(err, proof.ErrStale) || f.calls.Load() != 1 {
		t.Fatalf("changed placement admitted: %v", err)
	}
}
