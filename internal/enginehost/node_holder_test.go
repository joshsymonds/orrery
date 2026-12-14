package enginehost

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joshsymonds/orrery/internal/fleethost"
	"github.com/joshsymonds/orrery/internal/fleettest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
)

// nodePrompt is the prompt the Start test sends to b, which the fake claude on b must read.
const nodePrompt = "prompt for the agent of b"

// nodeEnvB is the environment entry only the agent of b gives its sessions, so a child that runs under b's environment
// has it, and one that runs under the controller's does not.
const nodeEnvB = "ORRERY_TEST_NODE=b"

// nodeRig is a controller whose host b is the fleet's host b. The agent runs b's holders, in b's own state directory,
// under b's own environment and the fake claude, while the controller's claude does not exist.
type nodeRig struct {
	m *Manager
	// path is the store's path.
	path string
	// stateA and stateB are the state directories of the controller and of b.
	stateA, stateB string
}

// startNodeFleet starts the fleet of host b, whose agent runs b's holders under the shell sh, the fake claude and b's
// environment. The holders of the fleet's state directory are stopped when the test ends, after the managers over it
// close, so no holder the test leaves running outlives it.
func startNodeFleet(t *testing.T, sh string) *fleettest.Fleet {
	t.Helper()
	fleet := fleettest.StartWith(t, fleettest.Options{
		Shell:   sh,
		Claude:  fakeClaudePath(t),
		Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), nodeEnvB},
	}, "b")
	stopHolders(t, fleet.StateDirs["b"])
	return fleet
}

// newNodeRig starts the fleet of host b and returns the controller's manager, which names b as its host. The rig's
// controller runs a claude that does not exist, so no session of it can run on the controller.
func newNodeRig(t *testing.T) nodeRig {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	fleet := startNodeFleet(t, sh)
	stateA := holderRoot(t)
	claude := filepath.Join(t.TempDir(), "no-claude")
	if _, err := os.Stat(claude); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the controller's claude %s exists or cannot be checked: %v, want it absent", claude, err)
	}
	s, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	m := newHostedManager(t, Config{
		Shell:    sh,
		Claude:   claude,
		Environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		StateDir: stateA,
		HostName: "a",
		Hosts:    map[string]holderhost.Host{"b": fleet.Holders["b"]},
		Writer:   writer,
		Now:      fixedClock,
		Store:    s,
	})
	t.Cleanup(m.Close)
	return nodeRig{m: m, path: path, stateA: stateA, stateB: fleet.StateDirs["b"]}
}

// requireEnviron checks that the process pid runs with the environment entry want.
func requireEnviron(t *testing.T, pid int, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
	if err != nil {
		t.Fatalf("environment of process %d: %v", pid, err)
	}
	if !slices.Contains(strings.Split(string(data), "\x00"), want) {
		t.Fatalf("environment of process %d lacks %q", pid, want)
	}
}

func TestNodeHolderStartRunsSessionOnAgent(t *testing.T) {
	t.Parallel()
	rig := newNodeRig(t)
	dir := t.TempDir()
	id, err := rig.m.Start(t.Context(), StartRequest{Dir: dir, Prompt: nodePrompt, Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	if _, err := os.Stat(holderDir(t, rig.stateB, id)); err != nil {
		t.Fatalf("holder of %s under b's state directory: %v", id, err)
	}
	if _, err := os.Stat(holderDir(t, rig.stateA, id)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("holder of %s under the controller's state directory: stat = %v, want none", id, err)
	}
	waitHistory(t, engineOf(rig.m), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	// The fake claude appends each line it reads from stdin to fakeclaude.stdin in its directory, before it replies.
	stdin, err := os.ReadFile(filepath.Join(dir, "fakeclaude.stdin"))
	if err != nil {
		t.Fatalf("prompts the child on b read: %v", err)
	}
	if !strings.Contains(string(stdin), nodePrompt) {
		t.Fatalf("prompts the child on b read = %q, want the prompt %q", stdin, nodePrompt)
	}
	requireEnviron(t, fakePID(t, dir), nodeEnvB)
	if host := historyOf(t, rig.path, id).Host; host != "b" {
		t.Fatalf("row host = %q, want b", host)
	}
}

func TestNodeHolderStopEndsChildAndClearsHolder(t *testing.T) {
	t.Parallel()
	rig := newNodeRig(t)
	dir := t.TempDir()
	id, err := rig.m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "hi", Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	waitHistory(t, engineOf(rig.m), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	pid := fakePID(t, dir)
	if err := rig.m.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop of the session on b: %v", err)
	}
	requireGone(t, pid)
	requireDirGone(t, holderDir(t, rig.stateB, id))
}

func TestNodeHolderSayResumesSessionOnAgent(t *testing.T) {
	t.Parallel()
	rig := newNodeRig(t)
	dir := t.TempDir()
	id, err := rig.m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "hi", Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	waitHistory(t, engineOf(rig.m), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	if err := rig.m.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := rig.m.Say(t.Context(), SayRequest{ID: id, Text: "again"}); err != nil {
		t.Fatalf("Say of the stopped session on b: %v", err)
	}
	waitHistory(t, engineOf(rig.m), rig.path, id, "the resumed reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 2")
	})
	if _, err := os.Stat(holderDir(t, rig.stateB, id)); err != nil {
		t.Fatalf("holder of %s under b's state directory after the resume: %v", id, err)
	}
	if _, err := os.Stat(holderDir(t, rig.stateA, id)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("resume of %s on b launched a holder under the controller's state directory: stat = %v", id, err)
	}
}

// storedStopKeeper holds one stop unsettled while the real fleet host tries to clear its session.
type storedStopKeeper struct {
	fleethost.Keeper
	fleethost.StoringKeeper
	stopDone chan struct{}
	mu       sync.Mutex
	events   []string
}

func (k *storedStopKeeper) record(event string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.events = append(k.events, event)
}

func (k *storedStopKeeper) snapshot() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.events)
}

// Reach reports the host present throughout the stop.
func (*storedStopKeeper) Reach(string) (bool, <-chan struct{}) {
	return true, nil
}

// AwaitStops waits for the test to release the stored stop or for the clear deadline.
func (k *storedStopKeeper) AwaitStops(ctx context.Context, _, id string) error {
	k.record("waiting for " + id)
	select {
	case <-k.stopDone:
		k.record("stop completed")
		return nil
	case <-ctx.Done():
		k.record(ctx.Err().Error())
		return ctx.Err()
	}
}

// CallHost takes one virtual second to remove the directory.
func (k *storedStopKeeper) CallHost(ctx context.Context, _ string, work *fleetv1.Work) (*fleetv1.Result, error) {
	select {
	case <-time.After(time.Second):
		k.record("removed " + work.GetClear().GetSession())
		return &fleetv1.Result{Ok: true}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// TestNodeHolderStoredStopBudget exercises the shared deadline for a stored stop and its clear.
func TestNodeHolderStoredStopBudget(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"delayed-stop", "bounded-wait"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				k := &storedStopKeeper{stopDone: make(chan struct{})}
				host := fleethost.New(fleethost.Config{Name: "b", Keeper: k})
				m := &Manager{logger: slog.New(slog.DiscardHandler)}
				ctx, cancel := context.WithCancel(t.Context())
				cancel() // The caller ending must not cut the stop short.
				start := time.Now()
				returned := make(chan struct{})
				go func() {
					m.clearStopped(ctx, &liveSession{host: host, id: "session"})
					k.record("returned")
					close(returned)
				}()

				want := []string{"waiting for session", context.DeadlineExceeded.Error(), "returned"}
				bound := holderStopWait
				if name == "delayed-stop" {
					delay := (clearTimeout + holder.StopTimeout) / 2
					<-time.After(delay)
					synctest.Wait()
					pending := k.snapshot()
					t.Logf("virtual %v (old clear deadline %v): %v", time.Since(start), clearTimeout, pending)
					if !slices.Equal(pending, []string{"waiting for session"}) {
						t.Fatalf("expected pending stop without removal or return, got %v", pending)
					}
					close(k.stopDone)
					synctest.Wait()
					t.Logf("virtual %v: %v", time.Since(start), k.snapshot())
					want = []string{"waiting for session", "stop completed", "removed session", "returned"}
					bound = delay + time.Second
				}
				<-returned
				elapsed := time.Since(start)
				events := k.snapshot()
				t.Logf("virtual %v: %v", elapsed, events)
				if elapsed != bound || !slices.Equal(events, want) {
					t.Fatalf("want %v at %v, got %v at %v", want, bound, events, elapsed)
				}
			})
		})
	}
}
