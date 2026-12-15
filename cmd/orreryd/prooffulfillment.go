package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

const fulfillmentStage = "fulfillment"

// Coalesce committed wakes. The durable attention row covers shutdown and
// boot, including the interval between shipment and listener installation.
type fulfillmentCollector struct {
	stages *productionStages
	wake   chan struct{}
	seen   map[string]bool
}

func newFulfillmentCollector(p *productionStages) *fulfillmentCollector {
	return &fulfillmentCollector{stages: p, wake: make(chan struct{}, 1), seen: map[string]bool{}}
}

func (h *sessionHost) subscribeProofFlow(st *store.Store, wake func([]string)) *fulfillmentCollector {
	if h.proofStages == nil {
		h.subscribeFlowWake(st, wake)
		return nil
	}
	collector := newFulfillmentCollector(h.proofStages)
	h.subscribeFlowWake(st, func(ids []string) {
		wake(ids)
		collector.signal()
	})
	return collector
}

func (c *fulfillmentCollector) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *fulfillmentCollector) run(ctx context.Context, logger *slog.Logger) {
	c.signal()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.wake:
			if err := c.collect(ctx); err != nil && ctx.Err() == nil {
				logger.ErrorContext(ctx, "collect fulfillment", "error", err)
			}
		}
	}
}

func (c *fulfillmentCollector) collect(ctx context.Context) error {
	ids, err := c.stages.st.PendingFulfillments(ctx)
	if err != nil {
		return fmt.Errorf("list fulfillment: %w", err)
	}
	var gaps []error
	for _, id := range ids {
		delivery, readErr := c.stages.st.Delivery(ctx, &v1.DeliveryGetRequest{Contract: id})
		if readErr != nil {
			gaps = append(gaps, readErr)
			continue
		}
		if delivery.State != store.PhaseVerifying {
			continue
		}
		var missing []error
		for _, member := range delivery.Plan.Changes {
			if driveErr := c.member(ctx, delivery, member); driveErr != nil {
				missing = append(missing, fmt.Errorf("%s: %w", member.Id, driveErr))
			}
		}
		if gap := errors.Join(missing...); gap != nil {
			gaps = append(gaps, gap, c.stages.st.FulfillmentGap(ctx, delivery, gap.Error(), c.stages.host.fleetNow()))
		}
	}
	return errors.Join(gaps...)
}

func (c *fulfillmentCollector) member(
	ctx context.Context,
	delivery *v1.DeliveryRecord,
	member *v1.DeliveryChange,
) error {
	service := c.stages
	epic, err := service.st.Epic(ctx, member.Id)
	if err != nil {
		return fmt.Errorf("delivery member: %w", err)
	}
	if epic.ProofStages == nil {
		return nil
	}
	policy, err := epic.ProofStages.Policy(epic.ProofPin)
	if err != nil {
		return fmt.Errorf("delivery policy: %w", err)
	}
	var gaps []error
	for _, binding := range policy.Bindings {
		if binding.Stage != fulfillmentStage {
			continue
		}
		var claims []string
		for _, r := range delivery.Requirements {
			if r.Owner == epic.ID || slices.Contains(r.Contributors, epic.ID) {
				claims = append(claims, r.Id)
			}
		}
		if len(claims) == 0 {
			claims = []string{""}
		}
		for _, id := range claims {
			if runErr := c.receiver(ctx, epic, binding, id); runErr != nil {
				gaps = append(gaps, fmt.Errorf("claim %s: %w", id, runErr))
			}
		}
	}
	return errors.Join(gaps...)
}

func (c *fulfillmentCollector) receiver(
	ctx context.Context,
	epic store.ChangeRow,
	binding proof.StageBinding,
	id string,
) error {
	service := c.stages
	spec, auth, err := service.agreement(ctx, epic)
	if err != nil {
		return err
	}
	delivery, err := service.st.Delivery(ctx, &v1.DeliveryGetRequest{Change: epic.ID})
	if err != nil {
		return fmt.Errorf("delivery inputs: %w", err)
	}
	spec.Requirement = id
	spec, err = service.st.FulfillmentSpec(ctx, delivery, spec)
	if err != nil {
		return fmt.Errorf("freeze delivery: %w", err)
	}
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		return fmt.Errorf("delivery activation: %w", err)
	}
	key := proof.StageKey{Activation: activation, Stage: binding.Stage, Gate: binding.Gate}
	if c.seen[key.Key()] {
		return nil
	}
	registered, err := service.st.PrepareStage(ctx, auth, spec, binding)
	if err != nil {
		return fmt.Errorf("register delivery: %w", err)
	}
	c.seen[key.Key()] = true
	auth.Access.Stage = registered
	if checkErr := service.recheckFulfillment(ctx, auth); checkErr != nil {
		if !errors.Is(checkErr, proof.ErrStale) {
			return checkErr
		}
		// The prior receiver no longer describes the measured inputs. Keep
		// its observations and take a new evidence fence on the next pass.
		if retireErr := service.InvalidateStage(ctx, auth, registered.Activation, checkErr.Error()); retireErr != nil {
			return errors.Join(checkErr, retireErr)
		}
		c.signal()
		return nil
	}
	if driveErr := service.drive(ctx, auth, registered, spec, binding, nil); driveErr != nil {
		return driveErr
	}
	return service.checkFulfillment(ctx, auth, epic, binding)
}

// Recovery can find a completed review without a progress pointer. Check the
// receiving inputs again before treating that review or exclusion as current.
func (p *productionStages) checkFulfillment(
	ctx context.Context,
	auth proof.RunAuthority,
	epic store.ChangeRow,
	binding proof.StageBinding,
) error {
	key := auth.Access.Stage
	rows, err := p.InspectDelivery(ctx, auth, key.Activation)
	if err != nil {
		return fmt.Errorf("inspect fulfillment: %w", err)
	}
	due := dueObligations(epic, binding)
	for _, row := range rows {
		if row.Key != key || !row.Resolved() {
			continue
		}
		due = slices.DeleteFunc(due, func(id string) bool { return id == row.Obligation })
	}
	if len(due) > 0 {
		return fmt.Errorf("missing reviewed evidence for %v", due)
	}
	return nil
}

func (p *productionStages) recheckFulfillment(ctx context.Context, auth proof.RunAuthority) error {
	key := auth.Access.Stage
	rows, err := p.InspectDelivery(ctx, auth, key.Activation)
	if err != nil {
		return fmt.Errorf("recover fulfillment: %w", err)
	}
	for _, row := range rows {
		if row.Key != key || !row.Resolved() {
			continue
		}
		if checkErr := p.checkReceiver(ctx, auth, row); checkErr != nil {
			return fmt.Errorf("%s: %w", row.Obligation, checkErr)
		}
	}
	return nil
}

func (p *productionStages) checkReceiver(ctx context.Context, auth proof.RunAuthority, row proof.StageProgress) error {
	services := p.host.proofRuns.Services
	if ex := row.Exclusion; ex != nil {
		req := proof.InputRequest{Receiver: ex.Request.GetRequest().Receiver, Requested: ex.Manifest.GetManifest()}
		resolved, err := services.Resolver.Resolve(ctx, auth, req)
		if err != nil {
			return fmt.Errorf("recheck exclusion: %w", err)
		}
		if !proto.Equal(resolved.Actual, req.Requested) ||
			!slices.Equal(resolved.Unknowns, req.Requested.GetCoverage().GetGaps()) {
			return proof.ErrStale
		}
		return nil
	}
	if row.Verdicts == nil {
		return proof.ErrUnavailable
	}
	if err := services.Application.Check(
		ctx,
		auth,
		auth.Access.Principal.ID,
		row.ApplicationID,
		row.Verdicts.Receiver,
	); err != nil {
		return fmt.Errorf("recheck application: %w", err)
	}
	return nil
}
