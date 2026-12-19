package interpret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	reason, err := r.checkMerge(ctx, flow, node, result.Combined, r.resolveDoneGates(ctx, flow.Epic))
	if err != nil {
		return err
	}
	d, err := store.LastShipping(flow.Releases)
	if err != nil {
		return fmt.Errorf("read selection: %w", err)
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

const groupMergeStep = "Shipper clean merge"
