package interpret

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

const shipperSchema = `{"type":"object","additionalProperties":false,"properties":{
"status":{"type":"string","enum":["done"]},"members":{"type":"array","items":{"type":"string"}},
"reason":{"type":"string"},"reconsider":{"type":"integer"}},"required":["status","members","reason","reconsider"]}`

type shipperReturn struct {
	Status, Reason string
	Members        []string
	Reconsider     int64
}

func (r *Runner) shippingDeadline(id string, d store.Shipping) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.shippingTimers == nil {
		r.shippingTimers = make(map[string]string)
	}
	if r.shippingTimers[id] == d.ID {
		return
	}
	r.shippingTimers[id] = d.ID
	r.afterFunc(d.Reconsider.Sub(r.now()), func() {
		r.mu.Lock()
		current := r.shippingTimers[id] == d.ID && !r.stopped
		if current {
			delete(r.shippingTimers, id)
		}
		r.mu.Unlock()
		if current {
			r.Wake([]string{id})
		}
	})
}

func (r *Runner) shippingInstructions(ctx context.Context, queue []store.ShippingEntry) (string, error) {
	var b strings.Builder
	for _, entry := range queue {
		instruction, err := r.store.ShippingInstructions(ctx, entry.ID)
		if err != nil {
			return "", fmt.Errorf("shipping instructions for %s: %w", entry.ID, err)
		}
		if instruction != "" {
			fmt.Fprintf(&b, "%s: %s\n", entry.ID, instruction)
		}
	}
	return b.String(), nil
}

// Only one Change hosts the decision. Ordering elects a caller, never a
// publication order. The Shipper can choose any ready subset or wait.
func (r *Runner) selectShipment(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) (bool, error) {
	queue, err := r.store.ShippingQueue(ctx, epic.ID)
	if err != nil {
		return false, fmt.Errorf("read shipping queue: %w", err)
	}
	var ready []store.ShippingEntry
	for _, e := range queue {
		if e.Phase == store.PhaseReleasing && e.Last.State == store.ShippingSelected {
			d := e.Last
			if len(d.Members) == 0 || d.Members[0] != epic.ID {
				return false, nil
			}
			members, checkErr := store.SelectedShipping(queue, d)
			if checkErr != nil {
				return false, fmt.Errorf("read selected Changes: %w", checkErr)
			}
			if len(members) > 1 {
				return false, r.prepareShipment(ctx, epic, d, members, at)
			}
			return true, nil
		}
		if e.Phase == store.PhaseClean && !e.Blocked {
			return false, nil
		}
		if e.Ready() {
			ready = append(ready, e)
		}
	}
	if len(ready) == 0 || ready[0].ID != epic.ID {
		return false, nil
	}
	return false, r.decideShipment(ctx, epic, act, at, queue, ready)
}

func (r *Runner) decideShipment(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	at time.Time,
	queue, ready []store.ShippingEntry,
) error {
	instructions, err := r.shippingInstructions(ctx, queue)
	if err != nil {
		return err
	}
	input := store.ShippingInput(queue)
	owner := fmt.Sprintf("%x", sha256.Sum256([]byte(instructions)))
	last := ready[0].Last
	if last.State == store.ShippingWaiting && last.Input == input && last.Instructions == owner &&
		at.Before(last.Reconsider) {
		r.shippingDeadline(epic.ID, last)
		return nil
	}
	d := store.Shipping{Target: epic.Repository, Input: input, Instructions: owner, State: store.ShippingSelected}
	d.ID = store.NodeWorkID(act.Run.ID, act.Run.Attempt, "shipper "+input+owner+last.ID)
	if len(queue) == 1 && instructions == "" && last.State == "" {
		d.Members = []string{epic.ID}
		d.Reason = "Standing release authority covers this reviewed Change. No competing contribution or deployment is pending."
	} else {
		if d.Branch, d.Origin, err = r.shippingTarget(ctx, epic); err != nil {
			return r.shippingStop(ctx, epic, act, at, err)
		}
		d.ID = store.NodeWorkID(d.ID, act.Run.Attempt, d.Branch+" "+d.Origin)
		row, readErr := r.store.Step(ctx, d.ID)
		if errors.Is(readErr, store.ErrNoStep) {
			return r.startShipper(ctx, epic, act, at, queue, instructions, d)
		}
		if readErr != nil {
			return fmt.Errorf("read Shipper judgment: %w", readErr)
		}
		if row.End == "" {
			return nil
		}
		var decision shipperReturn
		if row.End != releaseDone || row.Epic != epic.ID || row.Schema != shipperSchema || !row.ReadOnly ||
			json.Unmarshal(
				[]byte(row.Result),
				&decision,
			) != nil || decision.Status != releaseDone || strings.TrimSpace(decision.Reason) == "" {
			return r.shippingStop(ctx, epic, act, at, errors.New("no completed Shipper decision"))
		}
		d.Reason, d.Members = decision.Reason, decision.Members
		if len(d.Members) == 0 {
			d.State = store.ShippingWaiting
			d.Reconsider = time.Unix(decision.Reconsider, 0)
		}
	}
	if d.State == store.ShippingSelected {
		current, readErr := r.shippingInstructions(ctx, queue)
		if readErr != nil {
			return readErr
		}
		if current != instructions {
			r.Wake([]string{epic.ID})
			return nil
		}
		d.Mandate, err = r.shippingMandate(ctx, d)
		if err != nil {
			return err
		}
	}
	if err = r.store.DecideShipping(ctx, epic.ID, queue, d, at); errors.Is(err, proof.ErrStale) {
		r.Wake([]string{epic.ID})
		return nil
	}
	if err != nil {
		return r.shippingStop(ctx, epic, act, at, err)
	}
	r.Wake(d.Members)
	return nil
}

func (r *Runner) shippingTarget(ctx context.Context, epic store.ChangeRow) (string, string, error) {
	host, err := r.hostOf(epic)
	if err != nil {
		return "", "", err
	}
	return r.lsRemoteHead(ctx, host, epic.Repository)
}

func (r *Runner) shippingStop(ctx context.Context, epic store.ChangeRow, act Action, at time.Time, cause error) error {
	act.Output = "Shipper: " + cause.Error()
	return r.stopRelease(ctx, epic, act, at)
}

func (r *Runner) startShipper(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	at time.Time,
	queue []store.ShippingEntry,
	instructions string,
	d store.Shipping,
) error {
	role, err := roles.GetOr(r.getenv, "shipper", roleJudge)
	if err != nil {
		return r.shippingStop(ctx, epic, act, at, err)
	}
	var b strings.Builder
	fmt.Fprintf(
		&b,
		`Choose what to ship now under standing release authority. Owner (17 December 2026) “a shipper decides what gets bundled together, what's coming down the pipeline, and when/why to release?” Owner (19 December 2026) “Agreed on the Shipper design.”
Weigh dependencies, age, urgency, risk, compatibility and cost of waiting. Inspect repository history read-only as needed. Keep mandatory checks, independent review, holds and deployment verification. Never infer running builds from queued updates. Return ready Change IDs in members, first as publisher, and the reason and timing. Only bundle identical project effects on one checkout. For a wait give no members and a future Unix reconsider time with the reason and awaited event. Arrivals or changed instructions also reopen a wait. For immediate release set reconsider to 0.
Now %d. Target %s %s at %s. Owner instructions:
%s
`,
		at.Unix(),
		d.Target,
		d.Branch,
		d.Origin,
		instructions,
	)
	for _, e := range queue {
		var targets []string
		for _, step := range e.Steps {
			if !slices.Contains(targets, step.Target) {
				targets = append(targets, step.Target)
			}
		}
		fmt.Fprintf(
			&b,
			"%s %q contract %s v%d plan %d, %s since %d, ready=%t, tip %s on %s, destinations %q, dependencies %s. Previous decision %s\n",
			e.ID,
			e.Title,
			e.Contract,
			e.Version,
			e.Plan,
			e.Phase,
			e.Since,
			e.Ready(),
			e.Tip,
			e.Host,
			targets,
			e.Dependencies,
			e.Last.Reason,
		)
	}
	_, err = r.steps.Start(
		ctx,
		enginehost.StepStart{
			ID:        d.ID,
			Agent:     role.Name,
			Prompt:    withDecisions(b.String(), epic),
			Schema:    shipperSchema,
			Workspace: epic.Repository,
			Revision:  epic.StoredBase,
			ReadOnly:  true,
			DoneValue: releaseDone,
			Epic:      epic.ID,
			Task:      act.Path,
			Purpose:   "Select reviewed contributions for publication.",
			Role:      "shipper",
		},
	)
	if err != nil {
		return r.shippingStop(ctx, epic, act, at, err)
	}
	return nil
}

func (r *Runner) shippingMandate(ctx context.Context, d store.Shipping) (string, error) {
	members := make([]store.ShippingEntry, len(d.Members))
	for i, id := range d.Members {
		members[i].ID = id
	}
	text, err := r.shippingInstructions(ctx, members)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text))), nil
}
