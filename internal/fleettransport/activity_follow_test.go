package fleettransport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// runningRig drives the destination through launch until the child is running and
// waiting, with its first output already durable. Nothing is finished or collected.
func runningRig(t *testing.T) *supervisionRig {
	t.Helper()
	r := newSupervision(t)
	r.stage(t)
	if r.send(t, supervisionLaunch())[0].GetStatus().GetPhase() != wire.Phase_PHASE_PROVISIONING {
		t.Fatal("launch did not start")
	}
	r.watch(t)
	r.await(t, wire.Phase_PHASE_RUNNING)
	r.await(t, "waiting for child")
	return r
}

func resumeFrame(fence *wire.Fence, cursor *wire.Cursor) *wire.Frame {
	return &wire.Frame{Version: ProtocolVersion, Fence: fence, Operation: &wire.Frame_Resume{Resume: cursor}}
}

// liveFollow follows the attempt live until its first pulse or refusal, then ends
// the follow by canceling its context. Every frame sent is returned with the error.
func liveFollow(t *testing.T, sub *subscription, fence *wire.Fence, cursor *wire.Cursor) ([]*wire.Frame, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var replies []*wire.Frame
	err := sub.Handle(ctx, resumeFrame(fence, cursor), func(f *wire.Frame) error {
		replies = append(replies, f)
		if f.GetPulse() != nil || f.GetRefused() != nil {
			cancel()
		}
		return nil
	})
	return replies, err
}

// liveSubscription is a fresh live follower: a Resume on it follows the attempt
// live and consumes the flag, so every follow takes its own.
func liveSubscription(r *supervisionRig) *subscription {
	return &subscription{Destination: r.supervisor, changes: &notifications{changed: make(chan struct{})}, live: true}
}

// followedRunning requires the live follow to end by its cancelled link after the
// running replay, with no refusal, and the cursor advanced over the output.
func followedRunning(t *testing.T, sub *subscription, fence *wire.Fence) {
	t.Helper()
	cursor := &wire.Cursor{}
	replies, err := liveFollow(t, sub, fence, cursor)
	if !errors.Is(err, ErrLinkLost) {
		t.Fatalf("live follow ended with %v, not the link lost by the cancelled follow", err)
	}
	requireRunningReplay(t, replies, cursor)
}

// The running output and its pulse are replayed exactly once, with the cursor
// advanced to the replayed end, and no refusal is sent.
func requireRunningReplay(t *testing.T, replies []*wire.Frame, cursor *wire.Cursor) {
	t.Helper()
	var progress, pulse bool
	for _, f := range replies {
		if f.GetRefused() != nil {
			t.Fatalf("live follow refused a running attempt: %v", f.GetRefused().GetReason())
		}
		if p := f.GetProgress(); p != nil {
			progress = progress || string(p.Redacted) == "guarded"
		}
		pulse = pulse || f.GetPulse() != nil
	}
	if !progress || !pulse {
		t.Fatalf("live follow replayed progress=%v pulse=%v, want both: %v", progress, pulse, replies)
	}
	if cursor.StdoutOffset != int64(len("guarded")) {
		t.Fatalf("cursor stdout offset %d, want %d", cursor.StdoutOffset, len("guarded"))
	}
}

func rootNames(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	slices.Sort(names)
	return names
}

// A live follow of a running attempt is not custody. While an exclusion is held,
// its read-only progress and pulse still replay, and an ordinary Resume is still
// refused. After the exact release, the live follow replays and leaves no residue.
func TestFleetR12_LiveFollowReplaysRunningOutputUnderHeldExclusion(t *testing.T) {
	r := runningRig(t)
	owner := newActivityOwner(t, r.cfg.PrivateRoot, "boot", 7, &fixedInventory{view: soleView(activityWant())})
	lease, err := owner.Acquire(t.Context(), activityWant())
	checkReturn(t, err)
	// The exclusion's durable generation counter persists by design. The live
	// follows must add or remove nothing beyond it.
	held := rootNames(t, r.cfg.PrivateRoot)

	cursor := &wire.Cursor{}
	replies, err := liveFollow(t, liveSubscription(r), r.fence, cursor)
	if !errors.Is(err, ErrLinkLost) {
		t.Fatalf("live follow ended with %v, not the link lost by the cancelled follow", err)
	}
	requireRunningReplay(t, replies, cursor)

	// The ordinary Resume keeps its custody refusal under the same exclusion.
	ordinary := &subscription{Destination: r.supervisor}
	var refused []*wire.Frame
	checkReturn(t, ordinary.Handle(t.Context(), resumeFrame(r.fence, &wire.Cursor{}), func(f *wire.Frame) error {
		refused = append(refused, f)
		return nil
	}))
	if !refusedUnresolved(refused) {
		t.Fatalf("ordinary resume admitted under a held exclusion: %v", refused)
	}
	if r.load(t).Collection != nil || r.load(t).Cleanup != nil {
		t.Fatal("live follow or refused resume changed the attempt")
	}
	if got := rootNames(t, r.cfg.PrivateRoot); !slices.Equal(got, held) {
		t.Fatalf("held-exclusion follows left residue in the private root: %v, want %v", got, held)
	}

	checkReturn(t, owner.Release(t.Context(), lease))
	if _, err := os.Lstat(filepath.Join(owner.root, activityRecord)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("exclusion record remained after exact release: %v", err)
	}
	released := rootNames(t, r.cfg.PrivateRoot)
	followedRunning(t, liveSubscription(r), r.fence)
	if got := rootNames(t, r.cfg.PrivateRoot); !slices.Equal(got, released) {
		t.Fatalf("live follow after release left residue in the private root: %v, want %v", got, released)
	}
}

// A substituted identity replays nothing while an exclusion is held, and the
// substitute is refused rather than read. The exact identity still replays after
// the exact release.
func TestFleetR12_LiveFollowSubstitutedIdentityReplaysNothing(t *testing.T) {
	r := runningRig(t)
	owner := newActivityOwner(t, r.cfg.PrivateRoot, "boot", 7, &fixedInventory{view: soleView(activityWant())})
	lease, err := owner.Acquire(t.Context(), activityWant())
	checkReturn(t, err)

	substitute, ok := proto.Clone(r.fence).(*wire.Fence)
	if !ok {
		t.Fatal("fence clone is not a fence")
	}
	substitute.AttemptId = "substitute-attempt"
	replies, _ := liveFollow(t, liveSubscription(r), substitute, &wire.Cursor{})
	for _, f := range replies {
		if f.GetProgress() != nil || f.GetPulse() != nil {
			t.Fatalf("substituted identity replayed the running attempt: %v", f)
		}
	}

	checkReturn(t, owner.Release(t.Context(), lease))
	followedRunning(t, liveSubscription(r), r.fence)
}

// loadCounter counts the state loads a destination makes through its port.
type loadCounter struct {
	State[Ownership]
	loads int
}

func (c *loadCounter) Load(ctx context.Context, key Key) (Ownership, uint64, error) {
	c.loads++
	return c.State.Load(ctx, key)
}

// A live observation reads only an attempt already loaded in this destination.
// A fresh destination over the same durable running attempt, or over a fence with
// no attempt at all, loads nothing, prepares nothing, and takes no custody: it
// refuses as unresolved, and the root and the durable attempt stay unchanged.
func TestFleetR12_LiveObserveNeverLoadsUnloadedAttempt(t *testing.T) {
	r := runningRig(t)
	missing, ok := proto.Clone(r.fence).(*wire.Fence)
	if !ok {
		t.Fatal("fence clone is not a fence")
	}
	missing.AttemptId = "never-recorded-attempt"
	for name, fence := range map[string]*wire.Fence{"unloaded": r.fence, "missing": missing} {
		t.Run(name, func(t *testing.T) {
			counter := &loadCounter{State: r.cfg.State}
			cfg := r.cfg
			cfg.State = counter
			fresh := NewSupervisor(cfg)
			before := rootNames(t, r.cfg.PrivateRoot)
			var sent []*wire.Frame
			reply := workerReply{fence: fence, send: func(f *wire.Frame) error {
				sent = append(sent, f)
				return nil
			}}
			cursor := &wire.Cursor{}
			deferred, err := fresh.observe(t.Context(), fence, cursor, reply)
			if err != nil || deferred {
				t.Fatalf(
					"observe of a %s attempt returned deferred=%v err=%v, want a refusal frame",
					name,
					deferred,
					err,
				)
			}
			if !refusedUnresolved(sent) {
				t.Fatalf("observe of a %s attempt sent %v, want only an unresolved refusal", name, sent)
			}
			if counter.loads != 0 {
				t.Fatalf("observe of a %s attempt loaded state %d times, want none", name, counter.loads)
			}
			if got := rootNames(t, r.cfg.PrivateRoot); !slices.Equal(got, before) {
				t.Fatalf("observe of a %s attempt changed the private root: %v, want %v", name, got, before)
			}
			if cursor.StdoutOffset != 0 || cursor.StderrOffset != 0 || cursor.DiagnosticOffset != 0 {
				t.Fatalf("observe of a %s attempt moved the cursor: %v", name, cursor)
			}
		})
	}
}

// A completion that races a live observation defers it. The loaded attempt has
// moved past running, so nothing is replayed and the cursor stays where it was.
func TestFleetR12_LiveObserveDeferredCompletionKeepsCursor(t *testing.T) {
	r := runningRig(t)
	a := r.supervisor.attempt(ownerKey(r.fence))
	a.mu.Lock()
	a.owner.Status = &wire.Status{Phase: wire.Phase_PHASE_COLLECTING}
	a.mu.Unlock()

	var sent []*wire.Frame
	reply := workerReply{fence: r.fence, send: func(f *wire.Frame) error {
		sent = append(sent, f)
		return nil
	}}
	cursor := &wire.Cursor{}
	deferred, err := r.supervisor.observe(t.Context(), r.fence, cursor, reply)
	if err != nil || !deferred {
		t.Fatalf("observe after completion returned deferred=%v err=%v, want deferred", deferred, err)
	}
	if len(sent) != 0 {
		t.Fatalf("deferred observation sent %v, want nothing", sent)
	}
	if cursor.StdoutOffset != 0 || cursor.StderrOffset != 0 || cursor.DiagnosticOffset != 0 {
		t.Fatalf("deferred observation moved the cursor: %v", cursor)
	}
}

// A live follow of an attempt this destination has not loaded loads nothing: its
// status read refuses as unresolved, so no restore or custody can start, and the
// durable attempt and the private root stay unchanged.
func TestFleetR12_LiveFollowNeverLoadsUnloadedAttempt(t *testing.T) {
	r := runningRig(t)
	counter := &loadCounter{State: r.cfg.State}
	cfg := r.cfg
	cfg.State = counter
	fresh := NewSupervisor(cfg)
	before := rootNames(t, r.cfg.PrivateRoot)
	sub := &subscription{Destination: fresh, changes: &notifications{changed: make(chan struct{})}, live: true}
	replies, _ := liveFollow(t, sub, r.fence, &wire.Cursor{})
	if counter.loads != 0 {
		t.Fatalf("live follow of an unloaded attempt loaded state %d times, want none", counter.loads)
	}
	for _, f := range replies {
		if f.GetProgress() != nil || f.GetPulse() != nil {
			t.Fatalf("live follow of an unloaded attempt replayed output: %v", f)
		}
	}
	if !refusedUnresolved(replies) {
		t.Fatalf("live follow of an unloaded attempt sent %v, want an unresolved refusal", replies)
	}
	if got := rootNames(t, r.cfg.PrivateRoot); !slices.Equal(got, before) {
		t.Fatalf("live follow of an unloaded attempt changed the private root: %v, want %v", got, before)
	}
}

// A live follow of a loaded attempt that went unknown, with no drive running, must
// not reconcile it. Reconcile observes, saves and drives custody, which only an
// ordinary Resume or Inspect may do under the activity exclusion. The live read
// refuses as unresolved, and the loaded and durable revisions stay where they were.
func TestFleetR12_LiveFollowLoadedUnknownNeverReconciles(t *testing.T) {
	r := runningRig(t)
	a := r.supervisor.attempt(ownerKey(r.fence))
	a.mu.Lock()
	done := a.done
	a.mu.Unlock()
	if done == nil {
		t.Fatal("running rig has no drive to stop")
	}
	// The child dies, as a crashed worker would, and the drive ends on its own.
	checkReturn(t, r.Stop(t.Context(), Scope{}))
	<-done
	a.mu.Lock()
	if a.done != nil || a.fault != nil {
		a.mu.Unlock()
		t.Fatalf("stopped drive left done=%v fault=%v", a.done != nil, a.fault)
	}
	err := a.phase(t.Context(), wire.Phase_PHASE_UNKNOWN)
	before := a.revision
	a.mu.Unlock()
	checkReturn(t, err)

	replies, err := liveFollow(t, liveSubscription(r), r.fence, &wire.Cursor{})
	checkReturn(t, err)
	a.mu.Lock()
	after, phase, fault := a.revision, a.owner.Status.Phase, a.fault
	a.mu.Unlock()
	_, durable, err := r.Load(t.Context(), ownerKey(r.fence))
	checkReturn(t, err)
	if after != before || durable != before || phase != wire.Phase_PHASE_UNKNOWN || fault != nil {
		t.Fatalf("live follow of a loaded unknown attempt moved it: revision %d->%d durable %d phase %v fault %v",
			before, after, durable, phase, fault)
	}
	if !refusedUnresolved(replies) {
		t.Fatalf("live follow of a loaded unknown attempt sent %v, want an unresolved refusal", replies)
	}
}

// authorizeCounter counts the authority checks a destination makes.
type authorizeCounter struct {
	WorkerAuthority
	calls int
}

func (c *authorizeCounter) Authorize(ctx context.Context, frame *wire.Frame) (Policy, error) {
	c.calls++
	return c.WorkerAuthority.Authorize(ctx, frame)
}

// One live status read checks authority once, then reads the loaded attempt under its
// lock without a second authorization in the ordinary request path.
func TestFleetR12_LiveStatusAuthorizesOnce(t *testing.T) {
	r := runningRig(t)
	counter := &authorizeCounter{WorkerAuthority: r.cfg.Authority}
	r.supervisor.WorkerConfig.Authority = counter
	sub := &subscription{Destination: r.supervisor, changes: &notifications{changed: make(chan struct{})}, live: true}
	inspect := &wire.Frame{
		Version:   ProtocolVersion,
		Fence:     r.fence,
		Operation: &wire.Frame_Inspect{Inspect: &wire.Inspect{}},
	}
	var replies []*wire.Frame
	err := sub.inspectLoaded(t.Context(), inspect, func(f *wire.Frame) error {
		replies = append(replies, f)
		return nil
	})
	checkReturn(t, err)
	if counter.calls != 1 {
		t.Fatalf("live status read authorized %d times, want once", counter.calls)
	}
	if len(replies) == 0 || replies[0].GetStatus() == nil {
		t.Fatalf("live status read of a loaded running attempt sent %v, want a status", replies)
	}
}
