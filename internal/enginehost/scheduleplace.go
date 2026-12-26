package enginehost

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/joshsymonds/orrery/internal/schedule"
)

// ResolveSelection returns what a Start of selection would run, once the harness default, the routing registry and the
// controller's conversation default have been applied. It fails for a host this controller does not run sessions on, and
// for a harness or model it does not accept. It does not ask the host anything.
func (m *Manager) ResolveSelection(selection schedule.Selection) (schedule.Selection, error) {
	place, err := m.resolveHost(selection.Host)
	if err != nil {
		return selection, err
	}
	if dirErr := checkAbsDir(selection.Dir); dirErr != nil {
		return selection, dirErr
	}
	sp, err := m.sessionSpawn(selection.Harness, selection.Model)
	if err != nil {
		return selection, err
	}
	selection.Host, selection.Harness, selection.Model = place.name, sp.harness, sp.model
	selection.Effort = cmp.Or(selection.Effort, sp.effort)
	return selection, nil
}

// CheckSelection reports why a session of selection could not start: ResolveSelection refuses it, its host does not
// answer before ctx ends, or its directory is not on that host. Start itself accepts a host that is away and waits for it,
// which suits an owner who has just asked. A scheduled run is held back instead, so that runs do not pile up in the host's
// inbox.
func (m *Manager) CheckSelection(ctx context.Context, selection schedule.Selection) error {
	selection, err := m.ResolveSelection(selection)
	if err != nil {
		return err
	}
	place, err := m.resolveHost(selection.Host)
	if err != nil {
		return err
	}
	away := fmt.Errorf("host %s is not answering: %w", selection.Host, ErrHostUnreachable)
	for place.host != nil {
		reachable, changed := place.host.Reach()
		if reachable {
			break
		}
		select {
		case <-ctx.Done():
			return away
		case <-changed:
		}
	}
	if m.files == nil {
		return checkDir(selection.Dir)
	}
	files, err := m.files.Host(selection.Host)
	if err != nil {
		return fmt.Errorf("files of host %s: %w", selection.Host, err)
	}
	err = checkDirOn(ctx, files, selection.Dir)
	switch {
	case ctx.Err() != nil:
		return away
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w: %s does not exist on host %s", ErrBadDir, selection.Dir, selection.Host)
	}
	return err
}
