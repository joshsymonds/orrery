package enginehost

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type inventoryDiscovery struct{}

func (inventoryDiscovery) DiscoverStage(
	_ context.Context,
	_ proof.RunAuthority,
	_ proof.StageKey,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	return proof.ResolvedInputs{InputRequest: in, Actual: in.Requested}, nil
}

func registerInventory(ctx context.Context, host *ProofCoordinator, change string, count int) error {
	var pin proof.Pin
	pin.Effective.Recipes = []proof.Recipe{{ID: "check"}}
	stage := ProofStageDriver{Runs: host}
	d := runDriver{host: host}
	scope := &v1.ProofRecord_Scope{Change: change}
	for i := range count {
		id := fmt.Sprintf("%s-%d", change, i)
		ob := proof.Obligation{ID: id, Recipe: "check", Witnesses: []proof.Witness{{ID: id, Member: id}}}
		_, err := stage.prepareMember(
			ctx,
			inventoryDiscovery{},
			&d,
			proof.ActivationSpec{},
			scope,
			pin,
			ob,
			"claim",
			"claim",
			&v1.ProofRecord_Declaration{},
		)
		if err != nil {
			return err
		}
	}
	return nil
}

// A recovering receiver is waiting on its applicability judge. Neither its
// siblings nor a different Change should queue behind that model turn.
func TestProofRegistrationDuringJudgment(t *testing.T) {
	for _, change := range []string{"unrelated", "yes"} {
		t.Run(change, func(t *testing.T) {
			p := newProofReplay()
			p.entered, p.leave = make(chan struct{}), make(chan struct{})
			resumed := make(chan error, 1)
			go func() { resumed <- p.host.Resume(t.Context(), p.auth) }()
			select {
			case <-p.entered:
			case err := <-resumed:
				t.Fatalf("recovery skipped judgment: %v", err)
			}
			registered := make(chan error, 1)
			start := time.Now()
			go func() { registered <- registerInventory(t.Context(), p.host, change, 64) }()
			select {
			case err := <-registered:
				t.Logf("64 declarations in %s while judge paused", time.Since(start))
				if err != nil {
					t.Error(err)
				}
			case <-time.After(2 * time.Second):
				t.Error("registration waited for an unrelated judgment")
				close(p.leave)
				<-resumed
				<-registered
				return
			}
			close(p.leave)
			if err := <-resumed; err != nil || len(p.filed) != 68 {
				t.Fatalf("resume: %v, filed %d", err, len(p.filed))
			}
		})
	}
}

type pausedProofLedger struct {
	*proofReplay
	enteredWrite, finishWrite chan struct{}
}

func (l *pausedProofLedger) AppendAuthorizedProofs(
	ctx context.Context,
	access proof.Access,
	in proof.Append,
) (proof.Receipt, error) {
	if in.Scope.Change == "first" {
		close(l.enteredWrite)
		<-l.finishWrite
	}
	return l.proofReplay.AppendAuthorizedProofs(ctx, access, in)
}

func TestProofRegistrationAcrossChanges(t *testing.T) {
	p := newProofReplay()
	ledger := &pausedProofLedger{p, make(chan struct{}), make(chan struct{})}
	p.host.Ledger = ledger
	a, b := make(chan error, 1), make(chan error, 1)
	go func() { a <- registerInventory(t.Context(), p.host, "first", 1) }()
	<-ledger.enteredWrite
	go func() { b <- registerInventory(t.Context(), p.host, "second", 1) }()
	select {
	case err := <-b:
		if err != nil {
			t.Error(err)
		}
		close(ledger.finishWrite)
	case <-time.After(2 * time.Second):
		t.Error("independent predecessor sequences serialized")
		close(ledger.finishWrite)
		<-b
	}
	if err := <-a; err != nil {
		t.Fatal(err)
	}
}

type singleRunReader struct{ *proofReplay }

func (*singleRunReader) Recoverable(context.Context, proof.RunAuthority) ([]proof.RunWork, error) {
	return nil, errors.New("scanned all reservations to refresh a single run")
}

func (r *singleRunReader) RecoverableRun(
	_ context.Context,
	_ proof.RunAuthority,
	fence proof.Fence,
) (proof.RunWork, error) {
	if fence != r.work.Fence {
		return proof.RunWork{}, proof.ErrStale
	}
	return r.work, nil
}

func TestProofRunTargetedRefresh(t *testing.T) {
	p := newProofReplay()
	p.host.Services.Ownership = &singleRunReader{p}
	d := runDriver{host: p.host, auth: p.auth, work: proof.RunWork{Fence: p.work.Fence}}
	if err := d.refresh(t.Context()); err != nil || d.work.Attempt == nil {
		t.Fatal("refresh", err)
	}
}
