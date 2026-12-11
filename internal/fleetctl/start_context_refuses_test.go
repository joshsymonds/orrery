package fleetctl_test

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// startRefusalHangGuard is how long a refused await may take to answer before the test calls it hung. A refusal answers at
// once, so the guard never elapses in a passing run.
const startRefusalHangGuard = 30 * time.Second

// startRefusal is one call of Config.StartAwait: the host and the kind of the await the start context refused.
type startRefusal struct {
	host string
	kind string
}

// startRefusalRig is a Keeper over a new store whose Config.StartAwait sends each call on refusals, so a test sees each refusal
// the Keeper reports.
type startRefusalRig struct {
	store    *store.Store
	keeper   *fleetctl.Keeper
	refusals chan startRefusal
}

// newStartRefusalRig returns a startRefusalRig with a Keeper over a new store, which the test closes when it ends.
func newStartRefusalRig(t *testing.T) *startRefusalRig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	rig := &startRefusalRig{store: st, refusals: make(chan startRefusal, 16)}
	rig.keeper = fleetctl.New(fleetctl.Config{
		Store:  st,
		Now:    inboxNow,
		Logger: slog.New(slog.DiscardHandler),
		StartAwait: func(host, kind string) {
			rig.refusals <- startRefusal{host: host, kind: kind}
		},
	})
	return rig
}

// followWriteWork returns the Work of a write to the follow named f1, without an id.
func followWriteWork() *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Write{Write: &fleetv1.Write{
		Follow: "f1", WriteId: "w1", Data: []byte("y\n"),
	}}}
}

// awaitRefusal runs do, an await the start context refuses, in its own goroutine, and returns the error it answers with. The hang
// guard fails the test when the await has not answered, so a refusal that is missing fails the test instead of blocking it.
func awaitRefusal(t *testing.T, do func() error) error {
	t.Helper()
	answer := make(chan error, 1)
	go func() {
		answer <- do()
	}()
	select {
	case err := <-answer:
		return err
	case <-time.After(startRefusalHangGuard):
	}
	t.Fatal("the await did not answer: an await under the start context answers at once")
	return nil
}

// requireStartRefused fails the test unless err is the StartAwaitError of an await of kind on paneHost, which matches
// holderhost.ErrUnreachable; unless the Keeper reported that one refusal; and unless paneHost's inbox holds no unsettled item.
func requireStartRefused(t *testing.T, rig *startRefusalRig, err error, kind string) {
	t.Helper()
	var refused *fleetctl.StartAwaitError
	if !errors.As(err, &refused) {
		t.Fatalf("error = %v, want a *StartAwaitError", err)
	}
	if refused.Host != paneHost || refused.Kind != kind {
		t.Fatalf("StartAwaitError names host %s and kind %s, want host %s and kind %s",
			refused.Host, refused.Kind, paneHost, kind)
	}
	if !errors.Is(err, holderhost.ErrUnreachable) {
		t.Fatalf("error = %v, want one matching holderhost.ErrUnreachable", err)
	}
	select {
	case got := <-rig.refusals:
		if got != (startRefusal{host: paneHost, kind: kind}) {
			t.Fatalf("StartAwait was called with %v, want host %s and kind %s", got, paneHost, kind)
		}
	default:
		t.Fatal("StartAwait was not called for the refusal")
	}
	select {
	case got := <-rig.refusals:
		t.Fatalf("StartAwait was called again with %v, want one report", got)
	default:
	}
	items, readErr := rig.store.UnsettledWork(t.Context(), paneHost)
	if readErr != nil {
		t.Fatalf("UnsettledWork %s: %v", paneHost, readErr)
	}
	if len(items) != 0 {
		t.Fatalf("inbox of %s holds %v, want nothing: a refused await queues no Work", paneHost, idsOf(items))
	}
}

// TestStartContextRefusesCallHost checks that CallHost under a context the start marks answers at once with a StartAwaitError
// that names the host and the Work's kind, stores no item, and reports the refusal once. The write path is refused too, since
// CallHost refuses before it dispatches a write.
func TestStartContextRefusesCallHost(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		work *fleetv1.Work
		kind string
	}{
		{name: "sessions", work: sessionsWork(), kind: "sessions"},
		{name: "write", work: followWriteWork(), kind: "write"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newStartRefusalRig(t)
			ctx, _ := startctx.Begin(t.Context())
			err := awaitRefusal(t, func() error {
				_, callErr := rig.keeper.CallHost(ctx, paneHost, tc.work)
				return callErr
			})
			requireStartRefused(t, rig, err, tc.kind)
		})
	}
}

// TestStartContextRefusesCall checks that Call under a context the start marks answers at once with a StartAwaitError that names
// the host and the Work's kind, queues nothing, and reports the refusal once.
func TestStartContextRefusesCall(t *testing.T) {
	t.Parallel()
	rig := newStartRefusalRig(t)
	ctx, _ := startctx.Begin(t.Context())
	err := awaitRefusal(t, func() error {
		_, callErr := rig.keeper.Call(ctx, paneHost, screenWork())
		return callErr
	})
	requireStartRefused(t, rig, err, "screen")
}

// TestStartContextRefusesAwaitStops checks that AwaitStops under a context the start marks answers at once with a StartAwaitError
// that names the host and the kind stop, queues nothing, and reports the refusal once.
func TestStartContextRefusesAwaitStops(t *testing.T) {
	t.Parallel()
	rig := newStartRefusalRig(t)
	ctx, _ := startctx.Begin(t.Context())
	err := awaitRefusal(t, func() error {
		return rig.keeper.AwaitStops(ctx, paneHost, "session-1")
	})
	requireStartRefused(t, rig, err, "stop")
}

// requireAwaitsHost checks that CallHost under ctx waits for paneHost as it does outside the start: it stays pending until the
// host's Take sends the item and the host reports its Result, and then it answers with that Result, with no refusal reported.
func requireAwaitsHost(ctx context.Context, t *testing.T, rig *startRefusalRig) {
	t.Helper()
	answers := startCallHost(ctx, rig.keeper, sessionsWork())
	takeCtx, cancelTake := context.WithCancel(ctx)
	works, takeErr := runTake(takeCtx, rig.keeper)
	sent := <-works
	select {
	case answer := <-answers:
		t.Fatalf("CallHost answered %v before the host did, want it pending", answer)
	default:
	}
	want := &fleetv1.Result{Id: sent.GetId(), Ok: true, Detail: "two sessions"}
	if _, err := rig.keeper.Report(ctx, paneHost, reportOf(want)); err != nil {
		t.Fatalf("Report from %s: %v", paneHost, err)
	}
	answer := <-answers
	if answer.err != nil {
		t.Fatalf("CallHost: %v", answer.err)
	}
	if !proto.Equal(answer.result, want) {
		t.Fatalf("CallHost answered %v, want the Result %v", answer.result, want)
	}
	endTake(t, cancelTake, takeErr)
	select {
	case got := <-rig.refusals:
		t.Fatalf("StartAwait was called with %v for an await that is not under the start, want no refusal", got)
	default:
	}
}

// TestStartContextRefusesUnmarkedWaits checks that an await under a context the start does not mark waits for its host as it does
// outside the start, and that a context Leave unmarks does the same.
func TestStartContextRefusesUnmarkedWaits(t *testing.T) {
	t.Parallel()
	t.Run("background", func(t *testing.T) {
		t.Parallel()
		requireAwaitsHost(context.Background(), t, newStartRefusalRig(t))
	})
	t.Run("left", func(t *testing.T) {
		t.Parallel()
		ctx, _ := startctx.Begin(t.Context())
		requireAwaitsHost(startctx.Leave(ctx), t, newStartRefusalRig(t))
	})
}

// TestStartContextRefusesDerivedBeforeReady checks that a context derived from the start context before Ready awaits its host
// normally once Ready is called, as the router's restored notices derive theirs: the refusal ends at Ready for every context.
func TestStartContextRefusesDerivedBeforeReady(t *testing.T) {
	t.Parallel()
	t.Run("with_cancel", func(t *testing.T) {
		t.Parallel()
		rig := newStartRefusalRig(t)
		ctx, start := startctx.Begin(t.Context())
		derived, cancel := context.WithCancel(ctx)
		defer cancel()
		start.Ready()
		requireAwaitsHost(derived, t, rig)
	})
	t.Run("without_cancel", func(t *testing.T) {
		t.Parallel()
		rig := newStartRefusalRig(t)
		ctx, start := startctx.Begin(t.Context())
		derived := context.WithoutCancel(ctx)
		start.Ready()
		requireAwaitsHost(derived, t, rig)
	})
}

// TestStartContextRefusesDerivedAfterReady checks that a context derived from the start context after Ready is unmarked: CallHost
// under it waits for its host as it does outside the start, with no refusal reported.
func TestStartContextRefusesDerivedAfterReady(t *testing.T) {
	t.Parallel()
	rig := newStartRefusalRig(t)
	ctx, start := startctx.Begin(t.Context())
	start.Ready()
	derived, cancel := context.WithCancel(ctx)
	defer cancel()
	requireAwaitsHost(derived, t, rig)
}
