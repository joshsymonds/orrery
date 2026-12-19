//go:build orrery_private_delivery

package enginehost

import (
	"context"
	"os"
	"strings"
	"testing"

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

func TestOrdinaryReservationDiscovery(t *testing.T) {
	t.Setenv("ORRERY_PRIVATE_DELIVERY", "ordinary-v1")
	project, req := emptyWholeProject(t)
	scope := req.Receiver.Scope
	spec := proof.ActivationSpec{
		Node: "publish", Actor: "reader", Authority: project.Pin.Authority, Change: scope.Change,
		AgreementBase: scope.Base, Repository: scope.Repository, Host: project.Pin.Host,
		Candidate: scope.Candidate, DeclarationDigest: project.Pin.SHA256, InputDigest: "release",
	}
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		t.Fatal(err)
	}
	project.Stage = proof.StageKey{Activation: activation, Stage: "release"}
	auth := emptySelectionAuth(scope.Repository)
	auth.Access.Stage = project.Stage
	binding := proof.StageBinding{Stage: "release", Scope: proof.Scope{Required: true, Phases: []string{"check"}}}
	var reservations ordinaryReservation
	host := newProofReplay().host
	host.Services.Ownership = &reservations
	host.Services.Model = proof.RespondFunc(func(_ context.Context, j proof.Judgment) (*proof.Record, error) {
		t.Fatalf("unexpected judgment %v", j.Request)
		return nil, proof.ErrInvalid
	})
	host.Services.Resolver = &project
	driver := ProofStageDriver{Runs: host, Inventory: func() proof.StageDiscovery {
		return &RecipeInventory{Prepare: func(context.Context, proof.RunAuthority, proof.StageKey, proof.InputRequest) (ProjectRecipes, error) {
			return project, nil
		}}
	}}
	if err := driver.RunBinding(t.Context(), auth, spec, binding, project.Pin, "claim", []string{"whole-race"}, nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(os.Getenv("RECIPE_LOG"))
	if err != nil || len(reservations.sets) != 1 || strings.Count(string(data), "called") != 1 {
		t.Fatalf("immediate selection and reservation: %d sets, want one discovery, got %q: %v", len(reservations.sets), data, err)
	}
}
