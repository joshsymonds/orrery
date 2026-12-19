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

	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// A repository path alone does not identify the target. Keep credentials
// out of the journal and require Git's push to address the observed origin.
func (r *Runner) shippingDestination(ctx context.Context, epic store.ChangeRow, position int64) (string, error) {
	host, err := r.hostFor(epic, ReleaseReadsOnController(epic, position))
	if err != nil {
		return "", err
	}
	origin, err := hostrepo.OriginURL(ctx, host, epic.Repository)
	if err != nil {
		return "", fmt.Errorf("resolve origin for ls-remote: %w", err)
	}
	push, err := gitOutput(ctx, host, epic.Repository, "remote", "get-url", "--push", "--all", "origin")
	if err != nil {
		return "", err
	}
	if origin == "" || !hostrepo.SameOrigin(origin, strings.TrimSpace(push)) {
		return "", errors.New("push must address the single observed origin")
	}
	key := strings.TrimSuffix(strings.TrimSuffix(origin, "/"), ".git")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key))), nil
}

func (r *Runner) registerShipping(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	destination, err := r.shippingDestination(ctx, epic, 1)
	if err != nil {
		result, encodeErr := json.Marshal(kinds.ReleaseResult{Error: err.Error()})
		if encodeErr != nil {
			return fmt.Errorf("encode origin failure: %w", encodeErr)
		}
		if recordErr := r.store.RecordNodeResult(
			ctx,
			epic.ID,
			act.Path,
			act.Run.Attempt,
			string(result),
		); recordErr != nil {
			return fmt.Errorf("record release destination failure: %w", recordErr)
		}
		return nil
	}
	d := store.Shipping{
		State:       store.ShippingReady,
		ID:          store.NodeWorkID(act.Run.ID, act.Run.Attempt, "ready"),
		Target:      epic.Repository,
		Destination: destination,
	}
	data, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("encode contribution: %w", err)
	}
	run := store.ReleaseRun{
		Part:     store.ReleasePartShipping,
		Attempt:  act.Run.Attempt,
		Step:     d.ID,
		Start:    epic.StoredBase,
		End:      d.State,
		Evidence: string(data),
		At:       at,
	}
	if err = r.store.RecordRelease(ctx, epic.ID, run); err != nil {
		return fmt.Errorf("queue reviewed contribution: %w", err)
	}
	return nil
}

func (r *Runner) checkShippingDestination(
	ctx context.Context,
	epic store.ChangeRow,
	position int64,
	d store.Shipping,
) error {
	key, err := r.shippingDestination(ctx, epic, position)
	if err != nil {
		return err
	}
	if key != d.Destination {
		return fmt.Errorf("publication destination changed: %w", proof.ErrStale)
	}
	return nil
}

// Keep event dependencies in memory only. Run's initial pass reconstructs
// them from the durable queue. New arrivals wake the existing participants.
func (r *Runner) watchShipping(id string, queue []store.ShippingEntry) {
	var peers []string
	for _, entry := range queue {
		if entry.ID != id {
			peers = append(peers, entry.ID)
		}
	}
	r.mu.Lock()
	if r.shippingPeers == nil {
		r.shippingPeers = make(map[string][]string)
	}
	previous := r.shippingPeers[id]
	r.shippingPeers[id] = peers
	r.mu.Unlock()
	for _, peer := range peers {
		if !slices.Contains(previous, peer) {
			r.Wake([]string{peer})
		}
	}
}

func (r *Runner) shippingWakes(woken []string, byID map[string]store.ChangeRow) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var also []string
	for id, peers := range r.shippingPeers {
		if byID[id].Phase != store.PhaseReleasing {
			delete(r.shippingPeers, id)
			continue
		}
		if !slices.Contains(woken, id) && slices.ContainsFunc(woken, func(key string) bool {
			return slices.Contains(peers, key) || byID[key].Repository == byID[id].Repository
		}) {
			// An active drive is skipped by passEpics. Keep its wake for endDrive.
			if _, driving := r.drives[id]; driving {
				r.wakeLocked([]string{id})
				continue
			}
			also = append(also, id)
		}
	}
	slices.Sort(also)
	return also
}
