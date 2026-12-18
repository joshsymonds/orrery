//go:build measure

package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

type deliveryMeter struct {
	mu                        sync.Mutex
	reads, writes, statements int
	names                     map[string]int
}

func (m *deliveryMeter) Read(c store.Call) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.Write {
		m.writes++
	} else {
		m.reads++
	}
	m.statements += len(c.Queries)
	for _, q := range c.Queries {
		m.names[q]++
	}
}
func (m *deliveryMeter) Statement(context.Context, string) error      { return nil }
func (m *deliveryMeter) Commit(_ context.Context, c store.Call) error { m.Read(c); return nil }
func (m *deliveryMeter) report(t *testing.T, label string, start time.Time) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	t.Logf(
		"%s elapsed=%s reads=%d transactions=%d statements=%d progress=%d attention=%d projections=%d",
		label,
		time.Since(start),
		m.reads,
		m.writes,
		m.statements,
		m.names["CurrentStageProgress"],
		m.names["SetDeliveryAttention"],
		m.names["DeliveryDetachments"],
	)
	clear(m.names)
	m.reads, m.writes, m.statements = 0, 0, 0
}

func (m *deliveryMeter) reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	clear(m.names)
	m.reads, m.writes, m.statements = 0, 0, 0
}

type catalogReader struct{}

func (catalogReader) ReadProofBlob(_ context.Context, _, _, _, path string) (string, []byte, bool, error) {
	data, err := os.ReadFile(filepath.Join("../..", path))
	return fmt.Sprintf("%x", sha256.Sum256(data)), data, err == nil, err
}

// Exercise the repository inventory against the real store. Supply one
// controlled execution per obligation, without project grouping or real tools.
// Separate the first collection from a later independent external wake.
func TestMeasureFulfillmentWake(t *testing.T) {
	ctx := t.Context()
	env := map[string]string{"XDG_STATE_HOME": t.TempDir(), "XDG_CONFIG_HOME": t.TempDir()}
	getenv := func(k string) string { return env[k] }
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatal(err)
	}
	storetest.Seed(t, path)
	m := &deliveryMeter{names: make(map[string]int)}
	st, err := store.Open(ctx, path, storetest.NoSync(), store.WithCallObserver(m))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	data, err := os.ReadFile("../../.orrery/proof-stages.toml")
	if err != nil {
		t.Fatal(err)
	}
	f := makeDeliveryCase(t, st, getenv, true, false, catalogReader{}, data)
	row, err := st.Epic(ctx, f.peer)
	if err != nil {
		t.Fatal(err)
	}
	f.placement.fixtureInputs = make(map[string][]string)
	for _, recipe := range row.ProofPin.Effective.Recipes {
		for _, in := range recipe.Inputs {
			if in.Required && in.Name != "candidate" && in.Name != "base" && in.Name != "devenv" {
				f.placement.fixtureInputs[recipe.ID] = append(f.placement.fixtureInputs[recipe.ID], in.Name)
			}
		}
	}
	f.placement.sources = f.inputs("producer")
	f.ship(f.owner.ID, 1, "consumer")
	f.ship(f.peer, 1, "producer")
	f.takeWake(t)
	policy, err := row.ProofStages.Policy(row.ProofPin)
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	for _, binding := range policy.Bindings {
		if binding.Stage == fulfillmentStage {
			want += len(dueObligations(row, binding))
		}
	}
	if want == 0 {
		t.Fatal("no fulfillment obligations")
	}
	m.reset()
	for _, phase := range []string{"first", "external"} {
		start := time.Now()
		err := f.collector.collect(ctx, f.peer)
		m.report(t, phase, start)
		t.Logf("cumulative launches=%d", f.placement.launches)
		if err != nil {
			t.Fatal(err)
		}
		if f.placement.launches != want {
			t.Fatalf("%s: want %d total controlled launches", phase, want)
		}
		select {
		case w := <-f.collector.wake:
			t.Fatalf("feedback %v", w)
		default:
		}
	}
	if runs := f.interactionRuns(t, f.peer); len(runs) != want {
		t.Fatalf("credited %d interaction runs, want %d", len(runs), want)
	}
}
