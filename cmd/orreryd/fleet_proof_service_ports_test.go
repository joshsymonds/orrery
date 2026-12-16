package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

type proofCuts struct {
	cut   fleetproof.CollectionCut
	fresh fleet.Freshness
}

func (c *proofCuts) Open(context.Context, string) (fleetproof.CollectionCut, fleet.Freshness, error) {
	return c.cut, c.fresh, nil
}

func (c *proofCuts) Next(
	context.Context,
	fleetproof.CollectionCut,
) (fleetproof.CollectionCut, fleet.Freshness, bool, error) {
	return c.cut, c.fresh, true, nil
}

type unusedVerifier struct{ fleetproof.PublicationSink }

type unusedLoss struct{ enginehost.ProofLossOperator }

func TestFleetR12_ProofServicePorts(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(10, 0)
	state := ControllerState{
		FleetInstallation: enginehost.FleetInstallation{Clock: heldClock{at: now}, StateDir: t.TempDir()},
	}
	if err := os.Chmod(state.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const id = "exercise"
	const billing = v1.ProofSource_PROOF_SOURCE_BILLING
	build := func(t *testing.T) (ProofServicePorts, *proofCuts) {
		t.Helper()
		cuts := &proofCuts{
			fleetproof.CollectionCut{ExerciseID: id, Generation: 1},
			fleet.Freshness{Authenticated: true, ObservedAt: now, ValidUntil: now.Add(time.Minute)},
		}
		sources := make(map[v1.ProofSource]fleetproof.ObservationProducer)
		for _, source := range []v1.ProofSource{
			v1.ProofSource_PROOF_SOURCE_DESTINATION, v1.ProofSource_PROOF_SOURCE_TEST_REPORT,
			v1.ProofSource_PROOF_SOURCE_PROVIDER, billing, v1.ProofSource_PROOF_SOURCE_COLLECTOR,
			v1.ProofSource_PROOF_SOURCE_ORIGIN, v1.ProofSource_PROOF_SOURCE_POLICY,
		} {
			sources[source] = func(_ context.Context, cut fleetproof.CollectionCut) (fleetproof.ObservationBatch, error) {
				return fleetproof.ObservationBatch{Cut: cut, Facts: []*v1.ProofObservation{{Source: source}}}, nil
			}
		}
		return ProofServicePorts{
			Plans: []enginehost.ProofPlan{{ExerciseID: id, Scenario: fleetproof.Scenario{
				Ref:   &v1.FleetScenarioRef{Version: fleetproof.Version, ScenarioId: "scenario"},
				Tuple: &v1.ProofTuple{},
				Bindings: map[string]fleet.Binding{
					"work": {RequestID: "request", Keys: []*fv.FleetWorkKey{{}}, Argv: []string{"original"}},
				},
			}}},
			AliasKey: [32]byte{1}, Deployment: fleetproof.ReceiptReader{StateDir: state.StateDir},
			Access: func(context.Context, []enginehost.ProofProcess, []store.GrantRow) (enginehost.ProofAccess, error) {
				panic("unexpected access")
			},
			Approve: func(context.Context, fleetproof.Occurrence, *fv.FleetRequest) (enginehost.ProofApproval, error) {
				panic("unexpected approval")
			},
			Collection: cuts, Producers: sources,
			Transaction: func(ProofEffect) enginehost.ProofLossOperator { return unusedLoss{} },
			Effect: func(context.Context, fleetproof.Intervention) (*v1.ProofObservation, error) {
				panic("unexpected effect")
			},
			Verifier: unusedVerifier{},
			Deliver:  func(context.Context, fleetproof.Publications, fleetproof.PublicationSink) error { return nil },
		}, cuts
	}
	t.Run("missing-source", func(t *testing.T) {
		ports, _ := build(t)
		ports.Deliver = func(context.Context, fleetproof.Publications, fleetproof.PublicationSink) error {
			panic("partial publication")
		}
		for source, producer := range ports.Producers {
			delete(ports.Producers, source)
			if installed, err := ports.install(
				ctx,
				state,
			); installed != nil ||
				!errors.Is(err, fleetproof.ErrUnavailable) {
				t.Fatalf("accepted missing %v", source)
			}
			ports.Producers[source] = producer
		}
		ports.Verifier = nil
		if installed, err := ports.install(ctx, state); installed != nil || err == nil {
			t.Fatal("accepted missing verification channel")
		}
		ports.Verifier = unusedVerifier{}
		ports.Effect = nil
		if installed, err := ports.install(ctx, state); installed != nil || err == nil {
			t.Fatal("accepted missing intervention effect")
		}
	})
	t.Run("scope", func(t *testing.T) {
		ports, cuts := build(t)
		installed, err := ports.install(ctx, state)
		if err != nil {
			t.Fatal(err)
		}
		ports.Plans[0].Scenario.Bindings["work"].Argv[0] = "changed"
		ports.Plans[0].Scenario.Ref.ScenarioId = "changed"
		if s := installed.Plans[0].Scenario; s.Bindings["work"].Argv[0] != "original" ||
			s.Ref.ScenarioId != "scenario" {
			t.Fatal("mutable private plan")
		}
		if _, err := installed.Open(ctx, "other"); err == nil {
			t.Fatal("uninstalled exercise")
		}
		cursor, err := installed.Open(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cursor.Sources.Billing(ctx, "other"); err == nil {
			t.Fatal("cross-exercise read")
		}
		if _, err := cursor.Next(ctx, "other"); err == nil {
			t.Fatal("cross-exercise notification")
		}
		cuts.cut.ExerciseID = "other"
		if _, err := installed.Open(ctx, id); err == nil {
			t.Fatal("foreign cut")
		}
	})
	t.Run("generation", func(t *testing.T) {
		ports, cuts := build(t)
		stale := cuts.cut
		ports.Producers[billing] = func(context.Context, fleetproof.CollectionCut) (fleetproof.ObservationBatch, error) {
			return fleetproof.ObservationBatch{Cut: stale}, nil
		}
		installed, err := ports.install(ctx, state)
		if err != nil {
			t.Fatal(err)
		}
		cursor, err := installed.Open(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cursor.Next(ctx, id); err == nil {
			t.Fatal("accepted repeated generation")
		}
		cuts.cut.Generation++
		if more, err := cursor.Next(ctx, id); err != nil || !more {
			t.Fatalf("new cut: %v %v", more, err)
		}
		if _, err := cursor.Sources.Billing(ctx, id); err == nil {
			t.Fatal("stale batch")
		}
		if facts, err := cursor.Sources.Provider(
			ctx,
			id,
		); err != nil || len(facts) != 1 ||
			facts[0].Source != v1.ProofSource_PROOF_SOURCE_PROVIDER {
			t.Fatal("current provider unavailable")
		}
	})
	t.Run("read-only", func(t *testing.T) {
		ports, _ := build(t)
		var publications fleetproof.Publications
		ports.Deliver = func(_ context.Context, p fleetproof.Publications, _ fleetproof.PublicationSink) error {
			publications = p
			return nil
		}
		if _, err := ports.install(ctx, state); err != nil || publications == nil {
			t.Fatal("delivery missing", err)
		}
		if _, ok := publications.(fleetproof.Sealer); ok {
			t.Fatal("verifier can seal")
		}
		if _, ok := publications.(fleetproof.ReceiptReader); ok {
			t.Fatal("controller path exposed")
		}
		if _, err := publications.Latest(ctx); !errors.Is(err, fleetproof.ErrAbsent) {
			t.Fatalf("empty protected reader: %v", err)
		}
	})
	t.Run("ordinary-independent", func(t *testing.T) {
		out := ControllerServices{Unavailable: make(map[string]error)}
		out.PrivateRoot = "ordinary"
		out.Proof = &enginehost.ProofInstallation{}
		installProof(
			ctx,
			state,
			&out,
			ProductionConnections{
				Exercise: func(context.Context, ControllerState, InstalledServices) (ProofServicePorts, error) {
					ports, _ := build(t)
					ports.Deliver = func(context.Context, fleetproof.Publications, fleetproof.PublicationSink) error {
						return errors.New("private channel unavailable")
					}
					return ports, nil
				},
			},
		)
		if out.Proof != nil || out.PrivateRoot != "ordinary" ||
			!errors.Is(out.Unavailable["proof"], fleetproof.ErrUnavailable) {
			t.Fatal("failed delivery did not isolate exercise")
		}
	})
}

// TestFleetR12_DefaultCompositionRefusesProofVisibly starts the controller the way the daemon does, with only the Keeper
// that startFleetService passes, and then with the fixture's ordinary connections. Neither carries exercise ports or
// proof authority, so proof must be refused in Unavailable with both missing inputs named, while the controller still
// publishes and settles.
func TestFleetR12_DefaultCompositionRefusesProofVisibly(t *testing.T) {
	h := productionFixture(t)
	for name, connections := range map[string]ProductionConnections{
		"daemon-keeper-only": {Keeper: h.services.Keeper},
		"fixture":            h.connections,
	} {
		t.Run(name, func(t *testing.T) {
			out, err := productionController(t.Context(), h.state, connections, h.executable)
			if err != nil {
				t.Fatalf("ordinary controller refused: %v", err)
			}
			out = awaitControllerSettled(t, out)
			cause := out.Unavailable["proof"]
			if out.Proof != nil || cause == nil || !errors.Is(cause, fleetproof.ErrUnavailable) ||
				!strings.Contains(cause.Error(), "Exercise") || !strings.Contains(cause.Error(), "Authority") {
				t.Fatalf("proof not refused visibly: proof=%v cause=%v", out.Proof != nil, cause)
			}
		})
	}
}
