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

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

const shipperSchema = `{"type":"object","additionalProperties":false,"properties":{
"status":{"type":"string","enum":["done"]},"members":{"type":"array","items":{"type":"string"}},
"reason":{"type":"string"},"reconsider":{"type":"integer"}},"required":["status","members","reason","reconsider"]}`

type shipperReturn struct {
	Status     string   `json:"status"`
	Reason     string   `json:"reason"`
	Members    []string `json:"members"`
	Reconsider int64    `json:"reconsider"`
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

func shippingInstructions(queue []store.ShippingEntry) (string, time.Time, error) {
	var b strings.Builder
	var expiry time.Time
	for _, entry := range queue {
		d := entry.Direction
		if d.Text == "" {
			continue
		}
		fmt.Fprintf(
			&b,
			"%s, %q at %s: %q",
			entry.ID,
			entry.DirectionBy,
			time.Unix(entry.DirectionAt, 0).UTC().Format(time.RFC3339),
			d.Text,
		)
		if d.Until != "" {
			at, err := time.Parse(time.RFC3339, d.Until)
			if err != nil {
				return "", time.Time{}, fmt.Errorf("read %s instruction expiry: %w", entry.ID, err)
			}
			if expiry.IsZero() || at.Before(expiry) {
				expiry = at
			}
			fmt.Fprintf(&b, " (until %s)", d.Until)
		}
		b.WriteByte('\n')
	}
	return b.String(), expiry, nil
}

// Only one Change hosts the decision. Ordering elects a caller, never a
// publication order. The Shipper can choose any ready subset or wait.
func (r *Runner) selectShipment(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) (bool, error) {
	queue, err := r.store.ShippingQueue(ctx, epic.ID, at)
	if err != nil {
		return false, fmt.Errorf("read shipping queue: %w", err)
	}
	r.watchShipping(epic.ID, queue)
	for _, e := range queue {
		if e.ID == epic.ID && e.Last.State == "" {
			return false, r.registerShipping(ctx, epic, act, at)
		}
	}
	for _, e := range queue {
		if e.Phase == store.PhaseReleasing && e.Last.State == store.ShippingSelected {
			return r.resumeShipping(ctx, epic, queue, e.Last, at)
		}
	}
	ready := shippingReady(queue)
	if len(ready) == 0 || ready[0].ID != epic.ID {
		return false, nil
	}
	return false, r.decideShipment(ctx, epic, act, at, queue, ready)
}

func shippingReady(queue []store.ShippingEntry) []store.ShippingEntry {
	var ready []store.ShippingEntry
	for _, e := range queue {
		if (e.Phase == store.PhaseClean && !e.Blocked) || (e.Ready() && e.Last.State == "") {
			return nil
		}
		if e.Ready() {
			ready = append(ready, e)
		}
	}
	return ready
}

func (r *Runner) decideShipment(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	at time.Time,
	queue, ready []store.ShippingEntry,
) error {
	instructions, expiry, err := shippingInstructions(queue)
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
	d := store.Shipping{
		Target:       epic.Repository,
		Destination:  last.Destination,
		Input:        input,
		Instructions: owner,
		State:        store.ShippingSelected,
	}
	d.ID = store.NodeWorkID(act.Run.ID, act.Run.Attempt, "shipper "+input+owner+last.ID)
	if len(queue) == 1 && instructions == "" && last.State == store.ShippingReady {
		d.Members = []string{epic.ID}
		d.Reason = "Standing release authority covers this reviewed Change. No competing contribution or deployment is pending."
	} else {
		if answered, readErr := r.shipperJudgment(
			ctx,
			epic,
			act,
			at,
			queue,
			instructions,
			&d,
		); readErr != nil ||
			!answered {
			return readErr
		}
	}
	if d.State == store.ShippingWaiting && !expiry.IsZero() && expiry.Before(d.Reconsider) {
		d.Reconsider = expiry
	}
	return r.recordShipment(ctx, epic, act, at, queue, d)
}

func (r *Runner) recordShipment(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	at time.Time,
	queue []store.ShippingEntry,
	d store.Shipping,
) error {
	var err error
	if d.State == store.ShippingSelected {
		d.Mandate = shippingMandate(queue, d.Members)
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
	observations string,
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
Now %s (Unix %d). Current Git targets by Change:
%sShipping instructions:
%s
`,
		at.UTC().Format(time.RFC3339),
		at.Unix(),
		observations,
		instructions,
	)
	if contextErr := r.describeShippingContext(ctx, queue, &b); contextErr != nil {
		return contextErr
	}
	for _, e := range queue {
		var targets []string
		for _, step := range e.Steps {
			if !slices.Contains(targets, step.Target) {
				targets = append(targets, step.Target)
			}
		}
		fmt.Fprintf(
			&b,
			"%s %q contract %s v%d plan %d, %s since %d, ready=%t, tip %s on %s checkout %q, destinations %q, dependencies %s. Previous decision %s\n",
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
			e.Repository,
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
			Unjudged:  true,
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

// The queue transaction validates the full input at selection. Once selected,
// only the chosen members' instructions can reopen the group.
func shippingMandate(queue []store.ShippingEntry, members []string) string {
	directions := make(map[string]store.ShippingDirection, len(queue))
	for _, e := range queue {
		directions[e.ID] = e.Direction
	}
	var b strings.Builder
	for _, id := range members {
		d := directions[id]
		fmt.Fprintf(&b, "%q %q %q\n", id, d.Text, d.Until)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(b.String())))
}

func (r *Runner) resumeShipping(
	ctx context.Context,
	epic store.ChangeRow,
	queue []store.ShippingEntry,
	d store.Shipping,
	at time.Time,
) (bool, error) {
	if len(d.Members) == 0 || d.Members[0] != epic.ID {
		return false, nil
	}
	members, err := store.SelectedShipping(queue, d)
	if err != nil {
		return false, fmt.Errorf("read selected Changes: %w", err)
	}
	if len(members) > 1 {
		return false, r.prepareShipment(ctx, epic, d, members, at)
	}
	return true, nil
}

func (r *Runner) shipperJudgment(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	at time.Time,
	queue []store.ShippingEntry,
	instructions string,
	d *store.Shipping,
) (bool, error) {
	targets, observations, err := r.shippingTargets(ctx, queue)
	if err != nil {
		return false, r.shippingStop(ctx, epic, act, at, err)
	}
	d.ID = store.NodeWorkID(d.ID, act.Run.Attempt, observations)
	row, readErr := r.store.Step(ctx, d.ID)
	if errors.Is(readErr, store.ErrNoStep) {
		return false, r.startShipper(ctx, epic, act, at, queue, instructions, *d, observations)
	}
	if readErr != nil {
		return false, fmt.Errorf("read Shipper judgment: %w", readErr)
	}
	if row.End == "" {
		return false, nil
	}
	var decision shipperReturn
	if row.End != releaseDone || row.Epic != epic.ID || row.Schema != shipperSchema || !row.ReadOnly ||
		json.Unmarshal(
			[]byte(row.Result),
			&decision,
		) != nil || decision.Status != releaseDone || strings.TrimSpace(decision.Reason) == "" {
		return false, r.shippingStop(ctx, epic, act, at, errors.New("no completed Shipper decision"))
	}
	d.Reason, d.Members = decision.Reason, decision.Members
	if len(d.Members) == 0 {
		d.State = store.ShippingWaiting
		d.Reconsider = time.Unix(decision.Reconsider, 0)
	} else {
		target := targets[d.Members[0]]
		d.Target, d.Destination, d.Origin, d.Branch = target.Target, target.Destination, target.Origin, target.Branch
	}
	return true, nil
}

// Bind a fresh judgment to the observed heads of all eligible checkouts.
// The publisher need not be the Change that hosted the decision.
func (r *Runner) shippingTargets(
	ctx context.Context,
	queue []store.ShippingEntry,
) (map[string]store.Shipping, string, error) {
	var summary strings.Builder
	targets := make(map[string]store.Shipping)
	seen := make(map[[2]string]store.Shipping)
	for _, e := range queue {
		if !e.Ready() {
			continue
		}
		key := [2]string{e.Host, e.Repository}
		target, ok := seen[key]
		if !ok {
			host, err := r.hostOf(store.ChangeRow{Host: e.Host, ID: e.ID})
			if err != nil {
				return nil, "", err
			}
			branch, head, err := r.lsRemoteHead(ctx, host, e.Repository)
			if err != nil {
				return nil, "", err
			}
			target = store.Shipping{Target: e.Repository, Branch: branch, Origin: head, Destination: e.Last.Destination}
			seen[key] = target
		}
		targets[e.ID] = target
		fmt.Fprintf(&summary, "%s %s at %s\n", e.ID, target.Branch, target.Origin)
	}
	return targets, summary.String(), nil
}

func (r *Runner) describeShippingContext(ctx context.Context, queue []store.ShippingEntry, b *strings.Builder) error {
	var repos []string
	for _, e := range queue {
		if !slices.Contains(repos, e.Repository) {
			repos = append(repos, e.Repository)
		}
	}
	landings, reports, err := r.store.ShippingContext(ctx, repos)
	if err != nil {
		return fmt.Errorf("read release context: %w", err)
	}
	for _, l := range landings {
		fmt.Fprintf(b, "Latest landing %q %s at %d tag %q.\n", l.Repository, l.ID, l.At, l.Tag)
	}
	for _, report := range reports {
		var beat fleetv1.Heartbeat
		if proto.Unmarshal(report.Heartbeat, &beat) == nil && beat.GetBuild() != "" {
			fmt.Fprintf(
				b,
				"Host %q reported running build %q at %d.\n",
				report.Host,
				beat.GetBuild(),
				report.Heard.Unix(),
			)
		}
	}
	return nil
}
