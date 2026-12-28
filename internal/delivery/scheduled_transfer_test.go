package delivery

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/waittest"
)

type stalledWriter struct {
	hostexec.Host
	writing chan struct{}
}

func (w stalledWriter) WriteFile(ctx context.Context, _ string, _ []byte, _ fs.FileMode) error {
	close(w.writing)
	<-ctx.Done()
	return errors.Join(ctx.Err())
}

func TestScheduledIndependentTransfers(t *testing.T) {
	f := newCaptureFixture(t)
	f.scheduledHost(t, fleettest.Options{RunCommand: idleNode},
		&v1.FleetHost{Name: "slow", Cpus: 2, MemoryMib: 512}, &v1.FleetHost{Name: "fast", Cpus: 2, MemoryMib: 512})
	setup := func(name string) (*job, commandTarget, string) {
		t.Helper()
		ctx := t.Context()
		target, err := f.target(name)
		if err != nil {
			t.Fatal(err)
		}
		answer, err := target.send(ctx, &wire.CommandWork{Operation: sampleCommand, Execution: name})
		if err != nil {
			t.Fatal(err)
		}
		j := dispatchJob()
		j.Profile = &profile{Public: f.state(t).Environment}
		j.RootID = answer.Sample.Root
		j.Attempt.Host = name
		j.Attempt.Execution = name
		j.Attempt.Manifest.Platform = answer.Sample.Platform
		j.Attempt.Placement.Boot = answer.Sample.Boot
		data := []byte("pack")
		j.Source.Pack = digestBytes(data)
		j.Source.Size = int64(len(data))
		dir := f.spool(j.Attempt)
		if err = os.MkdirAll(dir, dirMode); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, packFile), data, privateMode); err != nil {
			t.Fatal(err)
		}
		return j, target, filepath.Join(answer.Root, "commands", name, "work")
	}
	slow, a, first := setup("slow")
	fast, b, second := setup("fast")
	writing := make(chan struct{})
	a.Host = stalledWriter{a.Host, writing}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.transferSnapshot(ctx, slow, a, first) }()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case <-guard:
		t.Fatal("first writer stalled before write")
	case <-writing:
	case err := <-done:
		t.Fatal(err)
	}
	fastDone := make(chan error, 1)
	go func() { fastDone <- f.transferSnapshot(ctx, fast, b, second) }()
	select {
	case err := <-fastDone:
		if err != nil {
			t.Error(err)
		}
	case <-guard:
		cancel()
		t.Fatal("second host waited on first writer", <-fastDone, <-done)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestScheduledRemotePackSize(t *testing.T) {
	f := newCaptureFixture(t)
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		a, err := idleNode(ctx, root, scope, q)
		if err == nil && q.Operation == snapshotCommand {
			a.Source.Size--
		}
		return a, err
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run}, &v1.FleetHost{Name: "builder", Cpus: 2, MemoryMib: 512})
	i := &v1.Invocation{Host: "builder", Workspace: f.repo}
	pack := filepath.Join(t.TempDir(), packFile)
	if _, err := f.snapshotWorkspace(
		t.Context(),
		i,
		&v1.Schedule{},
		"",
		pack,
	); !errors.Is(err, transport.ErrInvalid) ||
		exists(filepath.Dir(pack), packFile) {
		t.Fatal("accepted oversized remote pack", err)
	}
}

type boundedPackReader struct {
	hostexec.Host
	read func(uint32) ([]byte, error)
}

func (r boundedPackReader) ReadRootedBounded(_ context.Context, _, _ string, limit uint32) ([]byte, error) {
	return r.read(limit)
}

func TestScheduledRemotePackWindow(t *testing.T) {
	data := []byte("sample")
	src := &transport.Source{Pack: digestBytes(data), Size: int64(len(data))}
	target := commandTarget{Host: boundedPackReader{read: func(limit uint32) ([]byte, error) {
		if int64(limit) != src.Size || len(packTransfer) != 1 || cap(packTransfer) != 1 {
			t.Fatal("unbounded read", limit, len(packTransfer), cap(packTransfer))
		}
		return data, nil
	}}}
	pack := filepath.Join(t.TempDir(), packFile)
	if err := receiveSnapshot(t.Context(), target, "dir", pack, src); err != nil || len(packTransfer) != 0 {
		t.Fatal("read retained window after local spool", err)
	}
	packTransfer <- struct{}{}
	defer func() { <-packTransfer }()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := receiveSnapshot(ctx, target, "dir", pack, src); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestScheduledPackWriteWaitCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		finish, err := beginPackWrite(t.Context(), "busy", 1, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer finish()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			release, failure := beginPackWrite(ctx, "busy", 1, nil)
			if release != nil {
				release()
			}
			done <- failure
		}()
		synctest.Wait()
		cancel()
		if err = <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

// Model the advertised lengths without allocating hundreds of MiB in the test.
func TestScheduledPackMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const size = 64 * mebibyte
		finish, err := beginPackWrite(t.Context(), "slow", size, nil)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			release, failure := beginPackWrite(t.Context(), "other", size, nil)
			if release != nil {
				release()
			}
			done <- failure
		}()
		synctest.Wait()
		select {
		case <-done:
			finish()
			t.Fatal("two full transfer windows admitted")
		default:
		}
		finish()
		if err = <-done; err != nil {
			t.Fatal(err)
		}
	})
}
