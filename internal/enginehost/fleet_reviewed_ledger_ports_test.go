package enginehost

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestReviewedLedgerPortsRefuseUnstagedReservation runs the coordinator's reviewed ports over a real durable ledger holding a
// live reservation for the selector's exact work and generation. That reservation is not a durable stage's, so no stage
// authority reaches it. Every port refuses before the origins are consulted or any placement is read, whatever the selector
// claims.
func TestReviewedLedgerPortsRefuseUnstagedReservation(t *testing.T) {
	st := reservedStore(t)
	run := reservedRunFor(t, st)
	checks := &proofChecks{ProofRunStore: &store.ProofRunStore{Ledger: st}, recipe: reservedRecipe}
	res, err := checks.ReserveOrJoin(t.Context(), run.event, run.set)
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	consulted := 0
	origins := FleetOrigins(func(context.Context, string, string) (FleetOrigin, error) {
		consulted++
		return FleetOrigin{}, nil
	})
	coordinator := &ProofCoordinator{Ledger: st, Services: ProofRunServices{
		Ownership: checks,
		Executor:  &ProofPhysical{Store: checks, Origins: origins},
	}}
	ports := coordinator.ReviewedPorts(origins)
	if ports.Reopen == nil || ports.Checkpoint == nil || ports.Compare == nil {
		t.Fatalf("ports for a durable ledger are incomplete: reopen=%t checkpoint=%t compare=%t",
			ports.Reopen != nil, ports.Checkpoint != nil, ports.Compare != nil)
	}
	sel := ReviewedSelector{
		Identity: ReviewedIdentity{
			Work:        res.Work.WorkID,
			Generation:  uint64(res.Work.Generation),
			Request:     res.Work.WardenRequest,
			Capture:     "capture",
			Manifest:    "manifest",
			Selection:   "selection",
			Arrival:     "arrival",
			Reviewed:    "reviewed",
			Environment: "environment",
		},
		Launch: ReviewedLaunch{Candidate: "candidate", Argv: []string{"go", "test"}, Launch: "launch"},
	}
	placement := ReviewedPlacement{
		Generation: sel.Identity.Generation,
		Grant:      "grant",
		Host:       "host",
		Attempt:    "attempt",
	}
	grant := ReviewedGrant{Selector: sel, Placement: placement}

	if _, err = ports.Reopen(t.Context(), sel); !errors.Is(err, ErrReviewedAuthority) {
		t.Fatalf("reopen of an unstaged reservation: %v, want ErrReviewedAuthority", err)
	}
	if err = ports.Checkpoint(t.Context(), grant); !errors.Is(err, ErrReviewedAuthority) {
		t.Fatalf("checkpoint without a durable stage: %v, want ErrReviewedAuthority", err)
	}
	if err = ports.Compare(t.Context(), sel, placement); !errors.Is(err, ErrReviewedAuthority) {
		t.Fatalf("compare without a durable stage: %v, want ErrReviewedAuthority", err)
	}
	if err = ports.VerifyReclaim(t.Context(), sel, placement); !errors.Is(err, ErrReviewedAuthority) {
		t.Fatalf("reclaim without a durable stage: %v, want ErrReviewedAuthority", err)
	}
	if err = ports.Accept(t.Context(), sel, ReviewedImported{Digest: "digest"}); !errors.Is(err, ErrReviewedAuthority) {
		t.Fatalf("accept without a durable stage: %v, want ErrReviewedAuthority", err)
	}
	if err = ports.Commit(t.Context(), sel, ReviewedImported{Digest: "digest"}); !errors.Is(err, ErrReviewedAuthority) {
		t.Fatalf("commit without a durable stage: %v, want ErrReviewedAuthority", err)
	}
	if consulted != 0 {
		t.Fatalf("origins consulted %d times for an unauthorized selector", consulted)
	}
}

// TestReviewedLedgerPortsNeedPhysicalExecutor refuses to build ports without the physical executor that owns the ledger, so
// a coordinator with another executor supplies no reviewed authority at all.
func TestReviewedLedgerPortsNeedPhysicalExecutor(t *testing.T) {
	origins := FleetOrigins(func(context.Context, string, string) (FleetOrigin, error) { return FleetOrigin{}, nil })
	coordinator := &ProofCoordinator{}
	if ports := coordinator.ReviewedPorts(
		origins,
	); ports.Reopen != nil || ports.Checkpoint != nil ||
		ports.Compare != nil {
		t.Fatal("coordinator without a physical executor supplied reviewed ports")
	}
	if ports := (&ProofCoordinator{Services: ProofRunServices{Executor: &ProofPhysical{}}}).ReviewedPorts(
		nil,
	); ports.complete() {
		t.Fatal("ports without origins are complete")
	}
	// A nil coordinator is the composition without a ledger. It supplies zero ports rather than dereferencing nil.
	var absent *ProofCoordinator
	if ports := absent.ReviewedPorts(
		origins,
	); ports.complete() || ports.Reopen != nil || ports.Bind != nil ||
		ports.Consume != nil {
		t.Fatal("nil coordinator supplied reviewed ports")
	}
}
