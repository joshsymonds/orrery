package enginehost

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/holderhost"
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

// requireUnreachableRefusal checks that err refuses work as unreachable: it matches ErrHostUnreachable, and its text
// contains want, which names the host and when it was last heard.
func requireUnreachableRefusal(t *testing.T, err error, want string) {
	t.Helper()
	if !errors.Is(err, ErrHostUnreachable) {
		t.Fatalf("refusal = %v, want an error matching ErrHostUnreachable", err)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("refusal %q does not name the host and when it was last heard, %q", err, want)
	}
}

// TestReachFromReportsPlacementAcceptsHeard59sRefuses61s places work on a host whose last report is 59 s old, and then on
// one whose last report is 61 s old. The first is placed; the second is refused as unreachable, naming when it was heard.
func TestReachFromReportsPlacementAcceptsHeard59sRefuses61s(t *testing.T) {
	t.Parallel()
	fleet := fleettest.Start(t, reachTestRemote)
	placement := NewPlacement(PlacementConfig{
		Controller: reachTestController,
		Hosts:      map[string]Reacher{reachTestRemote: fleet.Holders[reachTestRemote]},
	})
	heard := fleet.Holders[reachTestRemote].Heard()

	fleet.AdvanceClock(59 * time.Second)
	got, err := placement.Place(reachTestRemote)
	if err != nil {
		t.Fatalf("Place of host %s heard 59 s ago: %v", reachTestRemote, err)
	}
	if got != reachTestRemote {
		t.Fatalf("Place of host %s heard 59 s ago = %q, want %q", reachTestRemote, got, reachTestRemote)
	}

	fleet.AdvanceClock(2 * time.Second)
	_, err = placement.Place(reachTestRemote)
	if !errors.Is(err, ErrUnreachableHost) {
		t.Fatalf("Place of host %s heard 61 s ago = %v, want an error matching ErrUnreachableHost",
			reachTestRemote, err)
	}
	want := (&fleetctl.UnavailableError{Host: reachTestRemote, Heard: heard}).Error()
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("Place error %q does not name the host and when it was last heard, %q", err, want)
	}
}

// TestReachFromReportsNeverHeardHostIsRefusedAsNeverHeard places work on a host that the controller has never heard from.
// It is refused as unreachable, and its text says the host was never heard.
func TestReachFromReportsNeverHeardHostIsRefusedAsNeverHeard(t *testing.T) {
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
	_, err := placement.Place(reachTestRemote)
	if !errors.Is(err, ErrUnreachableHost) {
		t.Fatalf("Place of a host never heard = %v, want an error matching ErrUnreachableHost", err)
	}
	want := (&fleetctl.UnavailableError{Host: reachTestRemote}).Error()
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("Place error %q does not say the host was never heard, %q", err, want)
	}
}

// TestReachFromReportsStartSayResumeAcceptHeard59sRefuse61s starts, stops and resumes sessions on a host whose last report
// is 59 s old, which accepts each. Once the host is 61 s since its last report, a Start on it and a Say that resumes a
// session on it are refused, each naming when the host was heard.
func TestReachFromReportsStartSayResumeAcceptHeard59sRefuse61s(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	fleet := startNodeFleet(t, sh)
	s, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	m := NewManager(Config{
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
	heard := fleet.Holders[reachTestRemote].Heard()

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
	want := (&fleetctl.UnavailableError{Host: reachTestRemote, Heard: heard}).Error()
	const refused = "fedcba9876543210fedcba9876543210"
	_, err = m.Start(ctx, StartRequest{ID: refused, Dir: t.TempDir(), Prompt: nodePrompt, Host: reachTestRemote})
	requireUnreachableRefusal(t, err, want)
	err = m.Say(ctx, SayRequest{ID: id, Text: "again"})
	requireUnreachableRefusal(t, err, want)
}

// TestReachFromReportsFirstReportAfterSilenceIsReturn holds a session on a host that goes silent during its turn, and
// resumes it only once the host's first report after the silence arrives: that report is the host's return.
func TestReachFromReportsFirstReportAfterSilenceIsReturn(t *testing.T) {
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
	m := NewManager(Config{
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

	// The host goes silent: its last report is 61 s old, and its agent stops. The session's holder link ends with the host,
	// so the session is interrupted by the host's absence, held pending on it, and its owner is told.
	fleet.AdvanceClock(fleetctl.OfflineAfter + time.Second)
	fleet.StopAgent(t, reachTestRemote)
	waitNotice(t, sink, hostAbsenceReason(reachTestRemote))
	if n := resumePromptsOf(t, s, id); n != 0 {
		t.Fatalf("the held session was resumed while its host was silent: %d resume prompts", n)
	}

	// The host's first report after the silence is its return: the held session is resumed, and its owner is told so.
	fleet.RestartAgent(t, reachTestRemote)
	waitNotice(t, sink, resumedBodyOf(hostAbsenceReason(reachTestRemote)))
	if n := resumePromptsOf(t, s, id); n != 1 {
		t.Fatalf("resume prompts after the host's return = %d, want 1", n)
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
