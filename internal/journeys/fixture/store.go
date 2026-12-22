package fixture

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

// provisionStore makes path a fresh migrated controller store: a database cloned from the private test cluster's
// migrated empty template, located by path's private locator. The cluster belongs to this process and ends with it. It
// refuses a path whose locator already exists, leaving it as it was.
func provisionStore(ctx context.Context, path string) error {
	locator := path + ".postgres"
	_, err := os.Lstat(locator)
	switch {
	case err == nil:
		return fmt.Errorf("fixture: store %s already exists", path)
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("fixture: inspect store: %w", err)
	}
	temporary, err := pgtest.TemporaryContext(ctx)
	if err != nil {
		return fmt.Errorf("fixture: create store: %w", err)
	}
	data, err := os.ReadFile(filepath.Clean(temporary + ".postgres"))
	if err != nil {
		return fmt.Errorf("fixture: read store locator: %w", err)
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("fixture: create state directory: %w", err)
	}
	return writeNew(locator, data)
}

// hostReported fails unless the newest health the controller at path stores for host carries readings, which is what
// the broker judges a gate on host by. It only reads, so the readings stay the machine's own.
func hostReported(ctx context.Context, path, host string) error {
	stored, err := store.NewReader(path).NewestHostHealths(ctx)
	if err != nil {
		return fmt.Errorf("fixture: read host health: %w", err)
	}
	for _, row := range stored {
		if row.Host != host {
			continue
		}
		health := &fleetv1.Health{}
		if err = proto.Unmarshal(row.Health, health); err != nil {
			return fmt.Errorf("fixture: decode the health of %s: %w", host, err)
		}
		if unread := health.GetReadingsUnread(); unread != "" || health.GetReadings() == nil {
			return fmt.Errorf("fixture: %s reported no readings: %q", host, unread)
		}
		return nil
	}
	return fmt.Errorf("fixture: the controller holds no health of %s", host)
}
