package delivery

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/joshsymonds/vada/internal/holder"
)

const cancelledBeforeAcceptance = "Cancelled before acceptance"

// The scheduled worker and the node decide under the same lock. A durable
// launch wins over a later revocation, even if its reply was lost.
func recordLaunch(ctx context.Context, dir string, at int64) error {
	lock, err := lockStage(ctx, dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if exists(dir, cancelFile) {
		return errors.New("withdrawn before launch")
	}
	return persist(filepath.Join(dir, "launch"), at)
}

func withdrawNode(ctx context.Context, dir string, scheduled bool) error {
	if !exists(dir, "request") {
		return nil
	}
	lock, err := lockStage(ctx, dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if scheduled {
		if exists(dir, "launch") {
			return nil
		}
		return endNode(dir)
	}
	// Direct acceptance is recorded under the command lease. If the
	// launcher owns it but has no marker yet, reconcile on reconnect.
	if exists(dir, "accepted") {
		return nil
	}
	lease, failure := holder.Lock(filepath.Join(dir, "lock"))
	if failure != nil {
		return fmt.Errorf("reconcile direct launch: %w", failure)
	}
	defer lease.Close()
	if exists(dir, "accepted") {
		return nil
	}
	return endNode(dir)
}
