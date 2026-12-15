package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleethost"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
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
	t.Run("gate run", func(t *testing.T) {
		t.Parallel()
		hwlGateRun(t)
	})
	t.Run("grants process and holder checks", func(t *testing.T) {
		t.Parallel()
		hwlGrants(t)
	})
	t.Run("exit records and kill leftovers", func(t *testing.T) {
		t.Parallel()
		hwlExitRecords(t)
	})
	t.Run("step check kept output", func(t *testing.T) {
		t.Parallel()
		hwlStepCheckOutput(t)
	})
	t.Run("holder with no exit record", func(t *testing.T) {
		t.Parallel()
		hwlNoExitRecord(t)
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

// hwlGateRun runs a gate on hwlHost under a granted pool. The gate's child runs on the host, and the gate returns its exit
// status with the output the child printed.
func hwlGateRun(t *testing.T) {
	t.Helper()
	rig := newHWLRig(t)
	dir := filepath.Join(rig.fleet.Roots[hwlHost], "gate")
	if err := rig.hwlHostExec().MkdirAll(t.Context(), dir, 0o750); err != nil {
		t.Fatalf("make the gate directory on %s: %v", hwlHost, err)
	}
	before := rig.fleet.RoundTrips(t, hwlHost)
	result, err := runGrantedGate(t.Context(), &fakeGatePools{}, gateGrantRequest(), gateRun{
		Host:     rig.hwlHostExec(),
		Argv:     []string{"/bin/sh", "-c", "echo gate-ran; exit 3"},
		Dir:      dir,
		Limit:    time.Minute,
		Name:     "hwl-gate",
		StateDir: rig.fleet.StateDirs[hwlHost],
		Environ:  gateEnv(),
	})
	if err != nil {
		t.Fatalf("runGrantedGate on %s: %v", hwlHost, err)
	}
	if result.Exit != 3 {
		t.Fatalf("gate on %s exit = %d, want 3", hwlHost, result.Exit)
	}
	if !strings.Contains(result.Stdout, "gate-ran") {
		t.Fatalf("gate on %s stdout = %q, want the line the child printed", hwlHost, result.Stdout)
	}
	rig.hwlRoundTrips(t, before, "the gate run")
	rig.hwlDialed(t)
}

// hwlProcesses is the HostProcesses of hwlHost in the grants subtest. It answers as the fleet host does, and it records each
// ask, so the test sees which host the broker asked.
type hwlProcesses struct {
	host *fleethost.Host
	mu   sync.Mutex
	asks []string
}

// ProcessAlive asks the host whether the process with pid lives under start, and records the ask.
func (p *hwlProcesses) ProcessAlive(ctx context.Context, pid int, start int64) (bool, error) {
	p.record(fmt.Sprintf("process %d", pid))
	alive, err := p.host.ProcessAlive(ctx, pid, start)
	if err != nil {
		return false, fmt.Errorf("ask host %s whether process %d lives: %w", hwlHost, pid, err)
	}
	return alive, nil
}

// HolderAlive asks the host whether the holder directory dir lives, and records the ask.
func (p *hwlProcesses) HolderAlive(ctx context.Context, dir string) (bool, error) {
	p.record("holder " + dir)
	alive, err := p.host.HolderAlive(ctx, dir)
	if err != nil {
		return false, fmt.Errorf("ask host %s whether holder %s lives: %w", hwlHost, dir, err)
	}
	return alive, nil
}

// record notes one ask of the host.
func (p *hwlProcesses) record(ask string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asks = append(p.asks, ask)
}

// askedAbout reports whether the host was asked about ask.
func (p *hwlProcesses) askedAbout(ask string) bool {
	return slices.Contains(p.snapshot(), ask)
}

// snapshot returns a copy of each ask, in order.
func (p *hwlProcesses) snapshot() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asks)
}

// hwlStartedSleep starts a sleep that runs until the test ends, and returns its pid.
func hwlStartedSleep(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start a client process: %v", err)
	}
	pid := cmd.Process.Pid
	waited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waited)
	}()
	t.Cleanup(func() {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		<-waited
	})
	return pid
}

// hwlEndedPID returns the pid of a process that has already exited.
func hwlEndedPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("run a process that ends: %v", err)
	}
	return cmd.Process.Pid
}

// hwlGateMembers are the members of the pool of hwlHost in the grants subtest, one for each grant it stores.
func hwlGateMembers() []string {
	return []string{"gate-1", "gate-2", "gate-3"}
}

// hwlGatePool returns the pool of hwlHost whose members the grants of the grants subtest hold. Its commands exit 0 at
// once, so a member that a grant frees is awake for the next request.
func hwlGatePool(t *testing.T) pools.Pool {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	sh, err = filepath.Abs(sh)
	if err != nil {
		t.Fatalf("absolute path of sh: %v", err)
	}
	argv := []string{sh, "-c", "exit 0"}
	return pools.Pool{
		Name: "gate", Host: hwlHost, Cap: len(hwlGateMembers()), Members: hwlGateMembers(),
		Status: argv, StatusLimit: time.Minute, Wake: argv, WakeLimit: time.Minute,
		Admit: argv, AdmitLimit: time.Minute,
	}
}

// hwlStoredPool is a pool definition as a grant row records it, under the JSON names a broker's restore reads back.
type hwlStoredPool struct {
	Name        string        `json:"name"`
	Host        string        `json:"host"`
	Cap         int           `json:"cap"`
	Members     []string      `json:"members"`
	Wake        []string      `json:"wake"`
	WakeLimit   time.Duration `json:"wakeLimit"`
	Status      []string      `json:"status"`
	StatusLimit time.Duration `json:"statusLimit"`
	Admit       []string      `json:"admit"`
	AdmitLimit  time.Duration `json:"admitLimit"`
}

// hwlStoredPools returns the pools column of a grant row that names gate, so the broker that restores the row has gate
// in use as a later request for it defines it.
func hwlStoredPools(t *testing.T, gate pools.Pool) string {
	t.Helper()
	encoded, err := json.Marshal([]hwlStoredPool{{
		Name: gate.Name, Host: gate.Host, Cap: gate.Cap, Members: gate.Members,
		Wake: gate.Wake, WakeLimit: gate.WakeLimit, Status: gate.Status, StatusLimit: gate.StatusLimit,
		Admit: gate.Admit, AdmitLimit: gate.AdmitLimit,
	}})
	if err != nil {
		t.Fatalf("encode the pools of a grant row: %v", err)
	}
	return string(encoded)
}

// hwlGrantRow stores a grant of hwlHost that the broker restores, held by member of the pool stored names, with its
// client and holder. Its client runs on hwlHost too, so the broker asks the host about it.
func hwlGrantRow(id string, client int, holderDir, member, stored string) store.GrantRow {
	return store.GrantRow{
		ID:          id,
		Project:     "hwl",
		Holder:      holderDir,
		Host:        hwlHost,
		ClientHost:  hwlHost,
		ClientPID:   client,
		ClientStart: 0,
		Pools:       stored,
		Members:     []store.GrantMember{{Host: hwlHost, Pool: "gate", Member: member}},
		Granted:     fixedClock(),
	}
}

// hwlStoredGrants returns the ids of the grants the store holds.
func hwlStoredGrants(t *testing.T, st *store.Store) []string {
	t.Helper()
	rows, err := st.Grants(t.Context())
	if err != nil {
		t.Fatalf("read the stored grants: %v", err)
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

// hwlClock is the AfterFunc of the broker in hwlGrants. Each wait a watch arms is queued for the test, which fires it to
// let the watch's poll run.
type hwlClock struct {
	waits chan func()
}

// after queues f as a wait for the test to fire. Its stop reports that the wait was ended, as a timer's does when it stops
// before it fires.
func (c hwlClock) after(_ time.Duration, f func()) func() bool {
	c.waits <- f
	return func() bool { return true }
}

// hwlGrants checks the grants a broker restores from its store, by their client and holder on hwlHost. Restore keeps each
// one and asks the host nothing: a host answers only through what the controller serves once it has started. Each grant's
// watches then ask the host about its client and its holder when their polls fire. The grant whose client and holder are
// gone ends in the store, which frees its member for the request that waits for it; the one whose client lives and the one
// whose holder lives are kept.
func hwlGrants(t *testing.T) {
	t.Helper()
	rig := newHWLRig(t)
	procs := &hwlProcesses{host: rig.fleet.Holders[hwlHost]}
	live := hwlStartedSleep(t)
	dead := hwlEndedPID(t)
	heldDir := rig.hwlHolder(t, rig.hwlStartHolder(t))
	emptyDir := filepath.Join(rig.fleet.StateDirs[hwlHost], "no-holder")
	if err := os.MkdirAll(emptyDir, 0o700); err != nil {
		t.Fatalf("make a directory with no holder: %v", err)
	}
	ctx := t.Context()
	gate := hwlGatePool(t)
	stored := hwlStoredPools(t, gate)
	for _, row := range []store.GrantRow{
		hwlGrantRow("kept", live, emptyDir, "gate-1", stored),
		hwlGrantRow("held", dead, heldDir, "gate-2", stored),
		hwlGrantRow("ended", dead, emptyDir, "gate-3", stored),
	} {
		if err := rig.store.AddGrant(ctx, row); err != nil {
			t.Fatalf("store grant %s: %v", row.ID, err)
		}
	}
	clock := hwlClock{waits: make(chan func(), 16)}
	broker := grants.NewBroker(grants.Config{
		Host:      hwlController,
		Hosts:     map[string]grants.HostProcesses{hwlHost: procs},
		Store:     rig.store,
		Environ:   []string{"PATH=" + os.Getenv("PATH")},
		Now:       fixedClock,
		AfterFunc: clock.after,
	})
	t.Cleanup(broker.Close)
	restoreBefore := rig.fleet.RoundTrips(t, hwlHost)
	restore := fleettest.NewCaller()
	if err := broker.Restore(fleettest.WithCaller(ctx, restore)); err != nil {
		t.Fatalf("Restore of the stored grants: %v", err)
	}
	if trips := restore.Count(hwlHost); trips != 0 {
		t.Fatalf("Restore made %d round trips to host %s, want none", trips, hwlHost)
	}
	if asks := procs.snapshot(); len(asks) != 0 {
		t.Fatalf("Restore asked %s %v, want no ask: the host answers only once the controller serves", hwlHost, asks)
	}
	if kept, want := hwlStoredGrants(t, rig.store), []string{"ended", "held", "kept"}; !sameSet(kept, want) {
		t.Fatalf("grants after Restore = %v, want %v: each kept until its host answers", kept, want)
	}

	// Each grant has a poll for its client and one for its holder, all on hwlHost, so six waits are armed. Firing them
	// lets each watch ask the host.
	fires := make([]func(), 0, 6)
	for range 6 {
		fires = append(fires, <-clock.waits)
	}
	for _, fire := range fires {
		fire()
	}
	waittest.Until(t, nil, "the watch ends the grant whose client and holder are gone", func() bool {
		return !slices.Contains(hwlStoredGrants(t, rig.store), "ended")
	})
	if want := []string{"held", "kept"}; !sameSet(hwlStoredGrants(t, rig.store), want) {
		t.Fatalf(
			"grants after the watches = %v, want %v: the one whose client lives and the one whose holder lives",
			hwlStoredGrants(t, rig.store),
			want,
		)
	}
	waittest.Until(t, nil, "the watches ask the host about each client and holder", func() bool {
		return procs.askedAbout(fmt.Sprintf("process %d", live)) &&
			procs.askedAbout(fmt.Sprintf("process %d", dead)) &&
			procs.askedAbout("holder "+heldDir) &&
			procs.askedAbout("holder "+emptyDir)
	})
	rig.hwlRoundTrips(t, restoreBefore, "the watches' client and holder checks")

	// The grant that neither its client nor its holder keeps alive has ended, so its member goes to the next request.
	probeCtx, cancelProbe := context.WithCancel(ctx)
	defer cancelProbe()
	granted := make(chan *grants.Grant, 1)
	returned := make(chan error, 1)
	go func() {
		returned <- broker.Acquire(probeCtx, grants.Request{
			Project: "probe", Pools: []pools.Pool{gate}, Needs: []grants.Need{{Pool: gate.Name, Count: 1}},
			ClientPID: os.Getpid(), Host: hwlHost,
		}, func(event grants.Event) error {
			if event.Grant != nil {
				granted <- event.Grant
			}
			return nil
		})
	}()
	select {
	case grant := <-granted:
		if want := []grants.Member{
			{Host: hwlHost, Pool: gate.Name, Name: "gate-3"},
		}; !slices.Equal(
			grant.Members,
			want,
		) {
			t.Fatalf("request granted %+v, want %+v, the member of the grant that ended", grant.Members, want)
		}
	case err := <-returned:
		t.Fatalf("request for the ended grant's member returned %v before its grant", err)
	}
	kept := hwlStoredGrants(t, rig.store)
	if slices.Contains(kept, "ended") || !slices.Contains(kept, "kept") || !slices.Contains(kept, "held") {
		t.Fatalf(
			"grants once %s answered = %v, want the one whose client lives and the one whose holder lives, without "+
				"the one neither keeps alive",
			hwlHost, kept,
		)
	}
	cancelProbe()
	if err := <-returned; !errors.Is(err, context.Canceled) {
		t.Fatalf("request for the ended grant's member returned %v, want context.Canceled after its grant", err)
	}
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

// sameSet reports whether got and want hold the same strings, each once.
func sameSet(got, want []string) bool {
	got, want = slices.Clone(got), slices.Clone(want)
	slices.Sort(got)
	slices.Sort(want)
	return slices.Equal(got, want)
}

// hwlExitRecords runs a gate on hwlHost whose child leaves a background process in its group and exits. The holder keeps the
// exit record until it is cleared, and the gate kills the leftover process.
func hwlExitRecords(t *testing.T) {
	t.Helper()
	rig := newHWLRig(t)
	host := rig.hwlHostExec()
	dir := filepath.Join(rig.fleet.Roots[hwlHost], "leftovers")
	if err := host.MkdirAll(t.Context(), dir, 0o750); err != nil {
		t.Fatalf("make the leftover directory on %s: %v", hwlHost, err)
	}
	member := filepath.Join(dir, "member")
	holderDir, err := holder.SessionDir(filepath.Join(rig.fleet.StateDirs[hwlHost], gateHoldersName), "hwl-leftovers")
	if err != nil {
		t.Fatalf("holder dir: %v", err)
	}
	// The child waits until its holder records it, so the leftover is known to the kill, then it exits.
	result, err := runGrantedGate(t.Context(), &fakeGatePools{}, gateGrantRequest(), gateRun{
		Host: host,
		Argv: []string{"/bin/sh", "-c",
			`sleep 30 >/dev/null 2>&1 & echo "$!" > "$MEMBER"; ` +
				`while [ ! -e "$RECORD" ]; do sleep 0.05; done; exit 0`},
		Dir:      dir,
		Limit:    time.Minute,
		Name:     "hwl-leftovers",
		StateDir: rig.fleet.StateDirs[hwlHost],
		Environ:  gateEnv("MEMBER="+member, "RECORD="+filepath.Join(holderDir, holder.PidsName)),
	})
	if err != nil {
		t.Fatalf("runGrantedGate on %s: %v", hwlHost, err)
	}
	if result.Exit != 0 {
		t.Fatalf("gate on %s exit = %d, want 0", hwlHost, result.Exit)
	}
	exit, found := host.ExitRecord(holderDir)
	if !found || exit.Code != 0 {
		t.Fatalf("exit record of the gate on %s = %+v found %t, want exit 0 kept", hwlHost, exit, found)
	}
	pid, err := strconv.Atoi(gateWaitFile(t, member, gateReturned()))
	if err != nil {
		t.Fatalf("leftover pid in %s: %v", member, err)
	}
	gateWaitGone(t, pid)
	if err := host.Clear(t.Context(), holderDir); err != nil {
		t.Fatalf("Clear of the gate holder on %s: %v", hwlHost, err)
	}
	requireDirGone(t, holderDir)
	rig.hwlDialed(t)
}

// hwlStepCheckOutput keeps the output of a failed step check on hwlHost, as the step's loop keeps it, and reads it back from the
// host through the step check read.
func hwlStepCheckOutput(t *testing.T) {
	t.Helper()
	rig := newHWLRig(t)
	host := rig.hwlHostExec()
	stateDir := rig.fleet.StateDirs[hwlHost]
	run := &stepRun{stepRunConfig: stepRunConfig{id: "hwl-step", host: host, stateDir: stateDir}}
	kept, err := run.keepGateLog(t.Context(), 1, gateResult{
		Stdout: "first line\nsecond line\n", Stderr: "failed here\n",
	})
	if err != nil {
		t.Fatalf("keep the check's output on %s: %v", hwlHost, err)
	}
	logs, err := (&Steps{gateStateDir: stateDir}).KeptGateLogs()
	if err != nil {
		t.Fatalf("find the kept gate logs: %v", err)
	}
	row := store.StepRow{ID: "hwl-step", Checks: []store.StepCheck{
		{Round: 1, Name: "unit", OK: false, Detail: "exit status 1", Log: kept},
	}}
	req := &v1.ReadStepCheckRequest{Id: "hwl-step", Check: "unit", Round: 1, Lines: 10}
	before := rig.fleet.RoundTrips(t, hwlHost)
	got, err := readStepCheck(t.Context(), host, row, req, hwlKeptLogs{dir: logs})
	if err != nil {
		t.Fatalf("read the step check on %s: %v", hwlHost, err)
	}
	if !got.GetKept() {
		t.Fatalf("the check read on %s was not the kept log", hwlHost)
	}
	if want := "== stdout ==\nfirst line\nsecond line\n== stderr ==\nfailed here"; got.GetOutput() != want {
		t.Fatalf("check output = %q, want %q", got.GetOutput(), want)
	}
	rig.hwlRoundTrips(t, before, "the step check's read")
	rig.hwlDialed(t)
}

// hwlKeptLogs is the directory a step's kept gate logs are in, as keptGateLogs reads it.
type hwlKeptLogs struct {
	dir string
}

// KeptGateLogs returns the directory of the kept logs.
func (k hwlKeptLogs) KeptGateLogs() (string, error) {
	return k.dir, nil
}

// hwlNoExitRecord kills the holders of two sessions on hwlHost before either writes an exit record, so each ends with no
// exit record. The first race is a launched holder whose follow is paused between its live check and its dial, so the loss
// lands before the dial. The second is a managed session whose follow is established and whose child is streaming output, so
// the loss lands while the manager consumes it. The end of a launched holder reaches the controller as a holder.NoExitRecordError
// that names the host. The end of a session the manager runs reaches the engine the same way, and the session is recorded lost.
func hwlNoExitRecord(t *testing.T) {
	t.Helper()
	rig := newHWLRig(t)
	rig.noExitGate(t, false)

	// StartStep writes through the follow. Wait for the return path too,
	// so the holder dies while the manager is consuming the live stream.
	id, stepDir := rig.hwlStep(t, "STALL")
	holderDir := rig.hwlHolder(t, id)
	defer hwlCleanupOnFailure(t, holderDir)
	waitHistory(t, engineOf(rig.m), rig.path, id, "the stalled block's unfinished text",
		func(h store.EngineHistory) bool { return len(h.Unfinished) == 1 })
	pids := holderPids(t, holderDir)
	requireProcessRunning(t, pids.Holder)
	requireProcessRunning(t, pids.Child)
	if rig.fleet.FollowDeliveries(t, hwlHost, id) == 0 {
		t.Fatalf("no follow of %s was delivered to host %s before its output", id, hwlHost)
	}
	if stdinLinesWith(t, stepDir, "STALL") == 0 {
		t.Fatalf("the child of %s read no STALL before its output", id)
	}
	if got := fakePID(t, stepDir); got != pids.Child {
		t.Fatalf("the child of %s is pid %d, want the holder's child %d", id, got, pids.Child)
	}
	t.Logf("managed follow for %s delivered before loss on %s, child %d read STALL", id, hwlHost, pids.Child)
	t.Logf("session %s handoff: stalled output recorded, killing attached holder", id)
	hwlKillWithoutRecord(t, pids)
	const reason = "its holder ended with no exit record on " + hwlHost
	history := waitHistory(
		t,
		engineOf(rig.m),
		rig.path,
		id,
		"the session lost with no exit record",
		func(h store.EngineHistory) bool {
			return h.State == "lost" && h.Reason == reason
		},
	)
	t.Logf("managed state %s, reason %q", history.State, history.Reason)
	t.Logf("session %s lost: %s", id, reason)
	rig.hwlDialed(t)
}

// TestHostNoExitHandoff leaves the launched holder's follow waiting on a retry. The attach expires with its retry armed, and the
// holder's loss must settle the follow without another tick of the attach clock.
func TestHostNoExitHandoff(t *testing.T) {
	t.Parallel()
	rig := newHWLRig(t)
	rig.noExitGate(t, true)
	rig.hwlDialed(t)
}

// noExitGate launches a holder on hwlHost whose child reports its pid, and pauses its follow's attach after the live check and
// before the dial. Without awaitRetry the holder dies while the follow is paused, so the attach dials a holder with no exit
// record. With awaitRetry the holder is stopped, the attach expires and arms its retry, and the holder dies while that retry waits.
// Either way the holder's Wait ends with a holder.NoExitRecordError that names hwlHost.
func (r hwlRig) noExitGate(t *testing.T, awaitRetry bool) {
	t.Helper()
	resume := r.fleet.PauseNextAttach(t, hwlHost)
	host := r.hwlHostExec()
	stateDir := r.fleet.StateDirs[hwlHost]
	dir := filepath.Join(r.fleet.Roots[hwlHost], "orphan")
	if err := host.MkdirAll(t.Context(), dir, 0o750); err != nil {
		t.Fatalf("make the orphan directory on %s: %v", hwlHost, err)
	}
	const session = "hwl-orphan"
	held, err := host.Launch(t.Context(), hostexec.Launch{
		Session: session, StateDir: stateDir, Path: "/bin/sh", Dir: dir,
		Args: []string{"-c", "echo $$ > ready && exec sleep 60"},
	})
	if err != nil {
		t.Fatalf("Launch on %s: %v", hwlHost, err)
	}
	holderPath, err := holder.SessionDir(filepath.Join(stateDir, gateHoldersName), session)
	if err != nil {
		t.Fatalf("holder dir of %s: %v", session, err)
	}
	defer hwlCleanupOnFailure(t, holderPath)
	ended := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = held.Wait()
		close(ended)
	}()
	pids := holderPids(t, holderPath)
	r.fleet.AwaitAttachWaits(t, hwlHost, holder.AttachTimeout, 1, ended)
	if got := gateWaitFile(t, filepath.Join(dir, "ready"), ended); got != strconv.Itoa(pids.Child) {
		t.Fatalf("direct child reported pid %q, want %d", got, pids.Child)
	}
	t.Logf("direct gate follow paused before its dial on %s, child %d ready", hwlHost, pids.Child)
	if awaitRetry {
		if err := syscall.Kill(pids.Holder, syscall.SIGSTOP); err != nil {
			t.Fatalf("stop holder %d: %v", pids.Holder, err)
		}
		// The stopped holder cannot answer while the timeout cancels the dial or hello.
		r.fleet.AdvanceAttachClock(t, hwlHost, holder.AttachTimeout)
		resume()
		r.fleet.AwaitAttachWaits(t, hwlHost, holder.AttachTimeout, 2, ended)
		t.Log("gate handoff: attach expired, retry armed, killing holder to wake lock watcher")
	}
	hwlKillWithoutRecord(t, pids)
	if !awaitRetry {
		t.Log("gate handoff: holder died after live check, releasing attach before dial")
		resume()
	}
	<-ended
	var noRecord *holder.NoExitRecordError
	if !errors.As(waitErr, &noRecord) || noRecord.Host != hwlHost {
		t.Fatalf("Wait of the launched holder = %v, want a NoExitRecordError naming %s", waitErr, hwlHost)
	}
	t.Logf("direct Wait returned NoExitRecordError on %s: %v", noRecord.Host, waitErr)
}

// hwlCleanupOnFailure ends the holder and its child in dir when the test has failed, so a failed check leaves neither behind.
func hwlCleanupOnFailure(t *testing.T, dir string) {
	t.Helper()
	if !t.Failed() {
		return
	}
	if err := holder.Kill(t.Context(), dir); err != nil {
		t.Errorf("clean up holder in %s: %v", dir, err)
	}
	if err := holder.StopOrphan(t.Context(), dir); err != nil {
		t.Errorf("clean up child in %s: %v", dir, err)
	}
}

// hwlKillWithoutRecord kills the holder first so it cannot record the child's exit, then the child, and checks that both are gone.
func hwlKillWithoutRecord(t *testing.T, pids holder.Pids) {
	t.Helper()
	if err := syscall.Kill(pids.Holder, syscall.SIGKILL); err != nil {
		t.Fatalf("kill holder %d: %v", pids.Holder, err)
	}
	if err := syscall.Kill(pids.Child, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("kill child %d: %v", pids.Child, err)
	}
	requireGone(t, pids.Holder)
	requireGone(t, pids.Child)
	t.Logf("holder %d and child %d gone", pids.Holder, pids.Child)
}
