package enginehost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// TestResourceRefusedGateEndsWithTheRefusal checks that a gate no machine could fit ends with the refusal rather than
// waiting or rerunning. A real broker on a host of 4 CPUs and 8 GiB of memory is asked for a gate that expects 1 TiB, so
// the host's total refuses it: the gate's run returns the refusal, which names what the gate requires and what the host
// provides, is not a grant fault, and the gate never launches. The broker's sample and expectation are fixed, and its
// timer never fires, so the outcome does not depend on the machine the test runs on.
func TestResourceRefusedGateEndsWithTheRefusal(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "orrery.db"), storetest.NoSync())
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := st.Close(); closeErr != nil {
			t.Errorf("close the store: %v", closeErr)
		}
	})
	const host = "gate-host"
	state := grants.HostState{PressureRead: true, MemTotal: 8 << 30, MemAvailable: 8 << 30, CPUs: 4}
	broker := grants.NewBroker(grants.Config{
		Host:  host,
		Store: st,
		Sample: func(context.Context, string) (grants.HostState, error) {
			return state, nil
		},
		Expect: func(context.Context, string, string, string, grants.Kind, []string) (grants.Expectation, error) {
			return grants.Expectation{PeakBytes: 1 << 40, CPUUsec: 2_000_000, WorkUsec: 1_000_000, Measured: true}, nil
		},
		AfterFunc: func(time.Duration, func()) func() bool {
			return func() bool { return true }
		},
	})
	t.Cleanup(broker.Close)
	if err = broker.Restore(ctx); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	marker := filepath.Join(t.TempDir(), "started")
	def := pools.Pool{Name: "gate", Host: host, Cap: 1, Members: []string{"m1"}, Status: []string{"true"},
		StatusLimit: time.Minute}
	req := grants.Request{
		Project:   "orrery",
		Kind:      grants.KindStepGate,
		Host:      host,
		Needs:     []grants.Need{{Pool: "gate", Count: 1}},
		Pools:     []pools.Pool{def},
		Command:   []string{"gate-check"},
		ClientPID: os.Getpid(),
	}
	_, err = runGrantedGate(ctx, broker, req, gateRun{
		Host:    gateTestHost(),
		Argv:    []string{"/bin/sh", "-c", `touch "$MARKER"`},
		Dir:     t.TempDir(),
		Limit:   time.Minute,
		Environ: gateEnv("MARKER=" + marker),
	})
	want := "enginehost: gate refused its grant: request refused: no machine fits the request: it requires cores 2, " +
		"memory 1024 GiB, GPUs 0 and VRAM 0 bytes, and no machine it may run on provides that in total: gate-host " +
		"provides cores 4, memory 8 GiB, GPUs 0 and VRAM 0 bytes"
	if err == nil || err.Error() != want {
		t.Fatalf("gate error = %v, want the refusal %q", err, want)
	}
	if !errors.Is(err, grants.ErrNoFit) || !errors.Is(err, grants.ErrRefused) {
		t.Fatalf("gate error = %v, want it to match grants.ErrNoFit and grants.ErrRefused", err)
	}
	if errors.Is(err, errGateUngranted) {
		t.Fatalf("gate error = %v, want no grant fault, which a rerun would retry", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("the refused gate launched")
	}
}
