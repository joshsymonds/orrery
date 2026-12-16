package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/daemon"
	"github.com/joshsymonds/orrery/internal/evidence"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Invented names and values only. The controller is nohostController, and nohostRemote is the remote host that the hosts
// file names at nohostRemoteIP. Its node never takes, so no Take of it is ever opened: every await of it that the start
// makes would wait forever if the start waited on it.
const (
	nohostController = "nohost-controller"
	nohostRemote     = "nohost-remote"
	nohostRemoteIP   = "127.0.0.3"
	nohostRepo       = "/await/synthetic-repo"
	nohostRev        = "nohost-revision"
	nohostEpic       = "nohost-epic"
	nohostStamp      = int64(1_800_000_000)
	// nohostDueStamp is a past reset, so the due row the start restores is due at once.
	nohostDueStamp = int64(1_700_000_000)
	nohostPane     = "%await"
	nohostDevice   = "nohost-device"
	nohostLogin    = "nohost-login"
	// nohostHangGuard ends a start that never signals READY. A passing run never reaches it.
	nohostHangGuard = 3 * time.Minute
)

// nohostCleanup keeps the real remote calls pending through READY. Gate cleanup
// deliberately detaches from daemon shutdown and uses wall-clock deadlines.
// End only these fixture waits when the test cancels the server after READY.
type nohostCleanup struct {
	hostexec.Host
	done context.Context
}

func (h nohostCleanup) call(ctx context.Context, dir string, op func(context.Context, string) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(h.done, cancel)
	defer stop()
	return op(ctx, dir)
}

func (h nohostCleanup) Stop(ctx context.Context, dir string) error {
	return h.call(ctx, dir, h.Host.Stop)
}

func (h nohostCleanup) Clear(ctx context.Context, dir string) error {
	return h.call(ctx, dir, h.Host.Clear)
}

// nohostFixture is orreryd's start over a store the test seeds, with the hosts file that names nohostRemote. Each await the
// Keeper refuses under the start context is counted in refused.
type nohostFixture struct {
	getenv func(string) string
	shell  string
	claude string
	socket string
	relay  string
	notify string
	ready  chan struct{}
	clock  *nohostClock

	mu      sync.Mutex
	refused []string
}

// newNohostFixture writes the hosts file of the fixture, opens the store that seed fills, and listens for the start's
// READY. The store is opened by the test before the start, so seed's rows are the rows the start restores.
func newNohostFixture(t *testing.T, seed func(*testing.T, *store.Store)) *nohostFixture {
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
	writeRoutingFile(t, filepath.Join(config, "orrery", "hosts.toml"), fmt.Sprintf(
		"name = %q\n\n[[hosts]]\nname = %q\naddress = %q\n",
		nohostController, nohostRemote, net.JoinHostPort(nohostRemoteIP, "1"),
	))
	st := openPaneStore(t, mustStorePath(t, getenv))
	seed(t, st)
	ready := make(chan struct{})
	notify := listenReady(t, root, ready)
	return &nohostFixture{
		getenv: getenv, shell: eventWakeShell(t), claude: eventWakeClaude(t),
		socket: filepath.Join(root, "orreryd.sock"), relay: relayFreeAddr(t), notify: notify, ready: ready,
		clock: &nohostClock{},
	}
}

// nohostClock is the clock of the nodes and holders that the start makes. Its timers do not fire until the test releases
// them, once it has checked the start: a wait that a timer bounds then ends, as it does on a clock that has run out. So
// shutdown is not held by a host that never answers, and nothing before the release is timed.
type nohostClock struct {
	mu       sync.Mutex
	released bool
	timers   []chan time.Time
}

// After returns a channel that receives once release has been called. A timer made after release receives at once.
func (c *nohostClock) After(time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	if c.released {
		ch <- time.Time{}
		return ch
	}
	c.timers = append(c.timers, ch)
	return ch
}

// release fires every timer the clock has made, and each one made after it.
func (c *nohostClock) release() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.released = true
	for _, ch := range c.timers {
		ch <- time.Time{}
	}
	c.timers = nil
}

// nohostNoTimer is the clock of the grants broker. It arms no timer, so nothing the broker asks of a host after the start
// is asked by a timer the test has not fired.
type nohostNoTimer struct{}

// After returns the stop of a timer that never fires.
func (nohostNoTimer) After(_ time.Duration, _ func()) func() bool {
	return func() bool { return true }
}

// refuse records one await the Keeper refused under the start context, as host and kind.
func (f *nohostFixture) refuse(host, kind string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refused = append(f.refused, host+" "+kind)
}

// refusals returns the awaits the Keeper refused under the start context so far.
func (f *nohostFixture) refusals() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.refused...)
}

// start runs serve in-process, as orreryd runs its sessions, and returns the function that ends its context and the
// channel serve's error comes on. Its node timers never fire, and its refusals are counted by refuse.
func (f *nohostFixture) start(t *testing.T) (func(), <-chan error) {
	t.Helper()
	opts, err := parseFlags([]string{
		"--sessions", "--session-shell", f.shell, "--claude", f.claude,
		"--socket", f.socket, "--host", nohostController, "--judge-delay", "0s",
		"--relay-listen", f.relay, "--fleet-secret", relaySecretFile(t),
	}, f.getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	opts.nodeClock = f.clock
	opts.notifySocket = f.notify
	opts.relayWhoIs = routingWhoIs{}
	opts.fleetRuntime = syntheticFleetRuntime(t)
	opts.grantAfter = nohostNoTimer{}.After
	opts.startAwait = f.refuse
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	opts.hostWrap = func(_ string, host hostexec.Host) hostexec.Host {
		return nohostCleanup{Host: host, done: ctx}
	}
	served := make(chan error, 1)
	go func() { served <- serve(ctx, opts, slog.New(slog.DiscardHandler), f.getenv) }()
	return cancel, served
}

// nohostReady waits until the start sends READY=1. A start that returns first fails the test, and so does a start that
// never signals READY before the hang guard.
func (f *nohostFixture) nohostReady(t *testing.T, served <-chan error) {
	t.Helper()
	select {
	case <-f.ready:
	case err := <-served:
		t.Fatalf("serve returned before READY: %v", err)
	case <-time.After(nohostHangGuard):
		t.Fatalf("serve did not signal READY within %s", nohostHangGuard)
	}
}

// nohostGrant stores a grant of nohostRemote's or the controller's pool, named pool, whose one member is member. The grant
// is held by client pid on clientHost, placed there or not, and is held by holder when holder is not empty.
func nohostGrant(
	t *testing.T, st *store.Store, id, host, clientHost string, placed bool, pid int, holder string,
) {
	t.Helper()
	pool := "pool-" + id
	member := "member-" + id
	pools := fmt.Sprintf(
		`[{"name":%q,"host":%q,"cap":1,"members":[%q],"wake":["/bin/true"],"wakeLimit":60000000000,`+
			`"status":["/bin/true"],"statusLimit":60000000000,"admit":["/bin/true"],"admitLimit":60000000000}]`,
		pool, host, member,
	)
	row := store.GrantRow{
		ID: id, Project: "nohost-project", Holder: holder, Host: host, ClientHost: clientHost, ClientPlaced: placed,
		ClientPID: pid, ClientStart: 1, Pools: pools,
		Members: []store.GrantMember{{Host: host, Pool: pool, Member: member}},
		Granted: time.Unix(nohostStamp, 0),
	}
	if err := st.AddGrant(t.Context(), row); err != nil {
		t.Fatalf("add grant %s: %v", id, err)
	}
}

// Invented ids of the rows nohostSeedEveryKind stores.
const (
	nohostGrantGate        = "nohost-grant-gate"
	nohostGrantCapture     = "nohost-grant-capture"
	nohostGrantNodeCheck   = "nohost-grant-nodecheck"
	nohostGrantRemoteCall  = "nohost-grant-remote-caller"
	nohostGrantOldForm     = "nohost-grant-old-form"
	nohostGateHolder       = "nohost-gate-holder"
	nohostCaptureHolder    = "nohost-capture-holder"
	nohostNodeCheckHolder  = "nohost-nodecheck-holder"
	nohostRemoteGateHolder = "nohost-remote-gate-holder"
	nohostStepLocal        = "nohost-step-local"
	nohostStepRemote       = "nohost-step-remote"
	nohostStepGated        = "nohost-step-gated"
	nohostStepGatedRemote  = "nohost-step-gated-remote"
	nohostEngineRemote     = "nohost-engine-remote"
	nohostCaptureGranted   = "nohost-capture-granted"
	nohostCaptureBare      = "nohost-capture-bare"
	nohostCaptureStep      = "nohost-capture-step"
	nohostNodeCheck        = "nohost-nodecheck"
	nohostNodeStep         = "nohost-nodecheck-step"
	nohostGatherStep       = "nohost-gather-step"
	nohostBrief            = "nohost-brief"
	nohostWardenStep       = "nohost-warden-step"
	nohostMessageSay       = "nohost-message-say"
	nohostMessageSayRemote = "nohost-message-say-remote"
)

// nohostSeedEveryKind stores one row of each kind the start restores: grants of each client kind, open steps local and
// remote, including gated ones, working engine rows on the remote host, a capture with a grant and one without, a node
// check, a gatherer with a waiting brief, a warden step, pending client messages, a due row, and a done notice of a
// remote pane.
func nohostSeedEveryKind(t *testing.T, st *store.Store) {
	t.Helper()
	nohostSeedGrants(t, st)
	nohostSeedSteps(t, st)
	nohostSeedCaptures(t, st)
	nohostSeedNodeCheck(t, st)
	nohostSeedGatherer(t, st)
	nohostSeedWarden(t, st)
	nohostSeedMessages(t, st)
	nohostSeedDone(t, st)
}

// nohostSeedGrants stores a grant of each client kind: a gate's, a capture's, a node check's, a remote caller's, and an
// old-form row that names no client host.
func nohostSeedGrants(t *testing.T, st *store.Store) {
	t.Helper()
	nohostGrant(t, st, nohostGrantGate, nohostController, nohostController, true, 4401, nohostGateHolder)
	nohostGrant(t, st, nohostGrantCapture, nohostRemote, nohostRemote, true, 4402, nohostCaptureHolder)
	nohostGrant(t, st, nohostGrantNodeCheck, nohostController, nohostController, true, 4403, nohostNodeCheckHolder)
	nohostGrant(t, st, nohostGrantRemoteCall, nohostRemote, nohostRemote, true, 4404, "")
	nohostGrant(t, st, nohostGrantOldForm, nohostRemote, "", false, 4405, "")
}

// nohostSeedSteps stores an open step on each host, and a gated step on each host with its gate grant and holder. The
// local step's usage limit is first stored with a past reset, which stores the step's due row. The limit is then moved to
// a later reset, so the due row is stale: its resume is refused by the step's loop, which holds no host call, rather than
// resumed through the controller's host, which nothing answers in this test.
func nohostSeedSteps(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	stamp := time.Unix(nohostStamp, 0)
	open := func(id, host string) store.EngineOp {
		return store.StepAdd{
			ID: id, Agent: "implementer", Prompt: "synthetic step " + id, Workspace: nohostRepo, Revision: nohostRev,
			ReadOnly: true, Host: host,
		}
	}
	gated := func(id, host string) store.EngineOp {
		return store.StepAdd{
			ID: id, Agent: "implementer", Prompt: "synthetic gated step " + id,
			Workspace: nohostRepo, Revision: nohostRev,
			ReadOnly: true, Host: host, GateName: "check", Gate: []string{"just", "check"},
		}
	}
	if err := st.ApplyEngine(ctx, []store.EngineOp{
		open(nohostStepLocal, nohostController),
		open(nohostStepRemote, nohostRemote),
		gated(nohostStepGated, nohostController),
		gated(nohostStepGatedRemote, nohostRemote),
		store.StepGate{ID: nohostStepGated, Grant: nohostGrantGate, Holder: nohostGateHolder, Round: 1},
		store.StepGate{
			ID:     nohostStepGatedRemote,
			Grant:  nohostGrantRemoteCall,
			Holder: nohostRemoteGateHolder,
			Round:  1,
		},
		store.StepLoop{
			ID: nohostStepLocal, Round: 1, Limited: true, LimitKind: "usage",
			LimitResets: time.Unix(nohostDueStamp, 0),
		},
		store.StepLoop{
			ID: nohostStepLocal, Round: 1, Limited: true, LimitKind: "usage",
			LimitResets: time.Unix(nohostStamp+3600, 0),
		},
	}, stamp); err != nil {
		t.Fatalf("add the open steps: %v", err)
	}
	if err := st.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: nohostEngineRemote, Dir: nohostRepo, State: "working", Host: nohostRemote},
	}, stamp); err != nil {
		t.Fatalf("add the working engine row on %s: %v", nohostRemote, err)
	}
}

// nohostSeedCaptures stores a running capture of the remote host with a grant, and one without.
func nohostSeedCaptures(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	stamp := time.Unix(nohostStamp, 0)
	for _, id := range []string{nohostCaptureGranted, nohostCaptureBare} {
		if err := st.AddCapture(ctx, store.Capture{
			ID: id, Epic: nohostEpic, Repository: nohostRepo, Step: nohostCaptureStep, Role: "check", Runner: "test",
			Host: nohostRemote, Commit: nohostRev, Argv: []string{"just", "check"}, Limit: int64(time.Minute),
			Created: stamp,
		}); err != nil {
			t.Fatalf("add capture %s: %v", id, err)
		}
	}
	if err := st.SetCaptureGrant(
		ctx,
		nohostCaptureGranted,
		nohostGrantCapture,
		nohostCaptureHolder,
		stamp,
	); err != nil {
		t.Fatalf("grant capture %s: %v", nohostCaptureGranted, err)
	}
}

// nohostSeedNodeCheck stores a running node check with its grant and holder.
func nohostSeedNodeCheck(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	stamp := time.Unix(nohostStamp, 0)
	if err := st.AddNodeCheck(ctx, store.NodeCheck{
		ID: nohostNodeCheck, Epic: nohostEpic, Step: nohostNodeStep, Path: "plan/S1/check", Revision: nohostRev,
		Argv: []string{"just", "check"}, Limit: int64(time.Minute), Created: stamp,
	}, stamp); err != nil {
		t.Fatalf("add node check: %v", err)
	}
	if err := st.SetNodeCheckGrant(ctx, nohostNodeCheck, nohostGrantNodeCheck, nohostNodeCheckHolder); err != nil {
		t.Fatalf("grant node check: %v", err)
	}
}

// nohostSeedGatherer stores the epic, a running gatherer on its step, and a brief of the epic that waits for the gatherer.
func nohostSeedGatherer(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	stamp := time.Unix(nohostStamp, 0)
	if err := st.CreateEpic(ctx, store.ChangeRow{
		ID:          nohostEpic,
		Repository:  nohostRepo,
		Title:       "Synthetic epic",
		Approved:    "approved text",
		Intent:      "synthetic intent",
		Care:        "serious",
		Approach:    "synthetic approach",
		ReleaseThen: "release it",
		Checks:      "just check",
		Phase:       "accepted",
		Created:     stamp,
		Changed:     stamp,
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: "the synthetic run", Evidence: "await test", Kind: "test"},
		},
	}); err != nil {
		t.Fatalf("create epic: %v", err)
	}
	if err := st.ApplyEngine(ctx, []store.EngineOp{store.StepAdd{
		ID: nohostGatherStep, Agent: "evidence-gatherer", Workspace: nohostRepo, Revision: nohostRev, ReadOnly: true,
		Epic: nohostEpic, Task: "evidence-gatherer",
	}}, stamp); err != nil {
		t.Fatalf("add the gatherer step: %v", err)
	}
	if _, err := st.StartEvidenceGatherer(ctx, nohostEpic, nohostGatherStep, stamp); err != nil {
		t.Fatalf("start the gatherer: %v", err)
	}
	if err := st.AddEvidenceRun(ctx, store.EvidenceRun{
		ID: nohostBrief, Epic: nohostEpic, Item: "R1", Revision: nohostRev, Phase: evidence.PhaseGreen,
		Source: evidence.SourceCaptured,
		Spec: evidence.Item{
			Conclusion: "the synthetic run is taken up",
			Judge:      "judge the synthetic result",
		},
		Created: stamp,
	}); err != nil {
		t.Fatalf("add the brief: %v", err)
	}
}

// nohostSeedWarden stores a warden step on the controller, for the remote host.
func nohostSeedWarden(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{store.StepAdd{
		ID: nohostWardenStep, Agent: "warden", Workspace: nohostRepo, ReadOnly: true, Task: "warden:" + nohostRemote,
		Host: nohostController, Unjudged: true,
	}}, time.Unix(nohostStamp, 0)); err != nil {
		t.Fatalf("add the warden step: %v", err)
	}
}

// nohostSeedMessages stores two pending client messages of the device: one to a session of the remote host, and one to
// a session of the controller. Neither is told to the device.
func nohostSeedMessages(t *testing.T, st *store.Store) {
	t.Helper()
	if _, err := st.RegisterDevice(
		t.Context(),
		nohostDevice,
		nohostLogin,
		"web",
		"laptop",
		time.Unix(nohostStamp, 0),
	); err != nil {
		t.Fatalf("register device %s: %v", nohostDevice, err)
	}
	messages := []store.ClientMessage{
		{ID: nohostMessageSay, DeviceSeq: 1, Target: "session:" + nohostEngineRemote},
		{ID: nohostMessageSayRemote, DeviceSeq: 2, Target: "session:" + nohostStepRemote},
	}
	for _, message := range messages {
		message.Device = nohostDevice
		message.Kind = "say"
		message.Body = []byte(`{"say":{"text":"synthetic words"}}`)
		message.Received = nohostStamp
		message.State = "sent"
		message.StateAt = nohostStamp
		message.Queued = true
		if _, _, err := st.StoreClientMessage(t.Context(), message); err != nil {
			t.Fatalf("store message %s: %v", message.ID, err)
		}
	}
}

// nohostSeedDone stores a done notice of a pane of nohostRemote, and the host's heartbeat that holds the pane, so the notice
// restores with its judge, which reads the pane's directory through the host's files.
func nohostSeedDone(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	heartbeat := &fleetv1.Heartbeat{Panes: []*fleetv1.HostPane{{
		Pane: &orreryv1.Pane{
			Id: nohostPane, OrreryId: "nohost-pane-id", Session: "nohost-session", Cwd: nohostRepo,
			State: string(protocol.StateDone), Changed: nohostStamp - 10,
		},
	}}}
	raw, err := proto.Marshal(heartbeat)
	if err != nil {
		t.Fatalf("encode the heartbeat of %s: %v", nohostRemote, err)
	}
	if err := st.SaveHeartbeat(
		ctx, nohostRemote, time.Unix(nohostStamp-10, 0), raw, nil, time.Unix(nohostStamp, 0),
	); err != nil {
		t.Fatalf("save the heartbeat of %s: %v", nohostRemote, err)
	}
	transition := daemon.Transition{
		PaneID: nohostPane, Host: nohostRemote, From: protocol.StateWorking, To: protocol.StateDone, Cwd: nohostRepo,
	}
	row := store.NoticeRow{
		ID: 1, Host: nohostRemote, Pane: nohostPane, State: string(protocol.StateDone), Time: nohostStamp,
		Phase: "deciding", SourceKind: paneSourceKind, Source: sourceOf(t, transition),
	}
	if err := st.PutNotice(ctx, row); err != nil {
		t.Fatalf("put the done notice: %v", err)
	}
}

// TestStartAwaitsNoHostReadyWithEveryRestorableKind checks that orreryd's start signals READY with every restorable kind
// stored and a remote host whose node never takes, and that the start awaits no host on the way: the Keeper refuses none
// of the awaits the start makes under its context.
func TestStartAwaitsNoHostReadyWithEveryRestorableKind(t *testing.T) {
	f := newNohostFixture(t, nohostSeedEveryKind)
	cancel, served := f.start(t)
	f.nohostReady(t, served)
	if got := f.refusals(); len(got) != 0 {
		t.Fatalf("the start awaited %d host(s) under its context before READY, want none: %v", len(got), got)
	}
	// The waits that the clock bounds end now, so shutdown is not held by a host that never answers.
	f.clock.release()
	cancel()
	if err := <-served; err != nil {
		t.Fatalf("serve: %v", err)
	}
}
