package interpret

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// stopHost is the held host of the stop tests. Its Git calls wait until their ctx ends, as a host that never answers
// does, and then return the ctx's error. entered receives a value when a Git call starts.
type stopHost struct {
	hostexec.Host
	entered chan struct{}
}

// newStopHost returns a stopHost over the local host.
func newStopHost() *stopHost {
	return &stopHost{Host: hostexec.NewLocal(), entered: make(chan struct{}, 1)}
}

// Git signals entered, then waits for ctx to end and returns its error.
func (h *stopHost) Git(ctx context.Context, _ hostexec.GitCall) ([]byte, error) {
	select {
	case h.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// newStopRunner returns a Runner over s whose held host is held, and the local host for every other name. passed, when
// set, is the Config.Passed of the Runner.
func newStopRunner(s *store.Store, held *stopHost, passed func()) *Runner {
	hosts := hostexec.Map{"": hostexec.NewLocal(), heldHost: held}
	return New(Config{
		Store: s, Planner: &fakePlanner{}, Builder: &fakeBuilder{}, Checks: &driveChecks{store: s},
		Getenv: func(string) string { return "" }, Now: runClock, Hosts: hosts, Passed: passed,
	})
}

// TestPassMakesNoHostCallStopEndsDrives: stopping the interpreter ends the epic's host drive whose work is under way on
// a host that never answers. Run returns and WaitDrives returns, the call ends failed with the stop as its detail, the
// drive wakes no epic, and a drive asked to start after the stop starts nothing.
func TestPassMakesNoHostCallStopEndsDrives(t *testing.T) {
	t.Parallel()

	t.Run("stop_ends_drive", func(t *testing.T) {
		t.Parallel()
		repo, base := nodeRepo(t)
		s, path := openNodeStore(t)
		createDriveEpic(t, s, driveHeld, heldHost, repo, base)
		held := newStopHost()
		runner := newStopRunner(s, held, nil)

		runCtx, stop := context.WithCancel(t.Context())
		t.Cleanup(stop)
		ran := make(chan struct{})
		go func() {
			runner.Run(runCtx)
			close(ran)
		}()
		<-held.entered
		stop()
		<-ran
		runner.WaitDrives()

		rows := heldHostCalls(t, path)
		if len(rows) != 1 || rows[0].outcome != "failed" ||
			rows[0].detail != "orreryd stopped while the call was under way" {
			t.Fatalf(
				"host calls of the held epic = %+v, want its one call failed with the stop as its detail",
				rows,
			)
		}
	})

	t.Run("no_wake_after_stop", func(t *testing.T) {
		t.Parallel()
		s, _ := openNodeStore(t)
		held := newStopHost()
		passed := make(chan struct{}, 1)
		runner := newStopRunner(s, held, func() {
			select {
			case passed <- struct{}{}:
			default:
			}
		})

		runCtx, stop := context.WithCancel(t.Context())
		t.Cleanup(stop)
		ran := make(chan struct{})
		go func() {
			runner.Run(runCtx)
			close(ran)
		}()
		// The first pass has ended, so Run waits for a wake. The read below is started by hand, as a drive that wakes its
		// epic when it ends done, and it returns a result only once the stop has cancelled it.
		<-passed
		readEntered := make(chan struct{}, 1)
		_, ready, err := runner.hostRead(
			t.Context(), store.ChangeRow{ID: driveHeld, Host: heldHost}, "stranded tasks", "no-wake",
			func(ctx context.Context, _ hostexec.Host) ([]byte, error) {
				readEntered <- struct{}{}
				<-ctx.Done()
				return []byte("the read's result"), nil
			},
		)
		if err != nil || ready {
			t.Fatalf("hostRead = ready %v, err %v, want the read started and not ready", ready, err)
		}
		<-readEntered
		stop()
		<-ran
		runner.WaitDrives()

		assertNoWake(t, runner, "a read that returned a result after the stop")
	})

	t.Run("no_drive_after_stop", func(t *testing.T) {
		t.Parallel()
		s, path := openNodeStore(t)
		runner := newStopRunner(s, newStopHost(), nil)

		runCtx, stop := context.WithCancel(t.Context())
		t.Cleanup(stop)
		ran := make(chan struct{})
		go func() {
			runner.Run(runCtx)
			close(ran)
		}()
		stop()
		<-ran
		runner.WaitDrives()

		// The store holds no epic here, so Run's pass starts nothing and any call row is one this test's drive stored.
		// driveHost takes the epic's id, host and revision from the flow it is given, not from the store.
		read := store.EpicFlow{Epic: store.ChangeRow{ID: driveHeld, Host: heldHost}}
		started, err := runner.driveHost(t.Context(), read, "work gate prepare", func(context.Context) error {
			return nil
		})
		if err != nil || started {
			t.Fatalf("driveHost after the stop = started %v, err %v, want no drive started", started, err)
		}
		if rows := heldHostCalls(t, path); len(rows) != 0 {
			t.Errorf("host calls of the held epic after the stop = %+v, want none stored", rows)
		}
		if runner.driving(driveHeld) {
			t.Error("the held epic has a drive under way after the stop, want none")
		}
	})
}
