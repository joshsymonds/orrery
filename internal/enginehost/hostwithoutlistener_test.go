package enginehost

import (
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// hwlHost is the fleet host that holds no listener in these tests, and hwlController is the controller's own name.
const (
	hwlHost       = "b"
	hwlController = "a"
)

// hwlRig is a controller that runs its sessions on hwlHost, a fleet host with no listener. The controller's claude does
// not exist, so no session can run on the controller: each one runs on the host, through the host's relay.
type hwlRig struct {
	fleet *fleettest.Fleet
	m     *Manager
	store *store.Store
	path  string
	// stateA is the controller's state directory. The host's is fleet.StateDirs[hwlHost].
	stateA string
}

// newHWLRig starts the fleet of hwlHost, and returns the rig over a new store with a manager on it.
func newHWLRig(t *testing.T) hwlRig {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	fleet := startNodeFleet(t, sh)
	claude := filepath.Join(t.TempDir(), "no-claude")
	if _, err := os.Stat(claude); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the controller's claude %s exists or cannot be checked: %v, want it absent", claude, err)
	}
	s, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	stateA := holderRoot(t)
	m := newHostedManager(t, Config{
		Shell:    sh,
		Claude:   claude,
		Environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		StateDir: stateA,
		HostName: hwlController,
		Hosts:    map[string]holderhost.Host{hwlHost: fleet.Holders[hwlHost]},
		Writer:   writer,
		Now:      fixedClock,
		Notifier: &fakeSink{},
		Store:    s,
	})
	t.Cleanup(m.Close)
	return hwlRig{fleet: fleet, m: m, store: s, path: path, stateA: stateA}
}

// hwlDialed checks that no connection reaches hwlHost: the listener at the host's advertised address has counted none. It is
// run at the start and the end of each subtest, and it logs the count that it read, and how many round trips the controller
// has made to the host's inbox so far.
func (r hwlRig) hwlDialed(t *testing.T) {
	t.Helper()
	inbound := r.fleet.InboundConns(t, hwlHost)
	if inbound != 0 {
		t.Fatalf("%d connections reached host %s at its advertised address %s, want none",
			inbound, hwlHost, r.fleet.AdvertisedAddress(t, hwlHost))
	}
	t.Logf("inbound connections to host %s at %s: %d; round trips through its inbox: %d",
		hwlHost, r.fleet.AdvertisedAddress(t, hwlHost), inbound, r.fleet.RoundTrips(t, hwlHost))
}

// hwlRoundTrips fails the test unless the controller's calls to the host's inbox have grown since before: a step that the
// host carried out took at least one round trip through its relay, as a write to a session's follow does.
func (r hwlRig) hwlRoundTrips(t *testing.T, before int, what string) {
	t.Helper()
	if after := r.fleet.RoundTrips(t, hwlHost); after <= before {
		t.Fatalf(
			"%s took no round trip to host %s: its inbox saw %d calls before and %d after",
			what,
			hwlHost,
			before,
			after,
		)
	}
}

// hwlStep starts a step session on hwlHost through the manager, with prompt, in a new directory under the host's root. The
// step's agent is defined inline, so no agent file is read, and its reply is stored as the session's blocks. It returns the
// step's id and its directory.
func (r hwlRig) hwlStep(t *testing.T, prompt string) (string, string) {
	t.Helper()
	id, err := newSessionID()
	if err != nil {
		t.Fatalf("new step id: %v", err)
	}
	dir := filepath.Join(r.fleet.Roots[hwlHost], id)
	if err := r.hwlHostExec().MkdirAll(t.Context(), dir, 0o750); err != nil {
		t.Fatalf("make the step directory on %s: %v", hwlHost, err)
	}
	if err := r.m.StartStep(t.Context(), StepSession{
		ID: id, Dir: dir, Prompt: prompt, Agent: inlineAgentName, Agents: inlineAgentsJSON, Schema: stepSchema,
		Host: hwlHost, Observer: &stepObserver{},
		Ops: []store.EngineOp{store.StepAdd{ID: id, Agent: inlineAgentName, Prompt: prompt, Schema: stepSchema}},
	}); err != nil {
		t.Fatalf("StartStep on %s with prompt %q: %v", hwlHost, prompt, err)
	}
	return id, dir
}

// hwlHolder returns the holder directory of session id on hwlHost.
func (r hwlRig) hwlHolder(t *testing.T, id string) string {
	t.Helper()
	return holderDir(t, r.fleet.StateDirs[hwlHost], id)
}

// hwlHostExec returns the host's git, file and process operations.
func (r hwlRig) hwlHostExec() hostexec.Host {
	return r.fleet.Holders[hwlHost].Exec()
}

// TestHostWithoutListener runs a step session end to end on a fleet host that holds no listener. Nothing dials the host: it
// only reports, and takes its work, through its relay. The host's advertised address is held by a listener that counts each
// dial and closes it unserved, so a dial that reaches the host fails the subtest. Each subtest covers one part of a session's
// life on the host.
func TestHostWithoutListener(t *testing.T) {
	t.Parallel()
	t.Run("listener probe", func(t *testing.T) {
		t.Parallel()
		hwlListener(t)
	})
	t.Run("placement", func(t *testing.T) {
		t.Parallel()
		hwlPlacement(t)
	})
	t.Run("launch", func(t *testing.T) {
		t.Parallel()
		hwlLaunch(t)
	})
	t.Run("say", func(t *testing.T) {
		t.Parallel()
		hwlSay(t)
	})
	t.Run("interrupt", func(t *testing.T) {
		t.Parallel()
		hwlInterrupt(t)
	})
	t.Run("stop", func(t *testing.T) {
		t.Parallel()
		hwlStop(t)
	})
	t.Run("clear", func(t *testing.T) {
		t.Parallel()
		hwlClear(t)
	})
	t.Run("holder follow", func(t *testing.T) {
		t.Parallel()
		hwlHolderFollow(t)
	})
	t.Run("git and file reads", func(t *testing.T) {
		t.Parallel()
		hwlGitAndFiles(t)
	})
}

// hwlListener shows that the count of hwlDialed is live. It dials the host's advertised address once, and sees the connection
// closed with no byte served. The count goes up by exactly one, so the zero counts that every other subtest checks are not
// the trivial result of a listener that counts nothing.
func hwlListener(t *testing.T) {
	t.Helper()
	rig := newHWLRig(t)
	rig.hwlDialed(t)
	addr := rig.fleet.AdvertisedAddress(t, hwlHost)
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial the advertised address %s of host %s: %v", addr, hwlHost, err)
	}
	buf := make([]byte, 1)
	n, readErr := conn.Read(buf)
	if closeErr := conn.Close(); closeErr != nil {
		t.Fatalf("close the dial to host %s: %v", hwlHost, closeErr)
	}
	if n != 0 || !errors.Is(readErr, io.EOF) {
		t.Fatalf(
			"read from the dial to host %s = %d bytes, %v; want no byte and io.EOF from a connection closed unserved",
			hwlHost,
			n,
			readErr,
		)
	}
	inbound := rig.fleet.InboundConns(t, hwlHost)
	if inbound != 1 {
		t.Fatalf("connections counted at host %s after one dial = %d, want 1", hwlHost, inbound)
	}
	t.Logf("one dial to host %s at %s: closed unserved, with %d byte read; connections counted: %d",
		hwlHost, addr, n, inbound)
}

// hwlPlacement places work on hwlHost while it reads reachable, and places it once it reads unreachable too: work for an
// unheard host waits in its inbox, so the placement does not refuse it.
func hwlPlacement(t *testing.T) {
	t.Helper()
	rig := newHWLRig(t)
	rig.hwlDialed(t)
	placement := NewPlacement(PlacementConfig{
		Controller: hwlController,
		Hosts:      map[string]Reacher{hwlHost: rig.fleet.Holders[hwlHost]},
	})
	got, err := placement.Place(hwlHost)
	if err != nil || got != hwlHost {
		t.Fatalf("Place of reachable host %s = %q, %v; want %q", hwlHost, got, err, hwlHost)
	}
	rig.fleet.StopAgent(t, hwlHost)
	rig.fleet.WaitReach(t, hwlHost, false)
	if got, err = placement.Place(hwlHost); err != nil || got != hwlHost {
		t.Fatalf("Place of unreachable host %s = %q, %v; want %q placed, as its work waits for it",
			hwlHost, got, err, hwlHost)
	}
	rig.hwlDialed(t)
}

// hwlLaunch starts a session on hwlHost: its holder lives under the host's state directory, its first reply is stored, and
// its child runs under the host's environment, while the controller's state directory holds no holder.
func hwlLaunch(t *testing.T) {
	t.Helper()
	rig := newHWLRig(t)
	rig.hwlDialed(t)
	before := rig.fleet.RoundTrips(t, hwlHost)
	id, dir := rig.hwlStep(t, nodePrompt)
	rig.hwlRoundTrips(t, before, "the launch")
	if _, err := os.Stat(rig.hwlHolder(t, id)); err != nil {
		t.Fatalf("holder of %s under host %s's state directory: %v", id, hwlHost, err)
	}
	if _, err := os.Stat(holderDir(t, rig.stateA, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("holder of %s under the controller's state directory: stat = %v, want none", id, err)
	}
	waitHistory(t, engineOf(rig.m), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	stdin, err := os.ReadFile(filepath.Join(dir, "fakeclaude.stdin"))
	if err != nil {
		t.Fatalf("prompts the child on %s read: %v", hwlHost, err)
	}
	if !strings.Contains(string(stdin), nodePrompt) {
		t.Fatalf("prompts the child on %s read = %q, want the prompt %q", hwlHost, stdin, nodePrompt)
	}
	requireEnviron(t, fakePID(t, dir), nodeEnvB)
	if host := historyOf(t, rig.path, id).Host; host != hwlHost {
		t.Fatalf("row host = %q, want %s", host, hwlHost)
	}
	rig.hwlDialed(t)
}

// hwlSay sends a prompt to a live step on hwlHost with Continue, the step's say, and the step replies to it. The prompt is a
// write to the step's follow, which the host's inbox carries, so it takes a round trip through the host's relay.
func hwlSay(t *testing.T) {
	t.Helper()
	rig := newHWLRig(t)
	id, dir := rig.hwlStep(t, "hi")
	waitHistory(t, engineOf(rig.m), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	before := rig.fleet.RoundTrips(t, hwlHost)
	if err := rig.m.Continue(t.Context(), id, StepPrompt{Text: "again"}); err != nil {
		t.Fatalf("Continue of the live step on %s: %v", hwlHost, err)
	}
	rig.hwlRoundTrips(t, before, "the say")
	waitHistory(t, engineOf(rig.m), rig.path, id, "the second reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 2")
	})
	stdin, err := os.ReadFile(filepath.Join(dir, "fakeclaude.stdin"))
	if err != nil {
		t.Fatalf("read the prompts the child on %s read: %v", hwlHost, err)
	}
	if !strings.Contains(string(stdin), "again") {
		t.Fatalf("prompts the child on %s read = %q, want the message %q", hwlHost, stdin, "again")
	}
	rig.hwlDialed(t)
}

// hwlInterrupt interrupts a turn that is running on hwlHost. The interrupt is a write to the step's follow, which the host's
// inbox carries, the turn ends with an error, and the session stays alive on the host.
func hwlInterrupt(t *testing.T) {
	t.Helper()
	rig := newHWLRig(t)
	id, dir := rig.hwlStep(t, "HANG")
	waitHistory(t, engineOf(rig.m), rig.path, id, "the hanging reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake hanging 1")
	})
	pid := fakePID(t, dir)
	before := rig.fleet.RoundTrips(t, hwlHost)
	if err := rig.m.Interrupt(t.Context(), id); err != nil {
		t.Fatalf("Interrupt of the turn on %s: %v", hwlHost, err)
	}
	rig.hwlRoundTrips(t, before, "the interrupt")
	waitHistory(t, engineOf(rig.m), rig.path, id, "the turn ended with an error", func(h store.EngineHistory) bool {
		return turnEndsWithError(t, h)
	})
	requireProcessRunning(t, pid)
	rig.hwlDialed(t)
}

// hwlStop stops a session on hwlHost: its child ends, and its holder directory is cleared from the host.
func hwlStop(t *testing.T) {
	t.Helper()
	rig := newHWLRig(t)
	id, dir := rig.hwlStep(t, "hi")
	waitHistory(t, engineOf(rig.m), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	pid := fakePID(t, dir)
	before := rig.fleet.RoundTrips(t, hwlHost)
	if err := rig.m.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop of the session on %s: %v", hwlHost, err)
	}
	rig.hwlRoundTrips(t, before, "the stop")
	requireGone(t, pid)
	requireDirGone(t, rig.hwlHolder(t, id))
	rig.hwlDialed(t)
}

// hwlClear stops a holder on hwlHost, which leaves its directory in place, and then clears the directory from the host.
func hwlClear(t *testing.T) {
	t.Helper()
	rig := newHWLRig(t)
	id, dir := rig.hwlStep(t, "hi")
	waitHistory(t, engineOf(rig.m), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	pid := fakePID(t, dir)
	host := rig.fleet.Holders[hwlHost]
	if err := host.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop of holder %s on %s: %v", id, hwlHost, err)
	}
	requireGone(t, pid)
	if _, err := os.Stat(rig.hwlHolder(t, id)); err != nil {
		t.Fatalf("holder directory of %s after its Stop: %v, want it left in place", id, err)
	}
	if err := host.Clear(t.Context(), id); err != nil {
		t.Fatalf("Clear of holder %s on %s: %v", id, hwlHost, err)
	}
	requireDirGone(t, rig.hwlHolder(t, id))
	rig.hwlDialed(t)
}

// hwlHolderFollow drops the Take stream of hwlHost while a live session runs there. The host's inbox hands the session's follow to
// the host again over the new Take, so the session carries on through its follow, and a message reaches it. Then the holder ends,
// and its exit reaches the controller through the follow, which drops the session from the live set.
func hwlHolderFollow(t *testing.T) {
	t.Helper()
	rig := newHWLRig(t)
	id, dir := rig.hwlStep(t, "hi")
	waitHistory(t, engineOf(rig.m), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	pid := fakePID(t, dir)
	followed := rig.fleet.Deliveries(t, hwlHost, "follow")
	rig.fleet.DropTake(t, hwlHost)
	rig.fleet.AwaitDeliveries(t, hwlHost, "follow", followed+1)
	requireProcessRunning(t, pid)
	if err := rig.m.Continue(t.Context(), id, StepPrompt{Text: "again"}); err != nil {
		t.Fatalf("Continue through the follow after the drop on %s: %v", hwlHost, err)
	}
	waitHistory(t, engineOf(rig.m), rig.path, id, "the second reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 2")
	})
	if err := rig.fleet.Holders[hwlHost].Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop of the holder on %s: %v", hwlHost, err)
	}
	waitUntil(t, engineOf(rig.m), "the session's end reaches the controller through its follow", func() bool {
		return !slices.Contains(rig.m.Live(), id)
	})
	rig.hwlDialed(t)
}

// hwlGitAndFiles runs git and reads and writes files on hwlHost, under the host's root.
func hwlGitAndFiles(t *testing.T) {
	t.Helper()
	rig := newHWLRig(t)
	host := rig.hwlHostExec()
	repo := filepath.Join(rig.fleet.Roots[hwlHost], "repo")
	before := rig.fleet.RoundTrips(t, hwlHost)
	if err := host.MkdirAll(t.Context(), repo, 0o750); err != nil {
		t.Fatalf("make the repository on %s: %v", hwlHost, err)
	}
	if _, err := host.Git(
		t.Context(),
		hostexec.GitCall{Dir: repo, Args: []string{"init", "-q", "-b", "main"}},
	); err != nil {
		t.Fatalf("git init on %s: %v", hwlHost, err)
	}
	out, err := host.Git(t.Context(), hostexec.GitCall{Dir: repo, Args: []string{"rev-parse", "--is-inside-work-tree"}})
	if err != nil || strings.TrimSpace(string(out)) != "true" {
		t.Fatalf("git rev-parse on %s = %q, %v; want true", hwlHost, out, err)
	}
	note := filepath.Join(repo, "note")
	const want = "held on " + hwlHost
	if err := host.WriteFile(t.Context(), note, []byte(want), 0o600); err != nil {
		t.Fatalf("write a file on %s: %v", hwlHost, err)
	}
	data, err := host.ReadFile(t.Context(), note)
	if err != nil || string(data) != want {
		t.Fatalf("read the file on %s = %q, %v; want %q", hwlHost, data, err, want)
	}
	rig.hwlRoundTrips(t, before, "the git and file reads")
	rig.hwlDialed(t)
}

// hwlStartHolder starts a session on hwlHost that stays alive, and returns its id.
func (r hwlRig) hwlStartHolder(t *testing.T) string {
	t.Helper()
	id, dir := r.hwlStep(t, "hi")
	waitHistory(t, engineOf(r.m), r.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	fakePID(t, dir)
	return id
}
