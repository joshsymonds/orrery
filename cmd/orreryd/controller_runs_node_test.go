package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetagent"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// controllerNodeFleet returns the fleet that a startSessions takes to reach the controller's node, a test node for the
// controller's name, name. In production that node runs on the controller's machine and is reached through the fleet
// protocol like any host's node, so a test that runs the controller's work starts the node here: a Keeper over st that
// hears name, and a node.Agent that answers each Work the Keeper queues for name and reports its Result. The node's
// holders start the claude and the shell opts names, under opts' holder scope, and keep their sessions under the state
// directory getenv names, as startSessions' did. The node admits every folder, since the tests' repositories lie in
// their own directories.
func controllerNodeFleet(
	t *testing.T, st *store.Store, name string, opts options, getenv func(string) string,
) *enginehost.Fleet {
	t.Helper()
	keeper := newTestKeeper(st, []string{name}, routingNow, idleClock{}.After)
	reportHeartbeat(t, keeper, name)
	runNodeOn(t, keeper, name, opts, getenv)
	return &enginehost.Fleet{Router: &recordingRouter{}, Keeper: keeper, Work: keeper}
}

// runNodeOn runs the node of name on keeper, a Keeper that hears name, until the test ends: a node.Agent answers each Work
// the Keeper queues for name and reports its Result, and takes the Works of name once its Take is open. The node's holders
// start the claude and the shell opts names, and keep their sessions under the state directory getenv names.
func runNodeOn(t *testing.T, keeper *fleetctl.Keeper, name string, opts options, getenv func(string) string) {
	t.Helper()
	agent := newNodeAgentIn(t, opts.sessionShell, opts.claude, opts.holderScope, getenv, opts.environ, nil)
	runAgentOn(t, keeper, name, agent)
}

// newNodeAgent returns the node agent of a test node. Its holders start the claude and the shell named, under the holder
// scope named, and keep their sessions under the state directory getenv names. The node admits every folder, since the
// tests' repositories lie in their own directories. Its agent answers no pane call.
func newNodeAgent(t *testing.T, shell, claude, scope string, getenv func(string) string) *node.Agent {
	t.Helper()
	return newNodeAgentWakes(t, shell, claude, scope, getenv, nil)
}

// newNodeAgentWakes is newNodeAgent with the agent's pane wake: wake types into a pane of the node's machine, and a nil wake
// answers no pane call.
func newNodeAgentWakes(
	t *testing.T, shell, claude, scope string, getenv func(string) string,
	wake func(ctx context.Context, server, pane, text string) (bool, error),
) *node.Agent {
	t.Helper()
	return newNodeAgentIn(t, shell, claude, scope, getenv, nil, wake)
}

// newNodeAgentIn is newNodeAgentWakes over the base environment environ, which the node's holders start their sessions
// from and its git runs in (see baseEnviron): nil is the process's own environment, as newNodeAgentWakes has it.
func newNodeAgentIn(
	t *testing.T, shell, claude, scope string, getenv func(string) string, environ []string,
	wake func(ctx context.Context, server, pane, text string) (bool, error),
) *node.Agent {
	t.Helper()
	stateDir, err := stateDirOf(getenv)
	if err != nil {
		t.Fatalf("state directory: %v", err)
	}
	holders := holderhost.NewLocal(holderhost.LocalConfig{
		Shell:    shell,
		Claude:   claude,
		Environ:  baseEnviron(environ),
		StateDir: stateDir,
		Scope:    scope,
		CronHook: true,
	})
	holdersDir, err := holder.HoldersDir(getenv)
	if err != nil {
		t.Fatalf("holders directory: %v", err)
	}
	// The sessions host detaches its sessions when it closes, so a holder the node started can outlive the test's
	// sessions. This cleanup stops those holders. It is registered after the cleanups a test registers before building
	// its node, so it runs before them, such as the removal of the test's TempDir.
	t.Cleanup(func() { stopNodeHolders(t, holders, holdersDir) })
	agent, err := node.NewAgent(node.AgentConfig{
		Holders:  holders,
		StateDir: stateDir,
		Roots:    []string{string(filepath.Separator)},
		Local:    &hostexec.Local{Environ: environ},
		WakePane: wake,
	})
	if err != nil {
		t.Fatalf("new node agent: %v", err)
	}
	return agent
}

// nodeHoldersStopWait bounds the stop of each holder a test node started. A holder that does not answer its stop is killed
// once the bound ends, so the cleanup never waits on a holder that will not end.
const nodeHoldersStopWait = 30 * time.Second

// stopNodeHolders stops the holder of each session that holders lists under its state directory, which is every holder
// the node started on this machine. Stop returns nil for a session that already ended, so each error is a holder that
// did not stop. Stop returns once the session lock is free, which can come before the holder's process has exited, so
// each stopped holder and the child its pids record are waited on until the kernel reports them exited. holdersDir is
// the holders directory the sessions lie under.
func stopNodeHolders(t *testing.T, holders *holderhost.Local, holdersDir string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), nodeHoldersStopWait)
	defer cancel()
	ids, err := holders.Sessions(ctx)
	if err != nil {
		t.Errorf("list the holders of the test node: %v", err)
		return
	}
	deadline, _ := ctx.Deadline()
	for _, id := range ids {
		dir, err := holder.SessionDir(holdersDir, id)
		if err != nil {
			t.Errorf("session directory of session %s of the test node: %v", id, err)
			continue
		}
		// watched holds a pidfd for each process of the session that its pids record names and that Running confirms
		// before the stop. A session with no pids record, or a process already gone, watches none.
		var watched []nodeProc
		pids, err := holder.ReadPids(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			t.Errorf("read the pids of session %s of the test node: %v", id, err)
		default:
			for _, p := range []struct {
				what  string
				pid   int
				start string
			}{
				{what: "holder", pid: pids.Holder, start: pids.HolderStart},
				{what: "child", pid: pids.Child, start: pids.ChildStart},
			} {
				// The pidfd is opened before the Running check, so it names the process that check saw.
				fd, err := unix.PidfdOpen(p.pid, 0)
				if errors.Is(err, unix.ESRCH) {
					continue
				}
				if err != nil {
					t.Errorf("open a pidfd for the %s %d of session %s of the test node: %v", p.what, p.pid, id, err)
					continue
				}
				running, err := holder.Running(p.pid, p.start)
				if err != nil {
					t.Errorf("read the state of the %s %d of session %s of the test node: %v", p.what, p.pid, id, err)
				}
				if err != nil || !running {
					closeNodeFd(t, fd, p.what, p.pid, id)
					continue
				}
				watched = append(watched, nodeProc{what: p.what, pid: p.pid, fd: fd})
			}
		}
		if err := holders.Stop(ctx, id); err != nil {
			t.Errorf("stop the holder of session %s of the test node: %v", id, err)
		}
		for _, p := range watched {
			awaitNodeExit(t, id, p, deadline)
		}
	}
}

// nodeProc is a process of a test node's session that stopNodeHolders waits on: the holder or the child its pids record
// names. fd is the pidfd that names the process, and the caller of awaitNodeExit closes it.
type nodeProc struct {
	what string
	pid  int
	fd   int
}

// awaitNodeExit waits until the process of p has exited: it polls p's pidfd for POLLIN, restarting a poll an interrupt
// ends, under deadline. A process that has not exited by then is reported, and p's pidfd is closed either way.
func awaitNodeExit(t *testing.T, id string, p nodeProc, deadline time.Time) {
	t.Helper()
	defer closeNodeFd(t, p.fd, p.what, p.pid, id)
	fds := []unix.PollFd{{Fd: int32(p.fd), Events: unix.POLLIN}}
	for {
		left := max(time.Until(deadline).Milliseconds(), 0)
		n, err := unix.Poll(fds, int(left))
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			t.Errorf("wait for the %s %d of session %s of the test node: %v", p.what, p.pid, id, err)
			return
		}
		if n > 0 {
			return
		}
		if time.Until(deadline) <= 0 {
			t.Errorf(
				"the %s %d of session %s of the test node has not exited by the stop's deadline",
				p.what, p.pid, id,
			)
			return
		}
	}
}

// closeNodeFd closes the pidfd of the process what pid of session id, and reports a close that fails.
func closeNodeFd(t *testing.T, fd int, what string, pid int, id string) {
	t.Helper()
	if err := unix.Close(fd); err != nil {
		t.Errorf("close the pidfd of the %s %d of session %s of the test node: %v", what, pid, id, err)
	}
}

// runAgentOn runs agent as the node of name on keeper, a Keeper that hears name. It reports the node's health, and takes the
// Works of name once its Take is open: the agent answers each Work and reports its Result. The returned stop ends the Take
// and waits for the Results in flight, so a test can stop the node before the store under the Keeper closes. stop is also
// the test's cleanup, so a node the test never stops still ends before the test does.
func runAgentOn(t *testing.T, keeper *fleetctl.Keeper, name string, agent *node.Agent) (stop func()) {
	t.Helper()
	reportHealth(t, keeper, name)
	// The Take runs until stop, not until t.Context ends: t.Context ends before the cleanups run, and the steps and sessions
	// that a test's cleanups stop still need the node to answer them.
	ctx, cancel := context.WithCancel(context.Background())
	var replies sync.WaitGroup
	take := make(chan error, 1)
	go func() {
		take <- keeper.Take(ctx, name, func(resp *fleetv1.TakeResponse) error {
			work := resp.GetWork()
			replies.Add(1)
			go func() {
				defer replies.Done()
				// A Result of a follow or a run that ends with the test is still reported, to the Keeper the store keeps.
				result := answerWork(ctx, keeper, name, agent, work)
				if err := reportPassResult(context.WithoutCancel(ctx), keeper, name, result); err != nil {
					t.Errorf("report the result of %s: %v", name, err)
				}
				if write := work.GetWrite(); write != nil {
					agent.SettleWrite(write.GetFollow(), write.GetWriteId())
				}
			}()
			return nil
		})
	}()
	stop = sync.OnceFunc(func() {
		cancel()
		if err := <-take; err != nil {
			t.Errorf("node Take of %s returned %v, want nil", name, err)
		}
		replies.Wait()
	})
	t.Cleanup(stop)
	awaitTakeOpen(t, keeper, name, nil, nil)
	return stop
}

// quietHostMemory is the memory quietHostReadings report as both total and available: more than any test's gate asks of
// the grants broker.
const quietHostMemory = 64 << 30

// quietHostReadings are the readings reportHealth reports: a machine with no load, no memory stall and all of
// quietHostMemory available. They are fixed, not sampled from the machine the test runs on. The test node reports its
// health once and its clock never fires a later report, and the grants broker holds every request while a host's memory
// pressure is above zero or its readings are unread, so a sample taken on a busy machine would hold each gate's grant
// until the package timed out (failure ledger item 352).
func quietHostReadings() *fleetv1.HostReadings {
	return &fleetv1.HostReadings{
		PressureRead: true,
		MemTotal:     quietHostMemory,
		MemAvailable: quietHostMemory,
		Cpus:         8,
	}
}

// reportHealth stores the health of host through keeper, with quietHostReadings as its readings, so the controller reads
// host's load and state as it reads any host's, and a gate's grant never waits on the load of the machine running the
// test.
func reportHealth(t *testing.T, keeper *fleetctl.Keeper, host string) {
	t.Helper()
	health := &fleetv1.Health{
		Time:     timestamppb.New(routingNow()),
		Protocol: fleetctl.ProtocolVersion,
		Readings: quietHostReadings(),
	}
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Health{Health: health}}
	if _, err := keeper.Report(t.Context(), host, req); err != nil {
		t.Fatalf("report the health of %s: %v", host, err)
	}
}

// answerWork returns the Result of work on the node agent: a follow runs through agent.Follow, with each push of the
// holder's stdout reported to the Keeper for name, as the node's fleetagent sends it, and each other kind is answered by
// agent.Answer.
func answerWork(
	ctx context.Context, keeper *fleetctl.Keeper, name string, agent *node.Agent, work *fleetv1.Work,
) *fleetv1.Result {
	if work.GetFollow() == nil {
		return agent.Answer(ctx, work)
	}
	push := func(ctx context.Context, out *fleetv1.Output) (*fleetv1.ReportResponse, error) {
		return keeper.Report(ctx, name, &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Output{Output: out}})
	}
	return agent.Follow(ctx, work, push)
}

// startSocketNode runs the node of the controller's name over the session socket of the orreryd serving socket, as orrery
// node does on the controller's machine: its Fleet client dials that socket, which admits the call as the controller's
// host by name, and it takes the Works queued for the name until its stop, which the test's cleanup also calls. The node's
// holders start the claude and the shell opts names, and keep their sessions under the state directory getenv names.
//
// A stream the node keeps open holds up orreryd's shutdown until the shutdown's own bound ends it, so a test that stops
// orreryd calls the returned stop first. stop is idempotent.
func startSocketNode(t *testing.T, socket, name string, opts options, getenv func(string) string) (stop func()) {
	t.Helper()
	stateDir, err := stateDirOf(getenv)
	if err != nil {
		t.Fatalf("state directory: %v", err)
	}
	holders := holderhost.NewLocal(holderhost.LocalConfig{
		Shell:    opts.sessionShell,
		Claude:   opts.claude,
		Environ:  os.Environ(),
		StateDir: stateDir,
		Scope:    opts.holderScope,
		CronHook: true,
	})
	agent, err := node.NewAgent(node.AgentConfig{
		Holders:  holders,
		StateDir: stateDir,
		Roots:    []string{string(filepath.Separator)},
	})
	if err != nil {
		t.Fatalf("new node of %s: %v", name, err)
	}
	fleet := fleetv1connect.NewFleetClient(
		cli.SessionHTTPClient(protocol.SessionSocketPath(socket)),
		cli.SessionBaseURL,
	)
	ctx, cancel := context.WithCancel(t.Context())
	take := make(chan error, 1)
	go func() {
		take <- fleetagent.Take(ctx, fleetagent.Config{
			Host: name, Fleet: fleet, StateDir: stateDir, HostWork: agent, Clock: idleClock{},
		})
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			if err := <-take; err != nil {
				t.Errorf("node Take of %s returned %v, want nil", name, err)
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

// controllerNodeName is the controller's name in the tests of its node, which runs on the controller's machine.
const controllerNodeName = "controller-desk"

// controllerNodeHost returns the fleethost.Host of name over keeper, the Keeper a test's controller and its node share.
func controllerNodeHost(keeper *fleetctl.Keeper, name string) *fleethost.Host {
	return fleethost.New(
		fleethost.Config{Name: name, Keeper: keeper, Clock: idleClock{}, Logger: slog.New(slog.DiscardHandler)},
	)
}

// TestControllerRunsNodeAdmittedByName runs orreryd's sessions, and a node that dials its sessions socket directly, with no
// relay, under the controller's name. The session the controller starts is taken by that node through the socket: its inbox
// item is taken and settled.
func TestControllerRunsNodeAdmittedByName(t *testing.T) {
	t.Parallel()
	getenv, root := hostMigrationEnv(t, "")
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	socket := filepath.Join(root, "orreryd.sock")
	opts, err := parseFlags(hostMigrationSessionArgs(t, socket), getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	stop := startHostMigrationServe(t, getenv, opts)
	stopNode := startSocketNode(t, socket, hostMigrationName, opts, getenv)
	startHostMigrationSession(t, socket)
	stopNode()
	if err := stop(); err != nil {
		t.Fatalf("serve: %v", err)
	}

	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()
	items, err := st.InboxItemsOfKind(t.Context(), hostMigrationName, fleetv1.WorkKind_WORK_KIND_LAUNCH)
	if err != nil {
		t.Fatalf("read launches of %s: %v", hostMigrationName, err)
	}
	if len(items) == 0 {
		t.Fatalf("no launch queued for the controller's host %s", hostMigrationName)
	}
	for _, item := range items {
		if item.Taken.IsZero() || item.Settled.IsZero() || item.Result == nil {
			t.Errorf(
				"launch %d of %s was not taken and settled by the node that dialed the socket",
				item.ID,
				hostMigrationName,
			)
		}
	}
}

// TestControllerRunsNodeWorkThroughInbox places a session, a gate, a git run, a file read, a command run and a pane call on the
// controller's host. Each queues a Work in the host's inbox, and its node settles the Work with a Result, which the test
// reads from the store. A git run and a file read clear their rows when their Results settle them, so the test checks that
// each was queued while its call ran and that no row of either is left. The pane call reaches the node's pane wake.
func TestControllerRunsNodeWorkThroughInbox(t *testing.T) {
	t.Parallel()
	getenv, _ := hostMigrationEnv(t, "")
	option, counter := storetest.Counting()
	st := countedControllerStore(t, option)
	shell, claude := eventWakeShell(t), eventWakeClaude(t)
	stateDir, err := stateDirOf(getenv)
	if err != nil {
		t.Fatalf("state directory: %v", err)
	}
	var mu sync.Mutex
	var woken []string
	wake := func(_ context.Context, server, pane, text string) (bool, error) {
		mu.Lock()
		defer mu.Unlock()
		woken = append(woken, server+" "+pane+" "+text)
		return true, nil
	}
	keeper := newTestKeeper(st, []string{controllerNodeName}, routingNow, idleClock{}.After)
	reportHeartbeat(t, keeper, controllerNodeName)
	runAgentOn(t, keeper, controllerNodeName, newNodeAgentWakes(t, shell, claude, "", getenv, wake))
	host := controllerNodeHost(keeper, controllerNodeName)
	ctx := t.Context()
	dir := t.TempDir()

	const session = "controller-session"
	if _, err := host.Launch(ctx, holderhost.Spec{Session: session, Dir: dir}); err != nil {
		t.Fatalf("launch session on %s: %v", controllerNodeName, err)
	}
	t.Cleanup(func() {
		if err := host.Stop(context.Background(), session); err != nil {
			t.Errorf("stop session on %s: %v", controllerNodeName, err)
		}
	})
	const gateSession = "controller-gate"
	if _, err := host.Exec().Launch(ctx, hostexec.Launch{
		StateDir: stateDir, Session: gateSession, Path: shell, Args: []string{"-c", "sleep 60"}, Dir: dir,
		Limit: time.Minute,
	}); err != nil {
		t.Fatalf("launch gate on %s: %v", controllerNodeName, err)
	}
	holders, err := holder.HoldersDir(getenv)
	if err != nil {
		t.Fatalf("holders directory: %v", err)
	}
	gateDir, err := holder.SessionDir(holders, gateSession)
	if err != nil {
		t.Fatalf("gate directory: %v", err)
	}
	t.Cleanup(func() {
		if err := host.Exec().Stop(context.Background(), gateDir); err != nil {
			t.Errorf("stop gate on %s: %v", controllerNodeName, err)
		}
	})
	// Each host call queues its item with one insert, which the store writes while the call runs.
	inserts := counter.WritesRunning("InsertInboxItem")
	git, err := host.Exec().Git(ctx, hostexec.GitCall{Dir: dir, Args: []string{"--version"}})
	if err != nil || !strings.HasPrefix(string(git), "git version") {
		t.Fatalf("git on %s = %q, %v; want git's version", controllerNodeName, git, err)
	}
	gitQueued := counter.WritesRunning("InsertInboxItem") > inserts
	file := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(file, []byte("controller file\n"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	inserts = counter.WritesRunning("InsertInboxItem")
	data, err := host.Exec().ReadFile(ctx, file)
	if err != nil || string(data) != "controller file\n" {
		t.Fatalf("read file on %s = %q, %v; want the file's text", controllerNodeName, data, err)
	}
	fileQueued := counter.WritesRunning("InsertInboxItem") > inserts
	out, err := host.Exec().Command(ctx, hostexec.CommandCall{Argv: []string{shell, "-c", "echo controller"}, Dir: dir})
	if err != nil || string(out) != "controller\n" {
		t.Fatalf("command on %s = %q, %v; want its output", controllerNodeName, out, err)
	}
	woke, err := host.WakePane(ctx, "controller-server", "%3", "wake")
	if err != nil || !woke {
		t.Fatalf("wake pane on %s = %v, %v; want it woken", controllerNodeName, woke, err)
	}
	mu.Lock()
	gotWoken := slices.Clone(woken)
	mu.Unlock()
	if want := []string{"controller-server %3 wake"}; !slices.Equal(gotWoken, want) {
		t.Fatalf("pane wakes on the node = %q, want %q", gotWoken, want)
	}

	kinds := []fleetv1.WorkKind{
		fleetv1.WorkKind_WORK_KIND_LAUNCH, fleetv1.WorkKind_WORK_KIND_GATE_LAUNCH,
		fleetv1.WorkKind_WORK_KIND_COMMAND, fleetv1.WorkKind_WORK_KIND_WAKE_PANE,
	}
	for _, kind := range kinds {
		items, err := st.InboxItemsOfKind(ctx, controllerNodeName, kind)
		if err != nil {
			t.Fatalf("read %s work of %s: %v", kind, controllerNodeName, err)
		}
		if len(items) == 0 {
			t.Errorf("no %s work queued in the inbox of %s", kind, controllerNodeName)
		}
		for _, item := range items {
			if item.Taken.IsZero() || item.Settled.IsZero() || item.Result == nil {
				t.Errorf("%s work %d of %s was not taken and settled by its node", kind, item.ID, controllerNodeName)
			}
		}
	}
	// A git and a file Work are queued while their calls run, and their Results settle them by clearing their rows, so no
	// row of either kind is left in the inbox.
	if !gitQueued {
		t.Errorf("no git work queued in the inbox of %s while its call ran", controllerNodeName)
	}
	if !fileQueued {
		t.Errorf("no file work queued in the inbox of %s while its call ran", controllerNodeName)
	}
	for _, kind := range []fleetv1.WorkKind{fleetv1.WorkKind_WORK_KIND_GIT, fleetv1.WorkKind_WORK_KIND_FILE} {
		items, err := st.InboxItemsOfKind(ctx, controllerNodeName, kind)
		if err != nil {
			t.Fatalf("read %s work of %s: %v", kind, controllerNodeName, err)
		}
		if len(items) != 0 {
			t.Errorf(
				"%d %s work of %s left in the inbox after its Result, want none",
				len(items),
				kind,
				controllerNodeName,
			)
		}
	}
}

// countedControllerStore opens a migrated store that counts its calls with option, as remoteGrantStore opens one. It
// closes when the test ends.
func countedControllerStore(t *testing.T, option store.Option) *store.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync(), option)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return st
}

// TestControllerRunsNodeNoLocalRouting checks that the controller's routing and the session manager's hosts hold no local host:
// the controller's name routes to its fleet host's Exec, and the manager runs its sessions on its fleet host, as every host does.
func TestControllerRunsNodeNoLocalRouting(t *testing.T) {
	t.Parallel()
	getenv, root := hostMigrationEnv(t, "")
	keeper := newTestKeeper(remoteGrantStore(t), []string{controllerNodeName}, routingNow, idleClock{}.After)
	opts, err := parseFlags(
		[]string{"--host", controllerNodeName, "--socket", filepath.Join(root, "orreryd.sock")},
		getenv,
	)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	opts.fleet = &enginehost.Fleet{Keeper: keeper, Work: keeper}
	routed, remotes := routedHosts(t.Context(), opts, controllerNodeName, getenv, slog.New(slog.DiscardHandler))
	if _, ok := routed[controllerNodeName].(*fleethost.Exec); !ok {
		t.Errorf("routing of %s is %T, want its fleet host's Exec", controllerNodeName, routed[controllerNodeName])
	}
	for name, host := range routed {
		if _, local := host.(*hostexec.Local); local {
			t.Errorf("routing of %s holds a hostexec.Local", name)
		}
	}
	managed := holderHosts(remotes)
	if _, ok := managed[controllerNodeName].(*fleethost.Host); !ok {
		t.Errorf("the manager's host %s is %T, want its fleet host", controllerNodeName, managed[controllerNodeName])
	}
	for name, host := range managed {
		if _, local := host.(*holderhost.Local); local {
			t.Errorf("the manager's hosts hold a holderhost.Local for %s", name)
		}
	}
}

// TestControllerRunsNodeStoppedKeepsSessions starts a session on the controller's host, then stops the controller's node. The
// session's holder keeps running on the machine while the node is gone. Once a node for the controller's name is heard again,
// the session's holder answers through it, so the session resumes through the node.
func TestControllerRunsNodeStoppedKeepsSessions(t *testing.T) {
	t.Parallel()
	getenv, _ := hostMigrationEnv(t, "")
	st := remoteGrantStore(t)
	shell, claude := eventWakeShell(t), eventWakeClaude(t)
	keeper := newTestKeeper(st, []string{controllerNodeName}, routingNow, idleClock{}.After)
	reportHeartbeat(t, keeper, controllerNodeName)
	stopNode := runAgentOn(t, keeper, controllerNodeName, newNodeAgent(t, shell, claude, "", getenv))
	host := controllerNodeHost(keeper, controllerNodeName)
	ctx := t.Context()

	const session = "controller-kept"
	if _, err := host.Launch(ctx, holderhost.Spec{Session: session, Dir: t.TempDir()}); err != nil {
		t.Fatalf("launch session on %s: %v", controllerNodeName, err)
	}
	holders, err := holder.HoldersDir(getenv)
	if err != nil {
		t.Fatalf("holders directory: %v", err)
	}
	dir, err := holder.SessionDir(holders, session)
	if err != nil {
		t.Fatalf("session directory: %v", err)
	}

	stopNode()
	if alive, err := holder.Live(dir); err != nil || !alive {
		t.Fatalf("holder of %s with its node stopped = %v, %v; want it running", session, alive, err)
	}

	runAgentOn(t, keeper, controllerNodeName, newNodeAgent(t, shell, claude, "", getenv))
	alive, err := host.HolderAlive(ctx, dir)
	if err != nil || !alive {
		t.Fatalf(
			"holder of %s once its node is heard again = %v, %v; want it answered alive through the node",
			session,
			alive,
			err,
		)
	}
	if err := host.Stop(ctx, session); err != nil {
		t.Fatalf("stop session on %s: %v", controllerNodeName, err)
	}
}

// TestControllerTestNodeStopsItsHoldersAtCleanup checks that the test node stops the holders it started before the test's
// TempDir is removed. A subtest starts a session through the test node and returns with the session still running. Once
// the subtest has returned, the session's holder and the child it started are not running, and the subtest's TempDir
// is gone, with its removal free of error.
func TestControllerTestNodeStopsItsHoldersAtCleanup(t *testing.T) {
	const session = "controller-left-running"
	var (
		dir  string
		pids holder.Pids
	)
	ok := t.Run("leave a session running", func(t *testing.T) {
		// The TempDir is made before the node, so its removal runs after the node's cleanup has stopped the holder.
		dir = t.TempDir()
		getenv, _ := hostMigrationEnv(t, "")
		st := remoteGrantStore(t)
		shell, claude := eventWakeShell(t), eventWakeClaude(t)
		keeper := newTestKeeper(st, []string{controllerNodeName}, routingNow, idleClock{}.After)
		reportHeartbeat(t, keeper, controllerNodeName)
		runAgentOn(t, keeper, controllerNodeName, newNodeAgent(t, shell, claude, "", getenv))
		host := controllerNodeHost(keeper, controllerNodeName)
		if _, err := host.Launch(t.Context(), holderhost.Spec{Session: session, Dir: dir}); err != nil {
			t.Fatalf("launch session on %s: %v", controllerNodeName, err)
		}
		holders, err := holder.HoldersDir(getenv)
		if err != nil {
			t.Fatalf("holders directory: %v", err)
		}
		sessionDir, err := holder.SessionDir(holders, session)
		if err != nil {
			t.Fatalf("session directory: %v", err)
		}
		pids, err = holder.ReadPids(sessionDir)
		if err != nil {
			t.Fatalf("read the pids of session %s: %v", session, err)
		}
	})
	if !ok {
		t.Fatal("the subtest failed, so its node, session or TempDir did not clean up")
	}
	for _, p := range []struct {
		what  string
		pid   int
		start string
	}{
		{what: "holder", pid: pids.Holder, start: pids.HolderStart},
		{what: "child", pid: pids.Child, start: pids.ChildStart},
	} {
		running, err := holder.Running(p.pid, p.start)
		if err != nil {
			t.Fatalf("read the state of the %s %d of session %s: %v", p.what, p.pid, session, err)
		}
		if running {
			t.Errorf("the %s %d of session %s is running after the test node's cleanup", p.what, p.pid, session)
		}
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("TempDir %s of the subtest is not removed: %v", dir, err)
	}
}
