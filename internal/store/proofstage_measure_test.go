//go:build measure

package store

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMeasureStageRunAuthoritiesHistory builds a store whose one change holds many large reservations, most of them
// for other stages, and times the startup sweep against the scoped lookups. The sweep read 800 such reservations in
// 43 s in production, and the cost grows with the history. Run on demand, not by the gate:
//
//	go test -tags measure -count=1 -run '^TestMeasureStageRunAuthoritiesHistory$' -v ./internal/store
func TestMeasureStageRunAuthoritiesHistory(t *testing.T) {
	const runs = 800
	const padding = 2 << 20
	ctx := t.Context()
	f, key, spec := reservedStageRun(t)
	var work, source, manifest string
	if err := f.store.read.QueryRowContext(ctx,
		"SELECT work_id,source_id,manifest_id FROM proof_runs LIMIT 1").Scan(&work, &source, &manifest); err != nil {
		t.Fatal(err)
	}
	build := time.Now()
	// A reviewed declaration can make the change's pin megabytes long. Pins are immutable, so the disposable store drops
	// the guard and pads the pin with an ignored field, which the sweep must still decode in full.
	var pin []byte
	if err := f.store.read.QueryRowContext(ctx, "SELECT pin_json FROM proof_pins").Scan(&pin); err != nil {
		t.Fatal(err)
	}
	proofExec(t, f.store, "DROP TRIGGER proof_pins_update")
	padded := append([]byte(`{"padding":"`+strings.Repeat("p", padding)+`",`), pin[1:]...)
	proofExec(t, f.store, "UPDATE proof_pins SET pin_json=?", padded)
	for i := range runs - 1 {
		reservation := fmt.Sprintf(
			`{"stage":"stage-v1-unrelated-%d","freshness":"fresh-%d","fresh":false,"private":"",`+
				`"padding":"%s"}`,
			i,
			i,
			strings.Repeat("a", padding),
		)
		id := fmt.Sprintf("history-%d", i)
		proofExec(t, f.store,
			`INSERT INTO proof_runs(work_id,generation,isolation,reservation,source_id,manifest_id,state)
 VALUES (?,1,?,?,?,?,'reserved')`, id, spec.Repository, reservation, source, manifest)
		proofExec(t, f.store, "INSERT INTO proof_run_members VALUES (?,1,'docs')", id)
		proofExec(
			t,
			f.store,
			"INSERT INTO proof_run_consumers VALUES (?,1,'docs',?,?,0)",
			id,
			[]byte("consumer"),
			source,
		)
	}
	t.Logf("history: %d reservations of %d bytes built in %v", runs, padding, time.Since(build).Round(time.Millisecond))

	for _, p := range []struct{ name, query string }{
		{"sweep owner groups", stageOwnerGroupsQuery},
		{"sweep owners of a change", activeStageOwnersQuery},
	} {
		t.Logf("%s plan:\n%s", p.name, strings.Join(planDetails(t, f.store.read.DB, p.name, p.query), "\n"))
	}
	start := time.Now()
	sweep, err := f.store.StageRunAuthorities(ctx)
	t.Logf("StageRunAuthorities: %v, %d authorities", time.Since(start).Round(time.Millisecond), len(sweep))
	if err != nil {
		t.Fatal(err)
	}
	want := authorityIDs(ofActivation(sweep, key.Activation))
	if len(want) != 1 {
		t.Fatalf("sweep found %v", want)
	}

	start = time.Now()
	stage, err := f.store.StageRunAuthoritiesFor(ctx, key, spec.Repository)
	t.Logf("StageRunAuthoritiesFor: %v, %d authorities", time.Since(start).Round(time.Millisecond), len(stage))
	if err != nil || !slices.Equal(authorityIDs(stage), want) {
		t.Fatalf("scoped stage %v, want %v: %v", authorityIDs(stage), want, err)
	}
	start = time.Now()
	activation, err := f.store.ActivationRunAuthorities(ctx, key.Activation)
	t.Logf("ActivationRunAuthorities: %v, %d authorities", time.Since(start).Round(time.Millisecond), len(activation))
	if err != nil || !slices.Equal(authorityIDs(activation), want) {
		t.Fatalf("scoped activation %v, want %v: %v", authorityIDs(activation), want, err)
	}
}
