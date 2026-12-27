package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

func snapshotPacks(t *testing.T, root string) []string {
	t.Helper()
	var packs []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err == nil && entry.Name() == packFile {
			packs = append(packs, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return packs
}

func TestRemoteSnapshotLostReply(t *testing.T) {
	f := newCaptureFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	written := make(chan string, 1)
	run := func(nodeCtx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		answer, err := idleNode(nodeCtx, root, scope, q)
		if q.Operation == snapshotCommand && err == nil && ctx.Err() == nil {
			written <- answer.Root
			cancel()
			return nil, errors.New("lost snapshot reply")
		}
		return answer, err
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run}, &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192})
	i := &v1.Invocation{Host: "builder", Workspace: f.repo}
	pack := filepath.Join(t.TempDir(), packFile)
	if _, err := f.snapshotWorkspace(ctx, i, &v1.Schedule{}, "", pack); err == nil {
		t.Fatal("accepted lost reply")
	}
	var root string
	select {
	case root = <-written:
	default:
		t.Fatal("node never packed source")
	}
	if packs := snapshotPacks(t, root); len(packs) != 0 {
		t.Errorf("lost reply stranded %v", packs)
	}
	src, err := f.snapshotWorkspace(t.Context(), i, &v1.Schedule{}, "", pack)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(pack)
	if err != nil || digestBytes(data) != src.Pack || len(snapshotPacks(t, root)) != 0 {
		t.Fatalf("retry failed: %v", err)
	}
}

func TestRemoteSnapshotControllerLoss(t *testing.T) {
	f := newCaptureFixture(t)
	stateDir := t.TempDir()
	snapshot := func(id string) {
		t.Helper()
		_, err := NodeCommand(t.Context(), stateDir, "", &wire.CommandWork{
			Execution: id, Operation: snapshotCommand, Directory: f.repo, Snapshot: &v1.Schedule{},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	snapshot("lost")
	packs := snapshotPacks(t, stateDir)
	if len(packs) != 1 {
		t.Fatalf("packs %v", packs)
	}
	dir := filepath.Dir(packs[0])
	old := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	snapshot("live")
	snapshot("retry")
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) || len(snapshotPacks(t, stateDir)) != 2 {
		t.Fatalf("expected only live and retry packs, got %v", snapshotPacks(t, stateDir))
	}
}

func TestRemoteSnapshotLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		lock, err := holder.Lock(filepath.Join(dir, "packing"))
		if err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-2 * snapshotLease)
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
		if err := expireSnapshot(dir); err != nil {
			t.Fatal(err)
		}
		if err := leaseSnapshot(dir); err != nil {
			t.Fatal(err)
		}
		if err := lock.Close(); err != nil {
			t.Fatal(err)
		}
		<-time.After(snapshotLease - time.Second)
		if _, err := os.Stat(dir); err != nil {
			t.Fatal(err)
		}
		<-time.After(time.Second)
		synctest.Wait()
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("abandoned snapshot survived expiry: %v", err)
		}
	})
}
