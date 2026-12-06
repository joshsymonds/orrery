package enginehost

import (
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic names of the reach tests. reachTestRemote is the remote host that is heard or not, and reachTestController is
// the controller's own name.
const (
	reachTestController = "synthetic-controller"
	reachTestRemote     = "b"
)

// neverFires is the After of a Keeper whose hosts are never armed, so its timers never start. A nil channel never fires.
func neverFires(time.Duration) <-chan time.Time {
	return nil
}

// TestReachFromReportsPlacementAcceptsHeard59sAnd61s places work on a host whose last report is 59 s old, and then on one
// whose last report is 61 s old. Placement places the host both times: a host that reads unreachable is placed as a reachable
// one is, since its work waits in its inbox.
func TestReachFromReportsPlacementAcceptsHeard59sAnd61s(t *testing.T) {
	t.Parallel()
	fleet := fleettest.Start(t, reachTestRemote)
	placement := NewPlacement(PlacementConfig{
		Controller: reachTestController,
		Hosts:      map[string]Reacher{reachTestRemote: fleet.Holders[reachTestRemote]},
	})

	fleet.AdvanceClock(59 * time.Second)
	got, err := placement.Place(reachTestRemote)
	if err != nil {
		t.Fatalf("Place of host %s heard 59 s ago: %v", reachTestRemote, err)
	}
	if got != reachTestRemote {
		t.Fatalf("Place of host %s heard 59 s ago = %q, want %q", reachTestRemote, got, reachTestRemote)
	}

	fleet.AdvanceClock(2 * time.Second)
	got, err = placement.Place(reachTestRemote)
	if err != nil {
		t.Fatalf("Place of host %s heard 61 s ago: %v", reachTestRemote, err)
	}
	if got != reachTestRemote {
		t.Fatalf("Place of host %s heard 61 s ago = %q, want %q", reachTestRemote, got, reachTestRemote)
	}
}

// TestReachFromReportsNeverHeardHostIsPlaced places work on a host that the controller has never heard from. It is placed:
// its work waits in its inbox until the host first answers.
func TestReachFromReportsNeverHeardHostIsPlaced(t *testing.T) {
	t.Parallel()
	s, _ := openStore(t)
	keeper := fleetctl.New(fleetctl.Config{
		Store: s, Hosts: []string{reachTestRemote}, Now: fixedClock, After: neverFires,
	})
	host := fleethost.New(fleethost.Config{Name: reachTestRemote, Keeper: keeper})
	placement := NewPlacement(PlacementConfig{
		Controller: reachTestController,
		Hosts:      map[string]Reacher{reachTestRemote: host},
	})
	got, err := placement.Place(reachTestRemote)
	if err != nil {
		t.Fatalf("Place of a host never heard: %v", err)
	}
	if got != reachTestRemote {
		t.Fatalf("Place of a host never heard = %q, want %q", got, reachTestRemote)
	}
}

// TestReachFromReportsStartSayAcceptHeard59sAnd61s starts and stops sessions on a host whose last report is 59 s old, and then
// starts a session on it, and says to a stopped one, once the host is 61 s since its last report. Each is accepted: the work
// of each is queued for the host and sent over its open Take, whatever the host's reach.
func TestReachFromReportsStartSayAcceptHeard59sAnd61s(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	fleet := startNodeFleet(t, sh)
	s, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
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
	ctx := t.Context()

	fleet.AdvanceClock(59 * time.Second)
	id, err := m.Start(ctx, StartRequest{Dir: t.TempDir(), Prompt: nodePrompt, Host: reachTestRemote})
	if err != nil {
		t.Fatalf("Start on host %s heard 59 s ago: %v", reachTestRemote, err)
	}
	if err := m.Stop(ctx, id); err != nil {
		t.Fatalf("Stop of the session on host %s heard 59 s ago: %v", reachTestRemote, err)
	}
	if err := m.Say(ctx, SayRequest{ID: id, Text: "again"}); err != nil {
		t.Fatalf("Say that resumes a session on host %s heard 59 s ago: %v", reachTestRemote, err)
	}
	if err := m.Stop(ctx, id); err != nil {
		t.Fatalf("Stop of the resumed session on host %s heard 59 s ago: %v", reachTestRemote, err)
	}

	fleet.AdvanceClock(2 * time.Second)
	const lateID = "fedcba9876543210fedcba9876543210"
	late := StartRequest{ID: lateID, Dir: t.TempDir(), Prompt: nodePrompt, Host: reachTestRemote}
	if _, err = m.Start(ctx, late); err != nil {
		t.Fatalf("Start on host %s heard 61 s ago: %v", reachTestRemote, err)
	}
	if err = m.Say(ctx, SayRequest{ID: id, Text: "again"}); err != nil {
		t.Fatalf("Say that resumes a session on host %s heard 61 s ago: %v", reachTestRemote, err)
	}
}

// TestReachFromReportsSilentHostKeepsItsSession runs a session in its turn on a host that goes silent. The silence does not
// interrupt the session: its end watch waits for its host, so the session stays working and live, with no notice to its owner
// and no resume. The host's first report after the silence is its return, and it resumes nothing, since nothing was held.
func TestReachFromReportsSilentHostKeepsItsSession(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	fleet := startNodeFleet(t, sh)
	s, _ := openStore(t)
	applier := &noExitApplier{store: s, signal: make(chan struct{}, 1)}
	writer := NewWriter(WriterConfig{Applier: applier})
	startRun(t, writer)
	sink := &hostBackSink{fakeSink: &fakeSink{}, signal: make(chan struct{}, 1)}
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
		Notifier: sink,
	})
	t.Cleanup(m.Close)

	id, err := m.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "STALL", Host: reachTestRemote})
	if err != nil {
		t.Fatalf("Start on host %s: %v", reachTestRemote, err)
	}
	waitClaudeSession(t, applier, id)

	// The host goes silent: its last report is 61 s old, and its agent stops. Its holder keeps running, so the session stays
	// working and live, and its owner is told nothing.
	fleet.AdvanceClock(fleetctl.OfflineAfter + time.Second)
	fleet.StopAgent(t, reachTestRemote)
	fleet.WaitReach(t, reachTestRemote, false)
	requireSilentSession(t, m, s, sink, id, "while its host is silent")

	// The host's first report after the silence is its return. It resumes nothing: the session was never held.
	fleet.RestartAgent(t, reachTestRemote)
	requireSilentSession(t, m, s, sink, id, "after its host returned")
}

// requireSilentSession checks that session id is still working and live on its host, that its owner was told nothing, and
// that no resume prompt was stored for it. when says when the check is made, for the failure's text.
func requireSilentSession(t *testing.T, m *Manager, s *store.Store, sink *hostBackSink, id, when string) {
	t.Helper()
	row, err := s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("engine row %s %s: %v", id, when, err)
	}
	if row.State != string(protocol.StateWorking) {
		t.Fatalf("session %s %s is %s, want working", id, when, row.State)
	}
	if !slices.Contains(m.Live(), id) {
		t.Fatalf("session %s %s is not live: live = %v", id, when, m.Live())
	}
	if got := sink.got(); len(got) != 0 {
		t.Fatalf("notices %s = %+v, want none", when, got)
	}
	if n := resumePromptsOf(t, s, id); n != 0 {
		t.Fatalf("resume prompts %s = %d, want none", when, n)
	}
}

// resumePromptsOf returns how many prompts the store holds for session id that are resumePrompt.
func resumePromptsOf(t *testing.T, s *store.Store, id string) int {
	t.Helper()
	prompts, err := s.HolderPrompts(t.Context(), id)
	if err != nil {
		t.Fatalf("read the prompts of session %s: %v", id, err)
	}
	n := 0
	for _, prompt := range prompts {
		if prompt.Text == resumePrompt {
			n++
		}
	}
	return n
}

// waitClaudeSession waits until the store has applied the Claude session of session id, which its first turn stores.
func waitClaudeSession(t *testing.T, applier *noExitApplier, id string) {
	t.Helper()
	waitApplied(t, applier, "the Claude session of "+id, func(op store.EngineOp) bool {
		set, ok := op.(store.EngineSet)
		return ok && set.ID == id && set.Changes.ClaudeSession != nil
	})
}
