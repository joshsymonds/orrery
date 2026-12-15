package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const proofExercise = "exercise"

func proofCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func proofCursorFixture(t *testing.T, dir string) (*ProofCollection, enginehost.ProofCursor) {
	t.Helper()
	now := time.Unix(400, 0)
	state := ControllerState{FleetInstallation: enginehost.FleetInstallation{Clock: heldClock{at: now}, StateDir: dir}}
	proofCheck(t, os.Chmod(dir, 0700))
	p := ProofServicePorts{
		AliasKey: [32]byte{8},
		Plans: []enginehost.ProofPlan{
			{
				ExerciseID: proofExercise,
				Scenario: fleetproof.Scenario{
					Bindings: map[string]fleet.Binding{"work": {RequestID: "req"}, "probe": {RequestID: "probe"}},
				},
			},
		},
		Producers: make(map[v1.ProofSource]fleetproof.ObservationProducer),
	}
	for _, src := range []v1.ProofSource{v1.ProofSource_PROOF_SOURCE_PROVIDER, v1.ProofSource_PROOF_SOURCE_BILLING} {
		p.Producers[src] = func(_ context.Context, cut fleetproof.CollectionCut) (fleetproof.ObservationBatch, error) {
			if cut.Generation == 1 {
				return fleetproof.ObservationBatch{Cut: cut}, nil
			}
			fact := &v1.ProofObservation{
				ObservationId: src.String(),
				Source:        src,
				Observed:      timestamppb.New(now),
				Provenance:    v1.ProofProvenance_PROOF_PROVENANCE_LIVE,
			}
			if src == v1.ProofSource_PROOF_SOURCE_PROVIDER {
				fact.Fact = &v1.ProofObservation_Provider{Provider: &v1.ProofProvider{ClassId: "class"}}
			} else {
				fact.Fact = &v1.ProofObservation_Cost{Cost: &v1.ProofCost{}}
			}
			return fleetproof.ObservationBatch{Cut: cut, Facts: []*v1.ProofObservation{fact}}, nil
		}
	}
	c, err := BindProofCollection(&p, state, func() time.Time { return now.Add(time.Hour) })
	proofCheck(t, err)
	service := serviceCursor{
		id:         proofExercise,
		clock:      state.Clock,
		collection: p.Collection,
		producers:  p.snapshotProducers(),
	}
	cursor, err := service.open(t.Context())
	proofCheck(t, err)
	return c, cursor
}

func proofNext(t *testing.T, cursor enginehost.ProofCursor) {
	t.Helper()
	more, err := cursor.Next(t.Context(), proofExercise)
	proofCheck(t, err)
	if !more {
		t.Fatal("premature end")
	}
}

func TestFleetR12_ProofCursor(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	c, cursor := proofCursorFixture(t, dir)
	read := func(source enginehost.ProofRead, count int) []*v1.ProofObservation {
		t.Helper()
		facts, err := source(ctx, proofExercise)
		proofCheck(t, err)
		if len(facts) != count {
			t.Fatalf("got %d facts, want %d", len(facts), count)
		}
		return facts
	}
	s := cursor.Sources
	for _, source := range []enginehost.ProofRead{s.Provider, s.Billing, s.Destination, s.Tests, s.Origin, s.Policy, s.Collector} {
		read(source, 0)
	}
	t.Log("empty cut before enqueue on seven sources")
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := cursor.Next(stopped, proofExercise); err == nil {
		t.Fatal("canceled cursor advanced")
	}
	cut := fleetproof.CollectionCut{ExerciseID: proofExercise, Generation: 2}
	proofCheck(t, c.Notify(ctx, v1.ProofSource_PROOF_SOURCE_PROVIDER, cut))
	proofCheck(t, c.Notify(ctx, v1.ProofSource_PROOF_SOURCE_PROVIDER, cut))
	stale := cut
	stale.Generation--
	if c.Notify(ctx, v1.ProofSource_PROOF_SOURCE_PROVIDER, stale) == nil {
		t.Fatal("accepted regressed source cut")
	}
	proofCheck(t, c.Notify(ctx, v1.ProofSource_PROOF_SOURCE_BILLING, cut))
	proofCheck(t, c.End(proofExercise))
	read(s.Provider, 0)
	proofNext(t, cursor)
	read(s.Provider, 1)[0].ObservationId = "mutated"
	if read(s.Provider, 1)[0].GetProvider().ClassId != "class" || read(s.Provider, 1)[0].ObservationId == "mutated" {
		t.Fatal("consumed or aliased read")
	}
	read(s.Billing, 0)
	proofNext(t, cursor)
	read(s.Billing, 1)
	t.Log("repeated reads stable, causal ordering provider before billing despite buffered notifications")
	reopened, resumed := proofCursorFixture(t, dir)
	read(resumed.Sources.Provider, 1)
	read(resumed.Sources.Billing, 0)
	proofNext(t, resumed)
	reversed := append(read(resumed.Sources.Billing, 1), read(resumed.Sources.Provider, 1)...)
	proofCheck(t, resumed.Order(reversed))
	if reversed[0].GetProvider() == nil || reversed[1].GetCost() == nil {
		t.Fatal("lost causal order on restart")
	}
	proofNext(t, resumed)
	if more, err := resumed.Next(ctx, proofExercise); err != nil || more {
		t.Fatal("missing explicit end", err)
	}
	if reopened.Gap(proofExercise, proofOrigin) == nil {
		t.Fatal("appended after end")
	}
	path := filepath.Join(dir, "proof-observations-"+proofHash([]byte(proofExercise)))
	proofCheck(t, os.Chmod(path, 0600))
	proofCheck(t, os.WriteFile(path, []byte("broken"), 0400))
	proofCheck(t, os.Chmod(path, 0400))
	if _, err := resumed.Sources.Provider(ctx, proofExercise); !errors.Is(err, fleetproof.ErrUnavailable) {
		t.Fatal("damaged source accepted", err)
	}
	if _, _, err := reopened.Open(ctx, proofExercise); err == nil {
		t.Fatal("reset damaged source")
	}
	t.Log(
		"restart replayed unacknowledged cut after cancellation, retained terminal marker and rejected damaged source",
	)
}
