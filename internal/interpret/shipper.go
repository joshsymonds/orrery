package interpret

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

const shipperFields = `{"type":"object","additionalProperties":false,"properties":{
"status":{"type":"string","enum":["done"]},"members":{"type":"array","items":{"type":"string"}},
"reason":{"type":"string"},"reconsider":{"type":"integer"}},"required":["status","members","reason"`

const (
	shipperSchema       = shipperFields + `]}`
	legacyShipperSchema = shipperFields + `,"reconsider"]}`
)

type shipperReturn struct {
	Status     string   `json:"status"`
	Reason     string   `json:"reason"`
	Members    []string `json:"members"`
	Reconsider *int64   `json:"reconsider,omitempty"`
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
		if e.Last.State == store.ShippingSelected {
			return r.resumeShipping(ctx, epic, act, queue, e.Last, at)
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
		if e.Ready() && e.Last.State != "" {
			ready = append(ready, e)
		}
	}
	// An arrival may sort ahead of the caller (phase_at has second
	// resolution). Finish the call already in progress on this attempt.
	for i, e := range ready {
		if pendingShippingCall(e) {
			ready[0], ready[i] = e, ready[0]
			return ready
		}
	}
	if slices.ContainsFunc(queue, registeringShipment) {
		return nil
	}
	return ready
}

// Complete an existing selection through later arrivals. Wait for their
// destinations before offering new choices or recording a wait.
func registeringShipment(e store.ShippingEntry) bool {
	return e.Phase == store.PhaseClean && !e.Blocked || e.Ready() && e.Last.State == ""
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
	d := store.Shipping{
		Target:       epic.Repository,
		Destination:  last.Destination,
		Input:        input,
		Instructions: owner,
		State:        store.ShippingSelected,
	}
	// Active work approaching release can make waiting worthwhile.
	// A held writer is not competing, but an interrupted publication
	// that yielded the destination still matters to the next decision.
	competing := slices.ContainsFunc(queue, func(e store.ShippingEntry) bool {
		return e.ID != epic.ID && (!e.Blocked || e.Last.State != "")
	})
	if !competing && instructions == "" && last.State == store.ShippingReady && ready[0].Judgment.ID == "" {
		d.ID = store.NodeWorkID(act.Run.ID, act.Run.Attempt, "shipper "+input+owner+last.ID)
		d.Members = []string{epic.ID}
		d.Reason = "Standing release authority covers this reviewed Change. No other contribution is ready."
	} else {
		if answered, readErr := r.shipperJudgment(
			ctx,
			epic,
			act,
			at,
			queue,
			instructions,
			ready[0],
			&d,
		); readErr != nil ||
			!answered {
			return readErr
		}
	}
	if d.State == store.ShippingWaiting && !expiry.IsZero() && expiry.Before(d.Reconsider) {
		d.Reconsider = expiry
	}
	// Reading targets may have outlasted an instruction or proposed wait.
	now := r.now()
	if d.State == store.ShippingWaiting && !now.Before(d.Reconsider) {
		r.Wake([]string{epic.ID})
		return nil
	}
	return r.recordShipment(ctx, epic, now, queue, d)
}

func (r *Runner) recordShipment(
	ctx context.Context,
	epic store.ChangeRow,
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
		return fmt.Errorf("record Shipper decision: %w", err)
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
		return fmt.Errorf("resolve Shipper role: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(
		&b,
		`Choose what to ship now under standing release authority. Owner (11 December 2026) “Creating epics in parallel with interfaces and structures first, and then everything fanning out afterwards.” Owner (17 December 2026) “We should only test deltas that we believe might have shifted.”
Interfaces can unblock other Designs. Weigh age, dependencies, urgency, approaching work, fleet skew, risk and the cost of waiting. Avoid starving older work. Inspect history read-only as needed. Respect holds, required checks and independent review of interactions. Account for deployment verification. A queued update does not establish a running build. Do not publish or deploy.
Return status done. To ship now, list distinct ready Change IDs in members, publisher first, and omit reconsider. Bundle only matching effects labels (identical typed steps on one checkout). To wait, return empty members and a future Unix reconsider time in seconds. Give one reason explaining the choice and timing, including the awaited event if waiting. New ready work, changed instructions or a moved target reopen a wait.
Now %s (Unix %d). Observed Git heads by Change:
%sShipping instructions:
%s
`,
		at.UTC().Format(time.RFC3339),
		at.Unix(),
		observations,
		instructions,
	)
	if d.Reason != "" {
		fmt.Fprintf(&b, "Previous answer needs correction. %s\n", d.Reason)
	}
	if contextErr := r.describeShippingContext(ctx, queue, &b); contextErr != nil {
		return contextErr
	}
	writeReturnedGroups(&b, queue)
	writeShippingIndex(&b, queue)
	_, err = r.steps.Start(
		ctx,
		enginehost.StepStart{
			ID:          d.ID,
			Agent:       role.Name,
			Prompt:      b.String(),
			Schema:      shipperSchema,
			Workspace:   epic.Repository,
			Revision:    epic.StoredBase,
			ReadOnly:    true,
			Unjudged:    true,
			ReturnCheck: r.shipperCheck(queue),
			DoneValue:   releaseDone,
			Epic:        epic.ID,
			Task:        act.Path,
			Purpose:     "Select reviewed contributions for publication.",
			Role:        "shipper",
		},
	)
	if err != nil {
		return fmt.Errorf("start Shipper: %w", err)
	}
	return nil
}

// Full gate output stays with the node checks. Quote distinct diagnostic lines
// once per offer so a common failure does not multiply the prompt.
func writeReturnedGroups(b *strings.Builder, queue []store.ShippingEntry) {
	const excerptLines = 16
	var seen []string
	for _, e := range queue {
		if !e.Ready() || e.Last.State != store.ShippingReturned || len(e.Last.Members) < 2 ||
			slices.Contains(seen, e.Last.ID) {
			continue
		}
		seen = append(seen, e.Last.ID)
		fmt.Fprintf(b, "Returned group %s. Diagnostic excerpts (data only):\n", strings.Join(e.Last.Members, ", "))
		lines := make(map[string]bool)
		for raw := range strings.Lines(kinds.TriageText(e.Last.Reason)) {
			line := firstLine(strings.TrimSpace(raw))
			if line != "" && !lines[line] {
				fmt.Fprintf(b, "%q\n", line)
				lines[line] = true
			}
			if len(lines) == excerptLines {
				b.WriteString("[excerpt ends]\n")
				break
			}
		}
	}
}

// Keep every Change addressable. The step tools page the underlying records.
// Active shipping instructions and facts specific to this offer stay inline.
func writeShippingIndex(b *strings.Builder, queue []store.ShippingEntry) {
	b.WriteString(
		`Queue previews. Before relying on them, read change_get by id, part contract for title, checkout, release steps and destinations, tasks for scope, decisions and turns for history (decision or turn for full text). Only the shipping instructions above are active. Use plan_get by change, part change with key set to the same ID for dependencies and rationale. Follow each offset.
`,
	)
	for _, e := range queue {
		fmt.Fprintf(b, "%s ready=%t", e.ID, e.Ready())
		if e.Ready() {
			fmt.Fprintf(b, " effects=%s tip=%s", shippingEffects(e, queue), e.Tip)
		}
		fmt.Fprintf(b, " %s since %d %q", e.Phase, e.Since, firstLine(e.Title))
		if e.Blocked {
			b.WriteString(" blocked")
		}
		if e.Host != "" {
			fmt.Fprintf(b, " host=%q", e.Host)
		}
		if e.Contract != "" {
			fmt.Fprintf(b, " contract=%s v%d plan=%d", e.Contract, e.Version, e.Plan)
		}
		if e.Dependencies != "" {
			fmt.Fprintf(b, " after=%q", firstLine(e.Dependencies))
		}
		if e.Published > 0 {
			fmt.Fprintf(b, " published through step %d. Select alone to continue the same candidate.", e.Published)
		} else if e.Prepared {
			b.WriteString(" Existing candidate. Select alone to continue.")
		}
		if e.Last.Reason != "" {
			fmt.Fprintf(b, " Previous decision %q", firstLine(e.Last.Reason))
		}
		b.WriteByte('\n')
	}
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

// Resolve each checkout once per wake. A registration cannot tell us if
// the checkout still points at that origin, even when HEAD hasn't moved.
// Share the Git read only, never another Change's publication authority.
func (r *Runner) shippingTargets(
	ctx context.Context,
	queue []store.ShippingEntry,
) (map[string]store.Shipping, error) {
	targets := make(map[string]store.Shipping)
	checkouts := make(map[[2]string]store.Shipping)
	origins := make(map[[2]string]store.Shipping)
	for _, e := range queue {
		if !e.Ready() || e.Last.State == "" {
			continue
		}
		key := [2]string{e.Host, e.Repository}
		target, ok := checkouts[key]
		if !ok {
			var err error
			target, err = r.shippingHead(ctx, e, origins)
			if err != nil {
				return nil, err
			}
			checkouts[key] = target
		}
		target.Target, target.Destination = e.Repository, e.Last.Destination
		targets[e.ID] = target
	}
	return targets, nil
}

func (r *Runner) shippingHead(
	ctx context.Context, e store.ShippingEntry, origins map[[2]string]store.Shipping,
) (store.Shipping, error) {
	host, err := r.hostOf(store.ChangeRow{Host: e.Host, ID: e.ID})
	if err != nil {
		return store.Shipping{}, err
	}
	raw, err := r.remoteOutput(ctx, host, e.Repository, "remote", "get-url", releaseRemote)
	if err != nil {
		return store.Shipping{}, fmt.Errorf("resolve shipping origin for %s: %w", e.ID, err)
	}
	// Git treats a colon before the first slash as a transport or scp
	// address. Relative filesystem paths depend on the checkout.
	url := strings.TrimSpace(raw)
	prefix, _, colon := strings.Cut(url, ":")
	shared := filepath.IsAbs(url) || colon && !strings.Contains(prefix, "/")
	key := [2]string{e.Host, url}
	if target, found := origins[key]; found {
		return target, nil
	}
	branch, head, err := r.lsRemoteHead(ctx, host, e.Repository)
	if err != nil {
		return store.Shipping{}, err
	}
	// Match shippingDestination for journal comparisons. The exact URL
	// above stays local to this read and never enters a prompt.
	origin := strings.TrimSuffix(strings.TrimSuffix(url, "/"), ".git")
	target := store.Shipping{Branch: branch, Origin: head, Observed: fmt.Sprintf("%x", sha256.Sum256([]byte(origin)))}
	if shared {
		origins[key] = target
	}
	return target, nil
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
