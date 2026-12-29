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
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/waittest"
)

type checkedWriter struct {
	hostexec.Host
	beforeWrite func()
}

func (w checkedWriter) WriteFile(ctx context.Context, name string, data []byte, mode fs.FileMode) error {
	w.beforeWrite()
	return errors.Join(w.Host.WriteFile(ctx, name, data, mode))
}

// Interpose at the last possible instant, after the grant recheck or job
// encoding but before the transport receives the pack or private bindings.
func TestScheduledTransferExclusion(t *testing.T) {
	for _, send := range []string{"pack", "stage"} {
		t.Run(send, func(t *testing.T) {
			checkTransferExclusion(t, send)
		})
	}
}

func checkTransferExclusion(t *testing.T, send string) {
	t.Helper()
	ctx := t.Context()
	f := newCaptureFixture(t)
	f.scheduledHost(
		t,
		fleettest.Options{RunCommand: idleNode},
		&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192},
	)
	s := f.state(t)
	recipe := s.Environment.Recipe
	recipe.BindingHosts = []string{"builder"}
	recipe.Scheduling.Hosts[0].Bindings = true
	recipe.Export = []string{"EXAMPLE_VALUE"}
	recipe.Bindings = map[string]string{"EXAMPLE_VALUE": "private"}
	if err := f.configure(ctx, s, recipe, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	q := &v1.Capture{Host: "builder", Argv: []string{"true"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512}}
	if _, err := f.capture(ctx, f.Controller, engineer, "run", q); err != nil {
		t.Fatal(err)
	}
	if err := f.advance(ctx, f.state(t)); err != nil {
		t.Fatal(err)
	}
	dir, o, fl, target, snap := grantAuthorityFlight(t, f.Controller, f.spool(f.state(t).attempt("run")))
	edit := fleet.PolicyChange{
		Host: "builder", Revision: snap.Hosts[0].Owner.Revision, Message: "deny",
		Action: "exclude", Project: projectOf(s.Environment),
	}
	owner := fleet.New(ledgerStorage{f.db}, fleet.DefaultPolicy(), f.now)
	var attempted bool
	exclude := func() {
		attempted = true
		if err := owner.ApplyPolicy(ctx, edit); !errors.Is(err, fleet.ErrBusy) {
			t.Errorf("exclusion just before %s send = %v, want busy", send, err)
		}
	}
	if send == "pack" {
		target.Host = checkedWriter{target.Host, exclude}
	} else {
		next := target.send
		target.send = func(ctx context.Context, req *wire.CommandWork) (*wire.CommandAnswer, error) {
			if req.Operation == stageCommand {
				if req.Request.Profile.Values["EXAMPLE_VALUE"] != "private" {
					t.Fatal("missing private value")
				}
				exclude()
			}
			return next(ctx, req)
		}
	}
	j := &job{
		Root:       f.root,
		RootID:     fl.Target.Root,
		Attempt:    o.workerAttempt(fl),
		Source:     &o.Source,
		Argv:       o.Argv,
		Disposable: true,
	}
	r, err := f.stageRemote(ctx, dir, j, target)
	if !attempted || err != nil || r != nil || !exists(dir, "staged") {
		t.Fatal("attempted", attempted, r, err)
	}
	if err = owner.ApplyPolicy(ctx, edit); err != nil {
		t.Fatal("completed send held up exclusion", err)
	}
	if err = f.ledger.BeginProbe(ctx, fl.Reservation.Ticket); err == nil {
		t.Fatal("stage authorized a launch after exclusion")
	}
}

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
		if err = f.observeHost(ctx, name); err != nil {
			t.Fatal(err)
		}
		if err = f.ledger.Enqueue(ctx, fleet.Request{
			ID: name, Hosts: []string{name}, Project: projectOf(j.Profile.Public), Platform: answer.Sample.Platform,
			Need: fleet.Resources{MilliCPU: 1000, Memory: mebibyte}, Limit: time.Minute,
		}); err != nil {
			t.Fatal(err)
		}
		round, err := f.ledger.Schedule(ctx)
		if err != nil || len(round.Admitted) != 1 {
			t.Fatal(round, err)
		}
		ticket := round.Admitted[0].Ticket
		if _, err = f.ledger.Launch(ctx, ticket, answer.Sample.Boot); err != nil {
			t.Fatal(err)
		}
		j.Attempt.Placement.Fence = ticket.Fence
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
	for _, h := range schedulerSnapshot(t, f.Controller).Hosts {
		if err := f.ledger.ApplyPolicy(t.Context(), fleet.PolicyChange{
			Host:     h.Host.ID,
			Revision: h.Owner.Revision,
			Message:  "deny",
			Action:   "exclude",
			Project:  projectOf(slow.Profile.Public),
		}); err != nil {
			t.Errorf("transfer to %s left policy blocked: %v", h.Host.ID, err)
		}
	}
}

type boundedPackReader struct {
	hostexec.Host
	root     string
	data     []byte
	read     func()
	requests atomic.Int32
}

func (r *boundedPackReader) RunCommand(context.Context, *wire.CommandWork) (*wire.CommandAnswer, error) {
	if r.requests.Add(1) > 1 {
		return nil, errors.New("leased a second pack")
	}
	src := transport.Source{Pack: digestBytes(r.data), Size: int64(len(r.data))}
	return &wire.CommandAnswer{Root: r.root, Source: encodeSource(src)}, nil
}

func (r *boundedPackReader) ReadRootedBounded(_ context.Context, _, _ string, limit uint32) ([]byte, error) {
	if int(limit) != len(r.data) {
		return nil, transport.ErrInvalid
	}
	r.read()
	return r.data, nil
}

func TestScheduledRemotePackWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Make a blocked sender visible to synctest.Wait.
		window := packTransfer
		packTransfer = make(chan struct{}, cap(window))
		defer func() {
			// A faulty waiter may finish only after the first read releases
			// its slot. Drain it before restoring the process-wide window.
			synctest.Wait()
			packTransfer = window
		}()
		reader := &boundedPackReader{Host: hostexec.NewLocal(), root: t.TempDir(), data: []byte("sample")}
		c := &Controller{steps: placementSteps(hostexec.Map{"remote": reader})}
		save := func(ctx context.Context, name string) error {
			_, err := c.snapshotWorkspace(
				ctx,
				&v1.Invocation{Host: "remote"},
				&v1.Schedule{},
				"",
				filepath.Join(reader.root, name),
			)
			return err
		}
		reader.read = func() {
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- save(ctx, "second") }()
			synctest.Wait()
			cancel()
			synctest.Wait()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Error("waiting transfer", err)
				}
			default:
				t.Error("canceled transfer still waiting for unrelated reader")
			}
		}
		if err := save(t.Context(), "first"); err != nil || len(packTransfer) != 0 || reader.requests.Load() != 1 {
			t.Error("remote pack window", err, len(packTransfer), reader.requests.Load())
		}
	})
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
	// Simulate a crash before the controller could drop the stage hold.
	if err = f.ledger.BeginTransfer(ctx, r.Ticket, r.Host, r.Request.Project); err != nil {
		t.Fatal(err)
	}
	if err = f.reserveBuilder(ctx); !errors.Is(err, fleet.ErrBusy) {
		t.Fatal("missing hold before recovery", err)
	}
	wrongFence.Store(true)
	if err = f.drive(ctx, r, nil); err == nil || exists(dir, "staged") || dispatched(dir) {
		t.Fatal("adopted a different fence", err)
	}
	// Retaking the spool lock ended the old send even though the node
	// could not yet confirm staging. The ticket still has no probe.
	if err = f.reserveBuilder(ctx); err != nil {
		t.Fatal("recovery left a transfer hold", err)
	}
	if err = f.ledger.ApplyPolicy(ctx, fleet.PolicyChange{
		Host: r.Host, Revision: schedulerSnapshot(t, f.Controller).Hosts[0].Owner.Revision,
		Message: "release", Action: "cancel",
	}); err != nil {
		t.Fatal(err)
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
