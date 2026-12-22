package enginehost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
)

type ordinaryReservation struct {
	proof.UnavailableRuns
	sets []proof.MemberSet
}

func (r *ordinaryReservation) ReserveOrJoin(
	_ context.Context, _ proof.RunEvent, set proof.MemberSet,
) (proof.Reservation, error) {
	r.sets = append(r.sets, set)
	return proof.Reservation{}, nil
}

// Permission to build the inventory need not survive until reservation.
type inventoryPermission struct{ calls int }

func (p *inventoryPermission) AuthorizeProof(
	context.Context, proof.Principal, *v1.ProofRecord_Scope, *v1.ProofRecord_Output,
) error {
	p.calls++
	if p.calls > 1 {
		return proof.ErrForbidden
	}
	return nil
}

func TestOrdinaryReservationDiscovery(t *testing.T) {
	fixture, req := emptyWholeProject(t)
	scope := req.Receiver.Scope
	spec := proof.ActivationSpec{
		Node: "publish", Actor: "reader", Authority: fixture.Pin.Authority, Change: scope.Change,
		AgreementBase: scope.Base, Repository: scope.Repository, Host: fixture.Pin.Host,
		Candidate: scope.Candidate, DeclarationDigest: fixture.Pin.SHA256, InputDigest: "release",
	}
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, stage string
		probes      int
		wantErr     error
	}{
		{"immediate", "release", 1, nil},
		{"task gate", TaskGate, 1, nil},
		{"baseline", TaskBaseline, 1, nil},
		{"candidate", TaskCandidate, 1, nil},
		{"integrate", "integrate", 1, nil},
		{"take main", "take_main", 1, nil},
		{"single receiver", fulfillmentStage, 1, nil},
		{"deferred", fulfillmentStage, 2, nil},
		{"judged", "release", 2, nil},
		{"fresh", "release", 2, nil},
		{"independent", "release", 2, nil},
		{"revoked", "release", 1, proof.ErrForbidden},
		{"changed expectations", "release", 2, proof.ErrStale},
		{"failed rediscovery", "release", 1, hostexec.ErrUnknownHost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "calls")
			t.Setenv("RECIPE_LOG", log)
			project := fixture
			project.Stage = proof.StageKey{Activation: activation, Stage: tc.stage}
			auth := emptySelectionAuth(scope.Repository)
			auth.Access.Stage = project.Stage
			binding := proof.StageBinding{
				Stage: tc.stage,
				Scope: proof.Scope{Required: true, Phases: []string{"check"}},
			}
			var reservations ordinaryReservation
			host := newProofReplay().host
			host.Services.Ownership = &reservations
			var judged bool
			host.Services.Model = proof.RespondFunc(func(_ context.Context, j proof.Judgment) (*proof.Record, error) {
				judged = true
				r := j.Request
				decision := &v1.ProofRecord_Decision{RequestRecordId: r.Id}
				decision.Operation = &v1.ProofRecord_Decision_Selection{Selection: &v1.ProofRecord_SelectionDecision{
					Dispositions: []*v1.ProofRecord_Disposition{
						{ObligationId: j.Citations[0].Id, Action: "run", Reason: "measure"},
					},
				}}
				r.Payload = &v1.ProofRecord_Decision_{Decision: decision}
				return r, nil
			})
			live := project
			switch tc.name {
			case "judged":
				binding.Scope.Required = false
			case "fresh":
				binding.Scope.Fresh = true
			case "independent":
				auth.Independent = true
			case "revoked":
				auth.Access.Authorizer = &inventoryPermission{}
			case "changed expectations", "failed rediscovery":
				live.Expected = nil
				if tc.name == "failed rediscovery" {
					live.Hosts = hostexec.Map{}
				}
			}
			host.Services.Resolver = &live
			driver := ProofStageDriver{Runs: host, Inventory: func() proof.StageDiscovery {
				return &RecipeInventory{
					Prepare: func(context.Context, proof.RunAuthority, proof.StageKey, proof.InputRequest) (ProjectRecipes, error) {
						return project, nil
					},
				}
			}}
			ctx := t.Context()
			due := []string{"whole-race"}
			var runErr error
			if tc.name == "deferred" {
				run, prepareErr := driver.PrepareBinding(
					ctx, auth, spec, binding, project.Pin, "claim", due, nil, driver.NewInventory(),
				)
				if prepareErr != nil {
					t.Fatal(prepareErr)
				}
				runErr = run(nil)
			} else {
				runErr = driver.RunBinding(ctx, auth, spec, binding, project.Pin, "claim", due, nil)
			}
			if judged != (tc.name == "judged") {
				t.Fatalf("selection judgment = %t", judged)
			}
			wantSets := 1
			if tc.wantErr != nil {
				wantSets = 0
			}
			if !errors.Is(runErr, tc.wantErr) || len(reservations.sets) != wantSets {
				t.Fatalf("reserved %d sets, error %v, want %v", len(reservations.sets), runErr, tc.wantErr)
			}
			data, readErr := os.ReadFile(log)
			if readErr != nil || strings.Count(string(data), "called") != tc.probes {
				t.Fatalf("want %d discoveries, got %q: %v", tc.probes, data, readErr)
			}
			if tc.name == "immediate" {
				// A new offer and launch at the same revision must see host drift.
				t.Setenv("GOFLAGS", "-trimpath")
				_, err := host.Offer(ctx, auth, reservations.sets)
				if !errors.Is(err, proof.ErrStale) || len(reservations.sets) != 1 {
					t.Fatalf("new offer ignored drift: %v", err)
				}
				_, err = live.Check(ctx, auth, proof.RunWork{Source: reservations.sets[0]})
				if !errors.Is(err, proof.ErrStale) {
					t.Fatalf("launch ignored drift: %v", err)
				}
			}
		})
	}
}

// Stop at the reservation boundary. The actual launcher remeasures the checkout.
type reservationProbes chan reservationProbe

type reservationProbe struct {
	id     string
	shared bool
}

func (p reservationProbes) Resolve(
	ctx context.Context,
	_ proof.RunAuthority,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	_, shared := ctx.Value(reservationInventoryKey{}).(discoveryResults)
	p <- reservationProbe{in.Receiver.Obligation, shared}
	return proof.ResolvedInputs{}, proof.ErrStale
}

func TestMixedGateReservationDiscovery(t *testing.T) {
	rig, b := changedGate(t)
	first := changedReaders(t, rig.replay, "mandatory", 1, 0)
	last := changedReaders(t, rig.replay, "optional", 1, 0)
	last[0].Obligation.GetObligation().Required = false
	rig.in.Members = slices.Concat(first, last)
	rig.driver.Scheduler = nil
	rig.driver.immediate = &RecipeInventory{first: &ProjectRecipes{Stage: rig.key, inventory: make(discoveryResults)}}
	probes := make(reservationProbes, 2)
	rig.replay.host.Services.Resolver = probes
	b.single = []string{
		`{"status":"done","action":"run","reason":"requires a sample","observation":"","basis":"reader","uncertainties":[]}`,
	}
	close(b.release)
	_, err := rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in)
	if !errors.Is(err, proof.ErrStale) || len(probes) != 2 || len(b.prompts) != 1 {
		t.Fatalf("expected two reservations and one selection, got %d, %d: %v", len(probes), len(b.prompts), err)
	}
	for range 2 {
		probe := <-probes
		if probe.shared != (probe.id == first[0].Set.Inputs.Receiver.Obligation) {
			t.Errorf("only the immediate reservation should reuse the inventory, got %+v", probe)
		}
	}
}
