package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// awaitController is the host orreryd runs as in TestReadoptAwaitsLateHolder: the fleet's host a, which the hosts file names.
const awaitController = "a"

// awaitFixture is orreryd over a fleet of hosts a and b. orreryd runs as a, and its sessions run on b, whose agent the fleet runs.
// The store, the state of orreryd and its socket are the fixture's own, and each start of orreryd runs over the same store.
type awaitFixture struct {
	fleet  *fleettest.Fleet
	getenv func(string) string
	path   string
	store  *store.Store
	shell  string
	claude string
	socket string
	// clock is the clock of orreryd's host timers. The test never moves it, so no wait of orreryd's own fires on it.
	clock  *restartClock
	router *recordingRouter
	// stop stops the sessions of the running orreryd, as serve does: its context ends first (see start).
	stop func() error
}

// attachDriver moves the attach clock of b on while the sessions of b wait for their holders. Each time a timer is set on that clock, the
// driver moves the clock past holder.AttachTimeout, which fires every timer set so far: each attempt of a follow that gives up reports its
// wait, and each retry wait ends. The driver moves the clock once per timer, so orreryd's start or a release runs on without the test
// naming each wait. stop ends the driving: it is taken under the lock each move holds, so no move follows it.
type attachDriver struct {
	t     *testing.T
	fleet *fleettest.Fleet
	mu    sync.Mutex
	done  bool
}

// driveAttachClock starts an attachDriver for the attach clock of b.
func driveAttachClock(t *testing.T, fleet *fleettest.Fleet) *attachDriver {
	t.Helper()
	d := &attachDriver{t: t, fleet: fleet}
	go d.run()
	return d
}

// run moves the clock for each timer that is set, until stop.
func (d *attachDriver) run() {
	for {
		d.fleet.AwaitAttachTimer(d.t, routingHostB)
		d.mu.Lock()
		if d.done {
			d.mu.Unlock()
			return
		}
		d.fleet.AdvanceAttachClock(d.t, routingHostB, holder.AttachTimeout)
		d.mu.Unlock()
	}
}

// stop ends the driving: no move of the clock follows it.
func (d *attachDriver) stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.done = true
}

// newAwaitFixture starts the fleet of hosts a and b, writes the hosts file that names b, and opens the store orreryd runs over.
func newAwaitFixture(t *testing.T) *awaitFixture {
	t.Helper()
	root, err := shortStateRoot()
	if err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove %s: %v", root, err)
		}
	})
	home, config := filepath.Join(root, "home"), filepath.Join(root, "config")
	env := map[string]string{
		"XDG_STATE_HOME":      filepath.Join(root, "state"),
		"XDG_CONFIG_HOME":     config,
		"HOME":                home,
		"CLAUDE_CONFIG_DIR":   filepath.Join(home, ".claude"),
		"GIT_CONFIG_GLOBAL":   "/dev/null",
		"GIT_CONFIG_NOSYSTEM": "1",
	}
	for key, value := range env {
		t.Setenv(key, value)
	}
	getenv := func(key string) string { return env[key] }
	shell, claude := eventWakeShell(t), eventWakeClaude(t)
	fleet := fleettest.StartWith(t, fleettest.Options{
		Shell: shell, Claude: claude, Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home},
	}, awaitController, routingHostB)
	// The holders of b are cleared after orreryd's sessions stop and before the fleet's agents do, so each withheld holder is resumed
	// first (see withhold).
	t.Cleanup(func() { clearHolders(t, fleet.StateDirs[routingHostB]) })
	writeRoutingFile(t, filepath.Join(config, "orrery", "hosts.toml"), fmt.Sprintf(
		"name = %q\n\n[[hosts]]\nname = %q\naddress = %q\n",
		awaitController, routingHostB, fleet.AdvertisedAddress(t, routingHostB),
	))
	path := mustStorePath(t, getenv)
	return &awaitFixture{
		fleet: fleet, getenv: getenv, path: path, store: openPaneStore(t, path),
		shell: shell, claude: claude, socket: filepath.Join(root, "orreryd.sock"),
		clock: newRestartClock(make(chan struct{}, 1)), router: newRecordingRouter(),
	}
}

// clearHolders stops the holder of each session under stateDir's holders directory and empties it, as holder.Clear does, so no holder the
// test left running outlives it.
func clearHolders(t *testing.T, stateDir string) {
	t.Helper()
	dir := filepath.Join(stateDir, "holders")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		t.Errorf("list the holders under %s: %v", stateDir, err)
		return
	}
	ctx := context.WithoutCancel(t.Context())
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if err := holder.Clear(ctx, filepath.Join(dir, entry.Name())); err != nil {
			t.Errorf("stop the holder in %s: %v", entry.Name(), err)
		}
	}
}

// options returns the options of orreryd's start: the flags of a controller that runs its sessions, with the fleet's Keeper for its hosts.
func (f *awaitFixture) options(t *testing.T) options {
	t.Helper()
	opts, err := parseFlags([]string{
		"--sessions", "--session-shell", f.shell, "--claude", f.claude,
		"--socket", f.socket, "--host", awaitController,
	}, f.getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	opts.orrery = awaitController
	opts.nodeClock = f.clock
	opts.fleet = &enginehost.Fleet{Router: f.router, Keeper: f.fleet.Keeper, Work: f.fleet.Keeper}
	return opts
}

// start runs orreryd's start, startSessions, over the fixture's store, and registers its stop. When drive is set, the attach clock of b
// is moved while the start runs, so each withheld re-adoption reports its wait and the start returns while the holders withhold.
func (f *awaitFixture) start(t *testing.T, drive bool) *sessionHost {
	t.Helper()
	opts := f.options(t)
	ctx, cancel := context.WithCancel(context.Background())
	logger := slog.New(slog.DiscardHandler)
	var driver *attachDriver
	if drive {
		driver = driveAttachClock(t, f.fleet)
	}
	type started struct {
		host *sessionHost
		err  error
	}
	done := make(chan started, 1)
	go func() {
		host, err := startSessions(ctx, opts, awaitController, f.store, f.router, logger, f.getenv)
		done <- started{host: host, err: err}
	}()
	res := <-done
	if driver != nil {
		driver.stop()
	}
	if res.err != nil {
		cancel()
		t.Fatalf("startSessions: %v", res.err)
	}
	host := res.host
	stop := sync.OnceValue(func() error {
		cancel()
		return host.stop()
	})
	f.stop = stop
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Errorf("stop orreryd: %v", err)
		}
	})
	return host
}

// stopOrreryd ends the running orreryd as the controller's serve does: its context ends, then its sessions stop. Its holders keep running.
func (f *awaitFixture) stopOrreryd(t *testing.T) {
	t.Helper()
	if err := f.stop(); err != nil {
		t.Fatalf("stop orreryd: %v", err)
	}
}

// holderOf returns the pids of the holder of session id on b, read from b's state directory.
func (f *awaitFixture) holderOf(t *testing.T, id string) holder.Pids {
	t.Helper()
	dir, err := holder.SessionDir(filepath.Join(f.fleet.StateDirs[routingHostB], "holders"), id)
	if err != nil {
		t.Fatalf("holder directory of %s: %v", id, err)
	}
	pids, err := holder.ReadPids(dir)
	if err != nil {
		t.Fatalf("read the pids of holder %s: %v", id, err)
	}
	return pids
}

// withhold makes the holders of ids on b hold their locks and withhold their answers, as the enginehost tests do: b's agent stops, the
// holders are stopped, and b's agent starts again, so each follow of them starts over and waits for its holder. Each holder is resumed when
// the test ends, before the holders are cleared. It returns the pid of each holder by id.
func (f *awaitFixture) withhold(t *testing.T, ids ...string) map[string]int {
	t.Helper()
	f.fleet.AdvanceAttachClock(t, routingHostB, holder.AttachTimeout)
	f.fleet.StopAgent(t, routingHostB)
	f.fleet.WaitReach(t, routingHostB, false)
	pids := make(map[string]int, len(ids))
	for _, id := range ids {
		pid := f.holderOf(t, id).Holder
		if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
			t.Fatalf("stop holder %d of %s: %v", pid, id, err)
		}
		t.Cleanup(func() {
			if err := syscall.Kill(pid, syscall.SIGCONT); err != nil && !errors.Is(err, syscall.ESRCH) {
				t.Errorf("resume holder %d: %v", pid, err)
			}
		})
		pids[id] = pid
	}
	f.fleet.RestartAgent(t, routingHostB)
	return pids
}

// startOnB starts a session on b whose first prompt is prompt, in a directory of its own, and returns its id and directory.
func startOnB(t *testing.T, m *enginehost.Manager, prompt string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	id, err := m.Start(t.Context(), enginehost.StartRequest{Dir: dir, Prompt: prompt, Host: routingHostB})
	if err != nil {
		t.Fatalf("start session on %s: %v", routingHostB, err)
	}
	return id, dir
}

// headlessRows returns the headless sessions the store lists, by id, as Sessions lists them. A read that fails counts as no rows, since
// the writers of the store may hold it.
func headlessRows(t *testing.T, path string) map[string]store.HeadlessRow {
	t.Helper()
	rows, err := store.NewReader(path).HeadlessSessions(t.Context(), 0)
	if err != nil {
		return nil
	}
	listed := make(map[string]store.HeadlessRow, len(rows))
	for _, row := range rows {
		listed[row.ID] = row
	}
	return listed
}

// requireListed fails unless the headless listing of the store has session id in state, with the reason that its wait records once
// the wait is known to m, and the listing shows that reason until the wait ends.
func requireListed(t *testing.T, path string, m *enginehost.Manager, id, state string) {
	t.Helper()
	wait, _ := m.HolderWait(id)
	if !wait.Waiting {
		t.Fatalf("HolderWait of %s reads no wait while its holder withholds its answer", id)
	}
	want := enginehost.AwaitingHolderReason(wait.Since)
	waittest.Until(t, nil, "the wait of "+id+" listed", func() bool {
		return headlessRows(t, path)[id].Reason == want
	})
	if row := headlessRows(t, path)[id]; row.State != state {
		t.Fatalf("state of %s listed while it waits = %q, want %q: the wait changes no state", id, row.State, state)
	}
}

// engineRowOf returns the engine row of id, and fails the test when it cannot be read.
func engineRowOf(t *testing.T, f *awaitFixture, id string) store.EngineRow {
	t.Helper()
	row, err := f.store.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("engine row %s: %v", id, err)
	}
	return row
}

// requireStdinOrder fails unless the fake claude that ran in dir read each of texts exactly once, in the order given. It waits for each
// text to be read, since the claude reads its lines as its turns run.
func requireStdinOrder(t *testing.T, dir string, texts ...string) {
	t.Helper()
	waittest.Until(t, nil, "the fake claude read each queued message", func() bool {
		lines := stdinLines(t, dir)
		for _, text := range texts {
			if countContaining(lines, text) != 1 {
				return false
			}
		}
		return true
	})
	lines := stdinLines(t, dir)
	last := -1
	for _, text := range texts {
		at := -1
		for i, line := range lines {
			if strings.Contains(line, text) {
				at = i
			}
		}
		if at <= last {
			t.Fatalf("fake claude read %q at line %d after line %d: want the order given", text, at, last)
		}
		last = at
	}
}

// stdinLines returns the lines the fake claude that ran in dir has read from stdin.
func stdinLines(t *testing.T, dir string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "fakeclaude.stdin"))
	if err != nil {
		t.Fatalf("read fake stdin log: %v", err)
	}
	return slices.Collect(strings.Lines(string(data)))
}

// countContaining returns how many of lines contain text.
func countContaining(lines []string, text string) int {
	n := 0
	for _, line := range lines {
		if strings.Contains(line, text) {
			n++
		}
	}
	return n
}

// TestReadoptAwaitsLateHolder checks that orreryd's start returns while the holders of its sessions on b hold their locks and withhold
// their answers. Each waiting session lists its wait, takes an owner's message, a caller event and a cron fire without starting another
// holder, and takes Stop. Another session on b is re-adopted meanwhile. Once its holder answers, the waiting session is live and its
// messages are written once, in order. It runs serially: fleettest.StartWith runs its git in the process's own
// environment (fleettest's runGit gives hostexec.NewLocal no Environ), so the test keeps its t.Setenv.
func TestReadoptAwaitsLateHolder(t *testing.T) {
	f := newAwaitFixture(t)
	ctx := t.Context()
	first := f.start(t, false)
	m := first.manager
	waiting, waitingDir := startOnB(t, m, "STALL")
	awaitHistory(t, f.path, waiting, "the stalled block of "+waiting+" is stored", func(h store.EngineHistory) bool {
		return len(h.Unfinished) == 1
	})
	stopped, _ := startOnB(t, m, "first")
	free, _ := startOnB(t, m, "first")
	awaitTurnDone(t, f.path, stopped)
	awaitTurnDone(t, f.path, free)
	f.stopOrreryd(t)

	pids := f.withhold(t, waiting, stopped)
	second := f.start(t, true)
	m = second.manager

	// orreryd's start returned while the holders withhold: each waiting session lists its wait, and the free one is live.
	requireListed(t, f.path, m, waiting, "working")
	requireListed(t, f.path, m, stopped, "done")
	waittest.Until(t, nil, "free session "+free+" live while both other holders withhold their answers", func() bool {
		return slices.Contains(m.Live(), free)
	})
	for _, id := range []string{waiting, stopped} {
		if wait, _ := m.HolderWait(id); !wait.Waiting {
			t.Fatalf("session %s no longer waiting when free session %s became live", id, free)
		}
	}
	t.Logf(
		"free session %s is live after restart with both holders still withheld and sessions %s and %s still waiting",
		free,
		waiting,
		stopped,
	)

	// An owner's message, a caller event and a cron fire to the waiting session start no holder, and record no failure.
	launches := f.fleet.Deliveries(t, routingHostB, "launch")
	if err := m.Say(ctx, enginehost.SayRequest{ID: waiting, Text: "SAY-WAITING", PromptID: "say-waiting"}); err != nil {
		t.Fatalf("Say to waiting session %s: %v", waiting, err)
	}
	event := enginehost.DeliverRequest{ID: waiting, Text: "EVENT-WAITING", PromptID: "event-waiting"}
	if err := m.Deliver(ctx, event); err != nil {
		t.Fatalf("Deliver to waiting session %s: %v", waiting, err)
	}
	cron := enginehost.DeliverRequest{ID: waiting, Text: "CRON-WAITING", PromptID: "cron-waiting"}
	if err := m.DeliverCron(ctx, cron); err != nil {
		t.Fatalf("DeliverCron to waiting session %s: %v", waiting, err)
	}
	if got := f.fleet.Deliveries(t, routingHostB, "launch"); got != launches {
		t.Fatalf("launches handed to %s = %d while the session waits, want the %d before", routingHostB, got, launches)
	}
	if got := f.holderOf(t, waiting).Holder; got != pids[waiting] {
		t.Fatalf(
			"holder of %s is process %d, want the withheld %d: a second holder was started",
			waiting,
			got,
			pids[waiting],
		)
	}
	requireListed(t, f.path, m, waiting, "working")

	// Stop ends a waiting session and its holder, as Stop ends a live one.
	stoppedHolder := f.holderOf(t, stopped)
	if err := m.Stop(ctx, stopped); err != nil {
		t.Fatalf("Stop of waiting session %s: %v", stopped, err)
	}
	waittest.Until(t, nil, "the holder of the stopped session to end", func() bool {
		running, err := holder.Running(stoppedHolder.Holder, stoppedHolder.HolderStart)
		return err == nil && !running
	})
	if row := engineRowOf(t, f, stopped); row.State != "stopped" || row.Reason != "" {
		t.Fatalf(
			"row of %s after Stop = state %q reason %q, want stopped with no reason",
			stopped,
			row.State,
			row.Reason,
		)
	}

	// Released, the waiting session is live, its wait is cleared, and its messages are written once, in order.
	if err := syscall.Kill(pids[waiting], syscall.SIGCONT); err != nil {
		t.Fatalf("resume holder %d of %s: %v", pids[waiting], waiting, err)
	}
	driver := driveAttachClock(t, f.fleet)
	waittest.Until(t, nil, "the waiting session live once its holder answers", func() bool {
		return slices.Contains(m.Live(), waiting)
	})
	driver.stop()
	waittest.Until(t, nil, "the wait of the released session cleared", func() bool {
		return headlessRows(t, f.path)[waiting].Reason == ""
	})
	requireStdinOrder(t, waitingDir, "SAY-WAITING", "EVENT-WAITING", "CRON-WAITING")
}
