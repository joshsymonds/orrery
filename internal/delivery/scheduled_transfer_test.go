package delivery

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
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

func TestScheduledTransfers(t *testing.T) {
	f := newCaptureFixture(t)
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		a, err := idleNode(ctx, root, scope, q)
		if err == nil && q.Operation == snapshotCommand {
			a.Source.Size--
		}
		return a, err
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run},
		&v1.FleetHost{Name: "slow", Cpus: 2, MemoryMib: 512}, &v1.FleetHost{Name: "fast", Cpus: 2, MemoryMib: 512})
	t.Run("independent writes", f.independentTransfers)
	t.Run("oversized remote pack", f.remotePackSize)
}

func (f *captureFixture) independentTransfers(t *testing.T) {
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

func (f *captureFixture) remotePackSize(t *testing.T) {
	i := &v1.Invocation{Host: "fast", Workspace: f.repo}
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

// Lose the reply after the node has installed the request but before the
// controller marks it staged. Another host then occupies the entire window.
func TestScheduledLostStageReply(t *testing.T) {
	f := captureFromCheck(t, newSerialCheckFixture(t, "true", nil))
	staged := make(chan struct{})
	var stages atomic.Int32
	var deadline atomic.Int64
	var wrongFence atomic.Bool
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		a, err := idleNode(ctx, root, scope, q)
		if err == nil && q.Operation == stageCommand && stages.Add(1) == 1 {
			deadline.Store(q.Request.Attempt.Deadline)
			close(staged)
			<-ctx.Done()
			return nil, errors.Join(ctx.Err())
		}
		if err == nil && q.Operation == reserveCommand && a.Staged && wrongFence.Load() {
			a.Fence++
		}
		return a, err
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run}, &v1.FleetHost{Name: "builder", Cpus: 2, MemoryMib: 512})
	end := f.planning(t)
	ctx := t.Context()
	q := &v1.Capture{Argv: []string{"echo", "recovered"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512}}
	if _, err := f.capture(ctx, f.Controller, engineer, "lost", q); err != nil {
		t.Fatal(err)
	}
	f.advanceUntil(t, staged, nil)
	end()
	steps := f.steps
	f.Controller = f.restarted()
	f.steps = steps
	dir := f.spool(f.state(t).attempt("lost"))
	runRecord, err := readRecord[flight](dir, flightFile)
	if err != nil || exists(dir, "staged") || dispatched(dir) {
		t.Fatal("did not lose the staging reply", err)
	}
	r := runRecord.Reservation
	if deadline.Load() != r.LaunchedAt.Add(r.Request.Limit).UnixMilli() {
		t.Fatal("wrong worker deadline", deadline.Load(), r)
	}
	wrongFence.Store(true)
	if err = f.drive(ctx, r, nil); err == nil || exists(dir, "staged") || dispatched(dir) {
		t.Fatal("adopted a different fence", err)
	}
	wrongFence.Store(false)
	release, err := beginPackWrite(ctx, "other", packWindow, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	retry, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.drive(retry, r, nil) }()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case <-guard:
		cancel()
		t.Fatal("staged retry blocked behind another host", <-done)
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	}
	result, err := readRecord[receipt](dir, receiptFile)
	if err != nil || result.Result.ExitCode != 0 || result.Result.Text != "recovered\n" ||
		result.Fence != r.Ticket.Fence || result.Acknowledged == 0 || stages.Load() != 1 {
		t.Fatal(result, err, stages.Load())
	}
}
