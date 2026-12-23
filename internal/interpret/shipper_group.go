package interpret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// A group can share code-defined, independently checkable effects. A
// writing role can advance HEAD, so its work needs a separate selection.
func compatibleShipping(members []store.ShippingEntry) bool {
	first := members[0]
	for _, step := range first.Steps {
		if step.Kind == "" {
			return false
		}
	}
	for _, e := range members[1:] {
		if first.Host != e.Host || first.Repository != e.Repository || !sameReleaseSteps(first.Steps, e.Steps) {
			return false
		}
	}
	return true
}

// Merge only clean contributions. No guessed conflict resolution and no
// migration renumbering on behalf of a different Design. A conflict goes
// back to a fresh Shipper with the conflicting member and paths.
func mergeContribution(
	ctx context.Context,
	host hostexec.Host,
	repo, base string,
	e store.ShippingEntry,
) (string, error) {
	if err := checkReleaseTip(ctx, host, store.ChangeRow{ID: e.ID, Repository: repo}, e.Tip); err != nil {
		return "", err
	}
	_, collisions, err := releaseMigrations(ctx, host, repo, e.Tip, base)
	if err != nil {
		return "", err
	}
	if len(collisions) > 0 {
		return "", fmt.Errorf("incompatible migrations in %s: %s", e.ID, strings.Join(collisions, ", "))
	}
	out, conflict, err := mergeTree(ctx, host, repo, base, e.Tip)
	if err != nil {
		return "", err
	}
	tree, paths := mergedTree(out)
	if conflict {
		return "", fmt.Errorf("incompatible merge of %s into %s in %s", e.ID, base, strings.Join(paths, ", "))
	}
	out, err = gitOutput(
		ctx,
		host,
		repo,
		"commit-tree",
		tree,
		"-p",
		base,
		"-p",
		e.Tip,
		"-m",
		"Integrate reviewed contribution "+e.ID,
	)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (r *Runner) composeShipment(
	ctx context.Context,
	epic store.ChangeRow,
	d store.Shipping,
	members []store.ShippingEntry,
) (string, error) {
	if !compatibleShipping(members) {
		return "", errors.New("incompatible checkout or effects, select separate releases")
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return "", err
	}
	branch, head, err := r.fetchOrigin(ctx, host, epic, releaseRef(epic, "origin"))
	if err != nil {
		return "", err
	}
	if branch != d.Branch || head != d.Origin {
		return "", errReleaseMoved
	}
	for _, e := range members {
		if err = build.Pin(
			ctx,
			host,
			epic.Repository,
			releaseRef(store.ChangeRow{ID: e.ID}, "origin"),
			d.Origin,
		); err != nil {
			return "", fmt.Errorf("pin release base: %w", err)
		}
		head, err = mergeContribution(ctx, host, epic.Repository, head, e)
		if err != nil {
			return "", err
		}
	}
	if err = build.Pin(ctx, host, epic.Repository, releaseRef(epic, d.ID), head); err != nil {
		return "", fmt.Errorf("pin group candidate: %w", err)
	}
	return head, nil
}

func (r *Runner) prepareShipment(
	ctx context.Context,
	epic store.ChangeRow,
	d store.Shipping,
	members []store.ShippingEntry,
	at time.Time,
) error {
	head, err := r.composeShipment(ctx, epic, d, members)
	if err != nil {
		if returnErr := r.store.ReturnShipment(ctx, d, "", err.Error(), at); returnErr != nil {
			return fmt.Errorf("reconsider group: %w", returnErr)
		}
		return nil
	}
	results := make(map[string]string)
	for _, e := range members {
		result := kinds.ReleaseResult{
			Shipment: d.ID,
			Combined: head,
			Tip:      e.Tip,
			Origin:   d.Origin,
			Branch:   d.Branch,
			Behind:   true,
		}
		data, encodeErr := json.Marshal(result)
		if encodeErr != nil {
			return fmt.Errorf("encode group: %w", encodeErr)
		}
		results[e.ID] = string(data)
	}
	if err = r.store.PrepareShipment(ctx, d, results, at); errors.Is(err, proof.ErrStale) {
		return r.reopenShipment(ctx, d, "", "Group changed during preparation.", at)
	} else if err != nil {
		return fmt.Errorf("record group candidate: %w", err)
	}
	return nil
}

func (r *Runner) checkShipment(
	ctx context.Context,
	flow store.EpicFlow,
	node store.NodeRun,
	result kinds.ReleaseResult,
	position int64,
	at time.Time,
) error {
	d, err := store.LastShipping(flow.Releases)
	if err != nil {
		return fmt.Errorf("read selection: %w", err)
	}
	if d.ID == result.Shipment && d.State == store.ShippingReturned {
		// A peer returned the group after this action was decided.
		return nil
	}
	out, err := r.driveMerge(ctx, flow, node, result.Combined, r.resolveDoneGates(ctx, flow.Epic))
	if err != nil {
		return err
	}
	reason := out.reason
	if out.refused != nil {
		shared, sharedErr := r.sharedRefusal(ctx, d, *out.refused, at)
		if sharedErr != nil {
			return sharedErr
		}
		if shared != "" {
			return r.reopenShipment(ctx, d, "", shared, at)
		}
	}
	rec := store.ReleaseRun{
		Part:     store.ReleasePartIntegrator,
		Step:     groupMergeStep,
		Attempt:  node.Attempt,
		Position: position,
		Start:    result.Tip,
		Head:     result.Combined,
		At:       at,
		Reason:   reason,
		Passed:   reason == "",
	}
	if rec.Passed {
		rec.Commits = []string{result.Combined}
		rec.Reason = "Checked the pinned Done gates on the combined commit. No skips requested."
		rec.Evidence = fmt.Sprintf(
			"Git merged %s on %s for group %s. Check all interactions independently. Selection: %s",
			strings.Join(d.Members, ", "),
			d.Origin,
			d.ID,
			d.Reason,
		)
	}
	return r.saveIntegratorRound(ctx, flow.Epic.ID, rec, false, nil)
}

// peerRefusal only observes. The peer drives its own gates and settles its
// own lost or stale work. An older round may have the very same Git head.
func (r *Runner) peerRefusal(ctx context.Context, peer store.EpicFlow, head string) (mergeOutcome, error) {
	run := peer.Runs[0]
	if !mergePending(peer, run) {
		position := store.ReleaseIntegratorPosition(store.ReleaseGeneration(peer.Releases, run.Attempt))
		if slices.ContainsFunc(peer.Releases, func(rec store.ReleaseRun) bool {
			return rec.Part == store.ReleasePartIntegrator && rec.Attempt == run.Attempt &&
				rec.Position == position && rec.Head == head && rec.Passed
		}) {
			return mergeOutcome{}, nil
		}
		return mergeOutcome{}, errMergeChecking
	}
	if len(peer.Checks) == 0 {
		return mergeOutcome{}, errMergeChecking
	}
	out, err := r.inspectMerge(ctx, peer, run, head, r.resolveDoneGates(ctx, peer.Epic))
	if err != nil {
		return mergeOutcome{}, err
	}
	if out.refused != nil {
		return out, nil
	}
	return mergeOutcome{}, errMergeChecking
}

// Restore the cross-Change wake even on a startup pass that goes directly
// to the integrator. Any peer pass leaves this refusal with its own Change.
// Otherwise wait for all current verdicts, or withdraw a displaced group.
func (r *Runner) sharedRefusal(
	ctx context.Context, d store.Shipping, failed store.NodeCheck, at time.Time,
) (string, error) {
	queue, err := r.store.ShippingQueue(ctx, failed.Epic, at)
	if err != nil {
		return "", fmt.Errorf("read group members: %w", err)
	}
	r.watchShipping(failed.Epic, queue)
	_, selectionErr := store.SelectedShipping(queue, d)
	if selectionErr != nil && !errors.Is(selectionErr, proof.ErrStale) {
		return "", fmt.Errorf("read selected group: %w", selectionErr)
	}
	refused := []store.NodeCheck{failed}
	for _, e := range queue {
		if e.ID == failed.Epic || !slices.Contains(d.Members, e.ID) || e.Last.ID != d.ID {
			continue
		}
		peer, readErr := r.store.GroupMerge(ctx, e, failed.Revision, kinds.IntegratorStepID)
		if errors.Is(readErr, proof.ErrStale) {
			continue
		}
		if readErr != nil {
			return "", fmt.Errorf("read group member %s: %w", e.ID, readErr)
		}
		why, peerErr := r.peerRefusal(ctx, peer, failed.Revision)
		if errors.Is(peerErr, errMergeChecking) {
			continue
		}
		if peerErr != nil || why.refused == nil {
			return "", peerErr
		}
		refused = append(refused, *why.refused)
	}
	if selectionErr == nil && len(refused) != len(d.Members) {
		return "", errMergeChecking
	}
	return groupDiagnostics(refused, selectionErr), nil
}

// A shipping decision is read on every queue visit. Keep the output on
// its original node check, index each refusal, and quote shared lines once.
func groupDiagnostics(refused []store.NodeCheck, displaced error) string {
	const excerptLines = 8
	var b strings.Builder
	fmt.Fprintf(&b, "Gate failures on combined commit %s.", refused[0].Revision)
	if displaced != nil {
		fmt.Fprintf(&b, "\nSelection changed: %v", displaced)
	}
	for _, c := range refused {
		fmt.Fprintf(&b, "\n%s gate %s check %s exit %d timeout %t", c.Epic, c.Gate, c.ID, c.Exit, c.TimedOut)
	}
	seen := make(map[string]bool)
	for _, c := range refused {
		lines := slices.Clone(c.KeyLines)
		for _, stream := range []string{c.Stderr, c.Stdout} {
			tail := strings.Split(strings.TrimSpace(stream), "\n")
			lines = append(lines, tail[max(0, len(tail)-excerptLines):]...)
		}
		for _, raw := range lines {
			line := firstLine(strings.TrimSpace(kinds.TriageText(raw)))
			if line != "" && !seen[line] {
				fmt.Fprintf(&b, "\n%s", line)
				seen[line] = true
			}
			if len(seen) == excerptLines {
				return b.String()
			}
		}
	}
	return b.String()
}

const groupMergeStep = "Shipper clean merge"
