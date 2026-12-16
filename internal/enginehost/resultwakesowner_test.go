package enginehost

import (
	"os"
	"os/exec"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// wakeRig is a controller whose manager names host b, over a fleet whose agent on b runs the fake claude. Its writer applies
// to store, and each batch it applies signals the applier, so a test waits on the store rather than on a clock.
type wakeRig struct {
	fleet   *fleettest.Fleet
	m       *Manager
	s       *store.Store
	path    string
	applier *noExitApplier
}

// newWakeRig starts the fleet of host b, and returns the rig over a new store.
func newWakeRig(t *testing.T) wakeRig {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	fleet := startNodeFleet(t, sh)
	s, path := openStore(t)
	applier := &noExitApplier{store: s, signal: make(chan struct{}, 1)}
	writer := NewWriter(WriterConfig{Applier: applier})
	startRun(t, writer)
	m := newHostedManager(t, Config{
		Shell:    sh,
		Claude:   fakeClaudePath(t),
		Environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		StateDir: holderRoot(t),
		HostName: reachTestController,
		Hosts:    map[string]holderhost.Host{reachTestRemote: fleet.Holders[reachTestRemote]},
		Writer:   writer,
		Now:      fixedClock,
		Store:    s,
	})
	t.Cleanup(m.Close)
	return wakeRig{fleet: fleet, m: m, s: s, path: path, applier: applier}
}

// stopUnheard stops the agent of host b, and moves the fleet's clock until b reads unreachable, so b has been unheard past
// fleetctl.OfflineAfter. The agent stays stopped until the test restarts it, which is when b answers its queued work.
func (r wakeRig) stopUnheard(t *testing.T) {
	t.Helper()
	r.fleet.StopAgent(t, reachTestRemote)
	r.fleet.WaitReach(t, reachTestRemote, false)
}

// queuedCall runs call in its own goroutine, and returns the channel its error comes on once it ends. It waits until the
// fleet counts a round trip that call queues in host's inbox, so the call is known to be waiting on its host when this
// returns. A call that ends before it queues fails the test at once.
func queuedCall(t *testing.T, fleet *fleettest.Fleet, host string, call func() error) <-chan error {
	t.Helper()
	before := fleet.RoundTrips(t, host)
	done := make(chan error, 1)
	go func() { done <- call() }()
	ended, answer := waittest.Closed(done)
	waittest.Until(t, ended, "the call queues its work in "+host+"'s inbox", func() bool {
		return fleet.RoundTrips(t, host) > before
	})
	return answer
}

// TestResultWakesOwnerPlaceAcceptsUnheardHost places host b while it has been unheard past fleetctl.OfflineAfter. Placement
// accepts it, and host work placed on it is queued: it completes once b's agent answers, after b returns.
func TestResultWakesOwnerPlaceAcceptsUnheardHost(t *testing.T) {
	t.Parallel()
	fleet := fleettest.Start(t, reachTestRemote)
	placement := NewPlacement(PlacementConfig{
		Controller: reachTestController,
		Hosts:      map[string]Reacher{reachTestRemote: fleet.Holders[reachTestRemote]},
	})
	fleet.StopAgent(t, reachTestRemote)
	fleet.WaitReach(t, reachTestRemote, false)

	got, err := placement.Place(reachTestRemote)
	if err != nil {
		t.Fatalf("Place of host %s unheard past OfflineAfter: %v", reachTestRemote, err)
	}
	if got != reachTestRemote {
		t.Fatalf("Place of host %s unheard past OfflineAfter = %q, want it placed", reachTestRemote, got)
	}

	answer := queuedCall(t, fleet, got, func() error {
		_, sessionsErr := fleet.Holders[got].Sessions(t.Context())
		return sessionsErr
	})
	fleet.RestartAgent(t, reachTestRemote)
	if err = <-answer; err != nil {
		t.Fatalf("the work on %s after the host returned: %v", got, err)
	}
}

// TestResultWakesOwnerStartOnUnheardHostQueues starts a session on host b while b has been unheard past fleetctl.OfflineAfter.
// A keyed start returns its id while b is away. Its launch waits in b's inbox and the first prompt
// reaches the child once when b returns.
func TestResultWakesOwnerStartOnUnheardHostQueues(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	r.stopUnheard(t)

	const id = "0123456789abcdef0123456789abcdef"
	dir := t.TempDir()
	before := r.fleet.RoundTrips(t, reachTestRemote)
	got, err := r.m.Start(t.Context(), StartRequest{
		ID: id, Dir: dir, Prompt: nodePrompt, Host: reachTestRemote,
	})
	if err != nil || got != id {
		t.Fatalf("Start while host %s is away: %q, %v", reachTestRemote, got, err)
	}
	waittest.Until(t, nil, "the launch reaches the offline host's inbox", func() bool {
		return r.fleet.RoundTrips(t, reachTestRemote) > before
	})
	r.fleet.RestartAgent(t, reachTestRemote)
	waitHistory(t, engineOf(r.m), r.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	if n := stdinLinesWith(t, dir, nodePrompt); n != 1 {
		t.Fatalf("the child read the opening prompt %d times, want once", n)
	}
}

// TestResultWakesOwnerSayOnUnheardHostQueues says a message to a session on host b while b has been unheard past
// fleetctl.OfflineAfter. The say is not refused: its host work waits in b's inbox until b returns, and then the say completes,
// and the session's child reads the message.
func TestResultWakesOwnerSayOnUnheardHostQueues(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	dir := t.TempDir()
	id, err := r.m.Start(t.Context(), StartRequest{Dir: dir, Prompt: nodePrompt, Host: reachTestRemote})
	if err != nil {
		t.Fatalf("Start on host %s: %v", reachTestRemote, err)
	}
	waitHistory(t, engineOf(r.m), r.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	r.stopUnheard(t)

	answer := queuedCall(t, r.fleet, reachTestRemote, func() error {
		return r.m.Say(t.Context(), SayRequest{ID: id, Text: "again"})
	})
	r.fleet.RestartAgent(t, reachTestRemote)
	if err = <-answer; err != nil {
		t.Fatalf("Say to a session on %s after the host returned: %v", reachTestRemote, err)
	}
	waitHistory(t, engineOf(r.m), r.path, id, "the reply to the say", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 2")
	})
	if n := stdinLinesWith(t, dir, "again"); n != 1 {
		t.Fatalf("the child read the say %d times, want once", n)
	}
}

// TestResultWakesOwnerResumeOnUnheardHostQueues resumes a stopped session on host b while b has been unheard past
// fleetctl.OfflineAfter. The resume is not refused: its spawn's host work waits in b's inbox until b returns. Then the resume
// completes with the session live.
func TestResultWakesOwnerResumeOnUnheardHostQueues(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	id, err := r.m.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: nodePrompt, Host: reachTestRemote})
	if err != nil {
		t.Fatalf("Start on host %s: %v", reachTestRemote, err)
	}
	waitHistory(t, engineOf(r.m), r.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	waitClaudeSession(t, r.applier, id)
	if err = r.m.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop of the session on host %s: %v", reachTestRemote, err)
	}
	row, err := r.s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("engine row %s: %v", id, err)
	}
	r.stopUnheard(t)

	lived := make(chan string, 1)
	answer := queuedCall(t, r.fleet, reachTestRemote, func() error {
		live, resumeErr := r.m.resume(t.Context(), row)
		if resumeErr != nil {
			return resumeErr
		}
		lived <- live.id
		return nil
	})
	r.fleet.RestartAgent(t, reachTestRemote)
	if err = <-answer; err != nil {
		t.Fatalf("resume on host %s after the host returned: %v", reachTestRemote, err)
	}
	if got := <-lived; got != id {
		t.Fatalf("resume on host %s made session %s live, want %s", reachTestRemote, got, id)
	}
}
