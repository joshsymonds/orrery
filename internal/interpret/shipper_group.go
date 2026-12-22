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
	reason, err := r.checkMerge(ctx, flow, node, result.Combined, r.resolveDoneGates(ctx, flow.Epic))
	if err != nil {
		return err
	}
	if refusal, refused := groupRefusal(flow, result.Combined); refused {
		shared, sharedErr := r.sharedRefusal(ctx, flow.Epic.ID, d, result.Combined, refusal, at)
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

// groupRefusal reports a completed gate of flow's current round that failed
// on head. A lost check or a changed authority refuses nothing.
func groupRefusal(flow store.EpicFlow, head string) (string, bool) {
	for _, run := range flow.Runs {
		if run.Kind != kindRelease || run.State != store.NodeRunning {
			continue
		}
		path := store.OrdinaryMergePath(kinds.IntegratorStepID(run, flow.Releases))
		for _, c := range flow.Checks {
			if c.Path != path || c.Revision != head {
				continue
			}
			if _, err := flow.MergeReceipt(c); errors.Is(err, proof.ErrInvalid) {
				return fmt.Sprintf("%s gate %s: %v", flow.Epic.ID, c.Gate, err), true
			}
		}
	}
	return "", false
}

// When every member's gates refuse the combined commit, the failure belongs
// to the combination. Return why, so the Shipper chooses again. An empty
// reason leaves the refusal with this Change, because a peer's gates passed
// the same commit. Wait for a peer whose gates have not settled.
func (r *Runner) sharedRefusal(
	ctx context.Context,
	id string,
	d store.Shipping,
	head, refusal string,
	at time.Time,
) (string, error) {
	queue, err := r.store.ShippingQueue(ctx, id, at)
	if err != nil {
		return "", fmt.Errorf("read group members: %w", err)
	}
	refusals := []string{
		fmt.Sprintf("The gates refused combined commit %s of %s.", head, strings.Join(d.Members, ", ")),
		refusal,
	}
	members, err := store.SelectedShipping(queue, d)
	if errors.Is(err, proof.ErrStale) {
		return strings.Join(append(refusals, err.Error()), "\n"), nil
	}
	if err != nil {
		return "", fmt.Errorf("read selected group: %w", err)
	}
	for _, e := range members {
		if e.ID == id {
			continue
		}
		peer, readErr := r.store.EpicFlow(ctx, e.ID)
		if readErr != nil {
			return "", fmt.Errorf("read group member %s: %w", e.ID, readErr)
		}
		if slices.ContainsFunc(peer.Releases, func(run store.ReleaseRun) bool {
			return run.Part == store.ReleasePartIntegrator && run.Attempt == e.Attempt && run.Head == head && run.Passed
		}) {
			return "", nil
		}
		why, refused := groupRefusal(peer, head)
		if !refused {
			return "", errMergeChecking
		}
		refusals = append(refusals, why)
	}
	return strings.Join(refusals, "\n"), nil
}

const groupMergeStep = "Shipper clean merge"
