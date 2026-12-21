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

	"github.com/joshsymonds/orrery/internal/store"
)

// Finish the host's outstanding read before considering another. No Git
// read or second session is needed for queue wakes while it is running.
func (r *Runner) shipperJudgment(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	at time.Time,
	queue []store.ShippingEntry,
	instructions string,
	host store.ShippingEntry,
	d *store.Shipping,
) (bool, error) {
	row, err := r.readShippingCall(ctx, host)
	if err != nil || row.ID != "" && row.End == "" {
		return false, err
	}
	targets, err := r.shippingTargets(ctx, queue)
	if err != nil {
		return false, fmt.Errorf("observe shipping targets: %w", err)
	}
	observations := shippingObservations(queue, targets)
	d.Observed = fmt.Sprintf("%x", sha256.Sum256([]byte(observations)))
	last := host.Last
	if waitingForShipping(last, *d, at) {
		r.shippingDeadline(epic.ID, last)
		return false, nil
	}
	offered := offeredShipping(queue, host.Judgment, act.Run, d.Instructions, targets, row)
	if offered != nil {
		if err = checkShippingRow(row, epic.ID, act.Path); err != nil {
			return false, r.shippingStop(ctx, epic, act, at, err)
		}
		if acceptShippingDecision(row, offered, targets, at, queue, d) {
			return true, nil
		}
	}
	if slices.ContainsFunc(queue, registeringShipment) {
		return false, nil
	}
	j := host.Judgment
	if row.ID != "" || !pendingShippingCall(host) ||
		j.ID != shippingCallID(act.Run, j.Position, queue, d.Instructions, observations) {
		j.Position++
		j.ID = shippingCallID(act.Run, j.Position, queue, d.Instructions, observations)
		if recordErr := r.recordShippingCall(ctx, epic.ID, act.Run.Attempt, j, queue, at); recordErr != nil {
			return false, recordErr
		}
	}
	d.ID = j.ID
	return false, r.startShipper(ctx, epic, act, at, queue, instructions, *d, shippingHeadIndex(queue, targets))
}

func waitingForShipping(last, current store.Shipping, at time.Time) bool {
	return last.State == store.ShippingWaiting && last.Input == current.Input &&
		last.Instructions == current.Instructions &&
		last.Observed == current.Observed &&
		at.Before(last.Reconsider)
}

func pendingShippingCall(host store.ShippingEntry) bool {
	return host.Judgment.ID != "" && host.Judgment.ID != host.Last.ID
}

func (r *Runner) readShippingCall(ctx context.Context, host store.ShippingEntry) (store.StepRow, error) {
	if !pendingShippingCall(host) {
		return store.StepRow{}, nil
	}
	row, err := r.store.Step(ctx, host.Judgment.ID)
	if errors.Is(err, store.ErrNoStep) {
		// No step was created. Retry this same journal position on a wake.
		return store.StepRow{}, nil
	}
	if err != nil {
		return store.StepRow{}, fmt.Errorf("read Shipper judgment: %w", err)
	}
	return row, nil
}

func checkShippingRow(row store.StepRow, epic, path string) error {
	if row.Epic != epic || row.Task != path || !row.ReadOnly ||
		(row.Schema != shipperSchema && row.Schema != legacyShipperSchema) {
		return errors.New("wrong owner or scope for Shipper judgment")
	}
	if row.End != releaseDone {
		return fmt.Errorf("judgment ended %q: %s", row.End, row.Reason)
	}
	return nil
}

func offeredShipping(
	queue []store.ShippingEntry,
	j store.ShippingJudgment,
	run store.NodeRun,
	owner string,
	targets map[string]store.Shipping,
	row store.StepRow,
) []store.ShippingEntry {
	if row.ID == "" || row.End == "engine_restarted" {
		return nil
	}
	offered := slices.DeleteFunc(slices.Clone(queue), func(e store.ShippingEntry) bool {
		return e.Ready() && !slices.Contains(j.Ready, e.ID)
	})
	if j.ID != shippingCallID(run, j.Position, offered, owner, shippingObservations(offered, targets)) {
		return nil
	}
	return offered
}

func shippingObservations(queue []store.ShippingEntry, targets map[string]store.Shipping) string {
	var summary strings.Builder
	for _, e := range queue {
		if target, ok := targets[e.ID]; ok {
			fmt.Fprintf(&summary, "%s %s at %s\n", e.ID, target.Branch, target.Origin)
			// Keep existing offers and waits stable on their registered origin.
			if target.Observed != target.Destination {
				fmt.Fprintf(&summary, "origin %s\n", target.Observed)
			}
		}
	}
	return summary.String()
}

// Group identical observations for display only. The wait and offer above
// still bind each Change to its own branch and head in journal order.
func shippingHeadIndex(queue []store.ShippingEntry, targets map[string]store.Shipping) string {
	type observation struct{ destination, observed, label string }
	var heads []observation
	ids := make(map[observation][]string)
	for _, e := range queue {
		if t, ok := targets[e.ID]; ok {
			head := observation{t.Destination, t.Observed, t.Branch + " at " + t.Origin}
			if t.Observed != t.Destination {
				head.label += " (origin changed since registration, publication will stop at launch until restored or re-registered)"
			}
			if ids[head] == nil {
				heads = append(heads, head)
			}
			ids[head] = append(ids[head], e.ID)
		}
	}
	var b strings.Builder
	for _, head := range heads {
		fmt.Fprintf(&b, "%s %s\n", strings.Join(ids[head], ", "), head.label)
	}
	return b.String()
}

// A new arrival can wait for the next group. The offered contributions,
// their previous decisions, instructions and observed Git heads must all
// still match. A returned group therefore cannot replay an earlier answer.
func shippingCallID(run store.NodeRun, position int64, queue []store.ShippingEntry, owner, observations string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "shipper %d %s %s %s", position, store.ShippingInput(queue), owner, observations)
	for _, e := range queue {
		if e.Ready() {
			fmt.Fprintf(&b, " %q", e.Last.ID)
		}
	}
	return store.NodeWorkID(run.ID, run.Attempt, b.String())
}

// Journal the offered IDs before starting. A crash between these writes
// leaves no step and hence no answer to credit.
func (r *Runner) recordShippingCall(
	ctx context.Context,
	id string,
	attempt int64,
	j store.ShippingJudgment,
	queue []store.ShippingEntry,
	at time.Time,
) error {
	j.Ready = nil
	for _, e := range queue {
		if e.Ready() {
			j.Ready = append(j.Ready, e.ID)
		}
	}
	data, err := json.Marshal(j)
	if err != nil {
		return fmt.Errorf("encode Shipper call: %w", err)
	}
	if err = r.store.RecordRelease(ctx, id, store.ReleaseRun{
		Part:     store.ReleasePartShipper,
		Position: j.Position,
		Attempt:  attempt,
		Step:     j.ID,
		Evidence: string(data),
		At:       at,
	}); err != nil {
		return fmt.Errorf("record Shipper call: %w", err)
	}
	return nil
}

// Label matching effect sets by their first Change. Untyped effects are
// always solo, even if their prose is identical.
func shippingEffects(e store.ShippingEntry, queue []store.ShippingEntry) string {
	if !e.Ready() {
		return "-"
	}
	for _, peer := range queue {
		if peer.CanGroup() && e.CanGroup() && peer.Last.Destination == e.Last.Destination &&
			compatibleShipping([]store.ShippingEntry{e, peer}) {
			return peer.ID
		}
	}
	return e.ID
}

func (r *Runner) shipperCheck(queue []store.ShippingEntry) func(context.Context, json.RawMessage) []string {
	return func(_ context.Context, raw json.RawMessage) []string {
		if _, problem := shippingAnswer(raw, queue, r.now(), false); problem != "" {
			return []string{problem}
		}
		return nil
	}
}

// Recheck persisted answers as well. A readopted session may have lost
// its in-process check, or its proposed deadline may already have passed.
func acceptShippingDecision(
	row store.StepRow,
	offered []store.ShippingEntry,
	targets map[string]store.Shipping,
	at time.Time,
	queue []store.ShippingEntry,
	d *store.Shipping,
) bool {
	decision, problem := shippingAnswer([]byte(row.Result), offered, at, row.Schema == legacyShipperSchema)
	if problem != "" {
		d.Reason = problem
		return false
	}
	if len(decision.Members) == 0 {
		if len(offered) != len(queue) || slices.ContainsFunc(queue, registeringShipment) {
			return false
		}
		d.State = store.ShippingWaiting
		d.Reconsider = time.Unix(*decision.Reconsider, 0).UTC()
	} else {
		target := targets[decision.Members[0]]
		d.Target, d.Destination, d.Origin, d.Branch = target.Target, target.Destination, target.Origin, target.Branch
	}
	d.ID, d.Reason, d.Members = row.ID, decision.Reason, decision.Members
	return true
}

func shippingAnswer(
	raw json.RawMessage,
	queue []store.ShippingEntry,
	at time.Time,
	legacy bool,
) (shipperReturn, string) {
	var answer shipperReturn
	if json.Unmarshal(raw, &answer) != nil || answer.Status != releaseDone || answer.Members == nil ||
		strings.TrimSpace(answer.Reason) == "" {
		return answer, "Return status done, members and a reason for the group or wait."
	}
	if len(answer.Members) == 0 {
		if answer.Reconsider == nil {
			return answer, "Give a future Unix reconsider time to wait."
		}
		when := time.Unix(*answer.Reconsider, 0).UTC()
		if _, err := when.MarshalJSON(); err != nil || !when.After(at) {
			return answer, fmt.Sprintf(
				"Give a future Unix reconsider time after %d or select ready members.",
				at.Unix(),
			)
		}
		return answer, ""
	}
	if answer.Reconsider != nil && (!legacy || *answer.Reconsider != 0) {
		return answer, "Omit reconsider to ship now, or return no members to wait."
	}
	return answer, shippingMembers(answer.Members, queue)
}

func shippingMembers(chosen []string, queue []store.ShippingEntry) string {
	var ids []string
	available := make(map[string]store.ShippingEntry)
	for _, e := range queue {
		if e.Ready() {
			ids = append(ids, e.ID)
			available[e.ID] = e
		}
	}
	var members []store.ShippingEntry
	for _, id := range chosen {
		e, ok := available[id]
		if !ok {
			return fmt.Sprintf("Choose each ready ID at most once from %s, or wait.", strings.Join(ids, ", "))
		}
		if len(chosen) > 1 && !e.CanGroup() {
			return fmt.Sprintf("%s has an existing release. Select it alone to continue, or omit it.", id)
		}
		delete(available, id)
		members = append(members, e)
		if e.Last.Destination != members[0].Last.Destination {
			return "These Git destinations are incompatible. Select one destination or wait."
		}
	}
	if len(members) > 1 && !compatibleShipping(members) {
		return "These effects are incompatible. Choose one Change, matching effects on one checkout, or wait."
	}
	return ""
}
