package main

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// Synthetic names and values only. The controller runs two epics on its own repositories, so their host work reaches
// the controller's own host. Each remote host runs one epic over one synthetic repository that no host holds, so its
// host work reaches only that host, and that host's fake agent decides whether it answers.
const (
	passWiringController  = "synthetic-controller-host"
	passWiringHeard       = "synthetic-heard-host"
	passWiringBehind      = "synthetic-behind-host"
	passWiringSilent      = "synthetic-silent-host"
	passWiringRemote      = "/work/synthetic-remote-repo"
	passWiringBase        = "1111111111111111111111111111111111111111"
	passWiringStamp       = 1_800_000_000
	passWiringControllers = 2
	// passWiringGuardLine is the message orreryd logs for each host call the interpreter's pass makes (guardPassHosts).
	passWiringGuardLine = "host call made in the interpreter pass"
	// passBehindProtocol is the fleet protocol of the behind host's agent, which is not the controller's.
	passBehindProtocol = fleetctl.ProtocolVersion - 1
)

// passTake is a fake host agent's Take. It holds each Work it is sent until startAnswering, which makes it answer each
// Work it holds and each Work sent after that. answer gives the Result of a Work, or nil to leave the Work unanswered.
type passTake struct {
	t       *testing.T
	answer  func(*fleetv1.Work) *fleetv1.Result
	keeper  *fleetctl.Keeper
	host    string
	replies *sync.WaitGroup
	cancel  context.CancelFunc
	done    chan error

	mu        sync.Mutex
	answering bool
	held      []*fleetv1.Work
}

// startPassTake runs a Take of host on its own goroutine, and returns it. Each reply the Take makes is added to
// replies, which the test waits on.
func startPassTake(
	t *testing.T, keeper *fleetctl.Keeper, host string, answer func(*fleetv1.Work) *fleetv1.Result,
	replies *sync.WaitGroup,
) *passTake {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	take := &passTake{
		t: t, answer: answer, keeper: keeper, host: host, replies: replies, cancel: cancel,
		done: make(chan error, 1),
	}
	go func() {
		take.done <- keeper.Take(ctx, host, func(resp *fleetv1.TakeResponse) error {
			work := resp.GetWork()
			take.mu.Lock()
			if !take.answering {
				take.held = append(take.held, work)
				take.mu.Unlock()
				return nil
			}
			take.mu.Unlock()
			take.reply(ctx, work)
			return nil
		})
	}()
	return take
}

// startAnswering makes the Take answer the Works it holds, and each Work sent after that, with its answer.
func (take *passTake) startAnswering(ctx context.Context) {
	take.mu.Lock()
	take.answering = true
	held := take.held
	take.held = nil
	take.mu.Unlock()
	for _, work := range held {
		take.reply(ctx, work)
	}
}

// reply reports the answer to work from the Take's host to the Keeper, on a goroutine of its own, when the answer is
// not nil.
func (take *passTake) reply(ctx context.Context, work *fleetv1.Work) {
	result := take.answer(work)
	if result == nil {
		return
	}
	take.replies.Add(1)
	go func() {
		defer take.replies.Done()
		if err := reportPassResult(ctx, take.keeper, take.host, result); err != nil {
			take.t.Errorf("report the result of %s: %v", take.host, err)
		}
	}()
}

// passGitAnswer is the Result of a git Work, answered with no output. Any other Work is left unanswered.
func passGitAnswer(work *fleetv1.Work) *fleetv1.Result {
	if work.GetGit() == nil {
		return nil
	}
	return &fleetv1.Result{Id: work.GetId(), Ok: true, Answer: &fleetv1.Result_Git{
		Git: &fleetv1.GitAnswer{Started: true},
	}}
}

// reportPassResult reports result from host to keeper.
func reportPassResult(ctx context.Context, keeper *fleetctl.Keeper, host string, result *fleetv1.Result) error {
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Result{Result: result}}
	if _, err := keeper.Report(ctx, host, req); err != nil {
		return fmt.Errorf("report result of %s: %w", host, err)
	}
	return nil
}

// reportPassHeartbeat reports a heartbeat that speaks protocol from host to keeper, so the host is heard at the
// Keeper's time, and is behind when protocol is not the controller's.
func reportPassHeartbeat(t *testing.T, keeper *fleetctl.Keeper, host string, protocol uint32) {
	t.Helper()
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Heartbeat{
		Heartbeat: &fleetv1.Heartbeat{Protocol: protocol},
	}}
	if _, err := keeper.Report(t.Context(), host, req); err != nil {
		t.Fatalf("report the heartbeat of %s: %v", host, err)
	}
}

// passCallRecorder records the host calls the interpreter's pass makes. It is the hostWrap seam, so it wraps each host
// inside the guard, and it reads hostexec.InPass itself, so it sees a pass call whether or not the guard logs it.
type passCallRecorder struct {
	mu    sync.Mutex
	calls []string
}

// wrap returns host, which records each call a method of it makes on the pass under name, as "name op".
func (rec *passCallRecorder) wrap(name string, host hostexec.Host) hostexec.Host {
	return recordedHost{Host: host, name: name, rec: rec}
}

// note records op of host name when ctx is the pass's.
func (rec *passCallRecorder) note(ctx context.Context, name, op string) {
	if !hostexec.InPass(ctx) {
		return
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	rec.calls = append(rec.calls, name+" "+op)
}

// seen returns the host calls recorded so far.
func (rec *passCallRecorder) seen() []string {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return slices.Clone(rec.calls)
}

// recordedHost is a hostexec.Host that records each method taking a ctx on the pass with rec, then delegates to the
// embedded Host. The methods that take no ctx cannot be a call of the pass, so the embedded Host serves them.
type recordedHost struct {
	hostexec.Host
	name string
	rec  *passCallRecorder
}

// The methods below each record their op on the pass, then delegate to the embedded Host.

func (h recordedHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	h.rec.note(ctx, h.name, "Git")
	return h.Host.Git(ctx, call)
}

func (h recordedHost) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	h.rec.note(ctx, h.name, "Command")
	return h.Host.Command(ctx, call)
}

func (h recordedHost) ReadFile(ctx context.Context, path string) ([]byte, error) {
	h.rec.note(ctx, h.name, "ReadFile")
	return h.Host.ReadFile(ctx, path)
}

func (h recordedHost) ReadRooted(ctx context.Context, root, name string) ([]byte, error) {
	h.rec.note(ctx, h.name, "ReadRooted")
	return h.Host.ReadRooted(ctx, root, name)
}

func (h recordedHost) Stat(ctx context.Context, path string) (fs.FileInfo, error) {
	h.rec.note(ctx, h.name, "Stat")
	return h.Host.Stat(ctx, path)
}

func (h recordedHost) Lstat(ctx context.Context, path string) (fs.FileInfo, error) {
	h.rec.note(ctx, h.name, "Lstat")
	return h.Host.Lstat(ctx, path)
}

func (h recordedHost) ReadDir(ctx context.Context, path string) ([]fs.DirEntry, error) {
	h.rec.note(ctx, h.name, "ReadDir")
	return h.Host.ReadDir(ctx, path)
}

func (h recordedHost) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	h.rec.note(ctx, h.name, "WriteFile")
	return h.Host.WriteFile(ctx, path, data, perm)
}

func (h recordedHost) Symlink(ctx context.Context, target, link string) error {
	h.rec.note(ctx, h.name, "Symlink")
	return h.Host.Symlink(ctx, target, link)
}

func (h recordedHost) MkdirTemp(ctx context.Context, dir, pattern string) (string, error) {
	h.rec.note(ctx, h.name, "MkdirTemp")
	return h.Host.MkdirTemp(ctx, dir, pattern)
}

func (h recordedHost) MkdirAll(ctx context.Context, path string, perm fs.FileMode) error {
	h.rec.note(ctx, h.name, "MkdirAll")
	return h.Host.MkdirAll(ctx, path, perm)
}

func (h recordedHost) Remove(ctx context.Context, path string) error {
	h.rec.note(ctx, h.name, "Remove")
	return h.Host.Remove(ctx, path)
}

func (h recordedHost) RemoveAll(ctx context.Context, path string) error {
	h.rec.note(ctx, h.name, "RemoveAll")
	return h.Host.RemoveAll(ctx, path)
}

func (h recordedHost) EvalSymlinks(ctx context.Context, path string) (string, error) {
	h.rec.note(ctx, h.name, "EvalSymlinks")
	return h.Host.EvalSymlinks(ctx, path)
}

func (h recordedHost) Launch(ctx context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	h.rec.note(ctx, h.name, "Launch")
	return h.Host.Launch(ctx, cfg)
}

func (h recordedHost) Reattach(ctx context.Context, dir, scope string) (hostexec.Held, error) {
	h.rec.note(ctx, h.name, "Reattach")
	return h.Host.Reattach(ctx, dir, scope)
}

func (h recordedHost) Stop(ctx context.Context, dir string) error {
	h.rec.note(ctx, h.name, "Stop")
	return h.Host.Stop(ctx, dir)
}

func (h recordedHost) Clear(ctx context.Context, dir string) error {
	h.rec.note(ctx, h.name, "Clear")
	return h.Host.Clear(ctx, dir)
}

// passRig is orreryd as orreryd runs it: a --sessions host over a store, with a real Keeper that has three fake hosts
// behind it. controllers are the controller's epics, and remotes maps each remote host to the epic it runs. takes
// holds each fake host's Take that the test opened. recorder records the pass's host calls, and host is the session
// host startSessions returned.
type passRig struct {
	st          *store.Store
	storePath   string
	keeper      *fleetctl.Keeper
	logs        *logBuffer
	controllers []string
	remotes     map[string]string
	takes       map[string]*passTake
	replies     *sync.WaitGroup
	recorder    *passCallRecorder
	host        *sessionHost
	// wake is what the rig's waits block on: the store's epic writes and the host drives send to it (see passWake).
	wake chan struct{}
	// stop stops host once, so a test may stop it before the rig's cleanup does.
	stop func() error
}

// startPassRig stores the controller's epics and the remote hosts' epics, puts the three fake hosts behind a real
// Keeper, and starts the controller over them. Its clock never fires, so no host goes silent and no timer runs in the
// test.
func startPassRig(t *testing.T) *passRig {
	t.Helper()
	state, config := t.TempDir(), t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": state, "XDG_CONFIG_HOME": config}
	getenv := func(key string) string { return env[key] }
	remoteNames := []string{passWiringHeard, passWiringBehind, passWiringSilent}
	hostsFile := fmt.Sprintf("name = %q\n", passWiringController)
	for _, name := range remoteNames {
		hostsFile += fmt.Sprintf("\n[[hosts]]\nname = %q\naddress = %q\n", name, name+".example.net:7443")
	}
	writeRoutingFile(t, filepath.Join(config, "orrery", "hosts.toml"), hostsFile)
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	st := openPaneStore(t, path)
	clock := newRestartClock(make(chan struct{}, 1))
	keeper := fleetctl.New(fleetctl.Config{
		Store: st, Hosts: append([]string{passWiringController}, remoteNames...), Now: routingNow, After: clock.After,
		Logger: slog.New(slog.DiscardHandler),
	})
	rig := &passRig{
		st: st, storePath: path, keeper: keeper, logs: &logBuffer{}, remotes: map[string]string{},
		takes: map[string]*passTake{}, replies: &sync.WaitGroup{}, recorder: &passCallRecorder{},
	}

	created := time.Unix(passWiringStamp, 0)
	for i := range passWiringControllers {
		repo, base := buildWiringRepo(t)
		id := fmt.Sprintf("orrery-9a8b7c6/pass-controller-%d", i+1)
		createPassEpic(t, st, id, passWiringController, repo, base, created)
		rig.controllers = append(rig.controllers, id)
	}
	for _, name := range remoteNames {
		id := "orrery-9a8b7c6/pass-" + name
		createPassEpic(t, st, id, name, passWiringRemote, passWiringBase, created)
		rig.remotes[name] = id
	}

	opts := options{
		socket:    filepath.Join(t.TempDir(), "orreryd.sock"),
		nodeClock: clock,
		fleet:     &enginehost.Fleet{Router: &recordingRouter{}, Keeper: keeper, Work: keeper},
		hostWrap:  rig.recorder.wrap,
	}
	rig.wake = passWake(t, st, &opts)
	reportHeartbeat(t, keeper, passWiringController)
	runNodeOn(t, keeper, passWiringController, opts, getenv)
	logger := slog.New(slog.NewTextHandler(rig.logs, nil))
	host, err := startSessions(t.Context(), opts, passWiringController, st, &recordingRouter{}, logger, getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	rig.host = host
	rig.stop = sync.OnceValue(host.stop)

	// The fake hosts come up once the controller runs, as a host does: each reports its heartbeat and opens its Take
	// then. A host the controller has not heard is not reconciled at startup, so startup does not wait on any of them.
	// The heard host is heard but has no open Take. The behind host has an open Take, but reports a protocol behind the
	// controller's. The silent host has an open Take, and never answers a git.
	reportPassHeartbeat(t, keeper, passWiringHeard, fleetctl.ProtocolVersion)
	reportPassHeartbeat(t, keeper, passWiringBehind, passBehindProtocol)
	rig.takes[passWiringBehind] = startPassTake(t, keeper, passWiringBehind, passGitAnswer, rig.replies)
	rig.takes[passWiringBehind].startAnswering(t.Context())
	reportPassHeartbeat(t, keeper, passWiringSilent, fleetctl.ProtocolVersion)
	rig.takes[passWiringSilent] = startPassTake(t, keeper, passWiringSilent, passGitAnswer, rig.replies)
	t.Cleanup(func() {
		for _, take := range rig.takes {
			take.cancel()
			if err := <-take.done; err != nil {
				t.Errorf("Take returned %v, want nil", err)
			}
		}
		rig.replies.Wait()
		if err := rig.stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	})
	return rig
}

// createPassEpic stores the accepted epic id on host, over repo at base, with one requirement, so its flow starts.
func createPassEpic(t *testing.T, st *store.Store, id, host, repo, base string, created time.Time) {
	t.Helper()
	if err := st.CreateEpic(t.Context(), store.ChangeRow{
		ID:          id,
		Host:        host,
		Repository:  repo,
		Base:        base,
		Title:       "Run the flow",
		Approved:    "approved text",
		Intent:      "plan the next tasks",
		Care:        "serious",
		Approach:    "one planner turn",
		ReleaseThen: "release it",
		Checks:      "just check",
		Phase:       "accepted",
		Created:     created,
		Changed:     created,
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: "the flow runs", Evidence: "wiring test", Kind: "test"},
		},
	}); err != nil {
		t.Fatalf("create epic %s: %v", id, err)
	}
}

// passState is what the test reads of an epic: its row, its open host call, if it has one, and its node runs.
type passState struct {
	row  store.ChangeRow
	call store.HostCall
	open bool
	runs []store.NodeRun
}

// state reads epic id as the test sees it.
func (rig *passRig) state(t *testing.T, id string) passState {
	t.Helper()
	ctx := t.Context()
	row, err := rig.st.Epic(ctx, id)
	if err != nil {
		t.Fatalf("read epic %s: %v", id, err)
	}
	call, open, err := rig.st.OpenHostCall(ctx, id)
	if err != nil {
		t.Fatalf("read the open host call of %s: %v", id, err)
	}
	runs, err := rig.st.NodeRuns(ctx, id)
	if err != nil {
		t.Fatalf("read node runs of %s: %v", id, err)
	}
	return passState{row: row, call: call, open: open, runs: runs}
}

// callOutcome returns the outcome of call seq of epic, or "" while the call is under way.
func (rig *passRig) callOutcome(t *testing.T, epic string, seq int64) string {
	t.Helper()
	db, err := store.OpenReadPool(t.Context(), rig.storePath)
	if err != nil {
		t.Fatalf("open store file: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store file: %v", err)
		}
	}()
	var outcome sql.NullString
	const query = "SELECT outcome FROM epic_host_calls WHERE epic = $1 AND seq = $2"
	if err = db.QueryRowContext(t.Context(), query, epic, seq).Scan(&outcome); err != nil {
		t.Fatalf("read call %d of %s: %v", seq, epic, err)
	}
	return outcome.String
}

// passWake returns the wake a pass wait blocks on: a channel of one, which each signal sends to without blocking, so a
// signal that comes while one is pending is the same wake. The store's epics-changed listener sends to it on each write
// that moves an epic, and opts' driveListener sends to it on each host drive's start and end, so each change a wait
// reads is signaled. The listener stops at the test's cleanup.
func passWake(t *testing.T, st *store.Store, opts *options) chan struct{} {
	t.Helper()
	wake := make(chan struct{}, 1)
	signal := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	t.Cleanup(st.ListenEpicsChanged(func([]string) { signal() }))
	opts.driveListener = func(interpret.DriveEvent) { signal() }
	return wake
}

// awaitPassWiring waits until ok holds, as awaitSignal does on rig's wake. When the test's guard fires first, it fails
// the test, naming what it waited on and each epic's state.
func awaitPassWiring(t *testing.T, rig *passRig, what string, ok func() bool) {
	t.Helper()
	guard, stop := waittest.Guard(t)
	defer stop()
	if !awaitSignal(rig.wake, guard, ok) {
		t.Fatal(rig.waitFailure(t, what))
	}
}

// awaitSignal reads ok at once, then once per receive from wake, and returns true as soon as ok holds. It blocks
// between reads, on wake or on guard, so it reads nothing on a clock. It returns false when guard fires first, since
// the signal the wait is on did not come.
func awaitSignal(wake <-chan struct{}, guard <-chan time.Time, ok func() bool) bool {
	for !ok() {
		select {
		case <-wake:
		case <-guard:
			return false
		}
	}
	return true
}

// waitFailure is the failure of a wait whose guard fired: what it waited on, then the state of each controller epic and
// each remote epic.
func (rig *passRig) waitFailure(t *testing.T, what string) string {
	t.Helper()
	states := make([]string, 0, len(rig.controllers)+len(rig.remotes))
	for _, id := range rig.controllers {
		states = append(states, rig.epicState(t, id))
	}
	for _, host := range slices.Sorted(maps.Keys(rig.remotes)) {
		states = append(states, rig.epicState(t, rig.remotes[host]))
	}
	return fmt.Sprintf("%s never happened: the guard fired before its signal came; epics: %s",
		what, strings.Join(states, "; "))
}

// epicState describes epic id as the store holds it: its phase, its park, its open host call and its node runs.
func (rig *passRig) epicState(t *testing.T, id string) string {
	t.Helper()
	s := rig.state(t, id)
	call := "none"
	if s.open {
		call = fmt.Sprintf("%d %s on %s", s.call.Seq, s.call.Call, s.call.Host)
	}
	runs := make([]string, 0, len(s.runs))
	for _, run := range s.runs {
		runs = append(runs, fmt.Sprintf("%s %s %s", run.Path, run.State, run.Outcome))
	}
	return fmt.Sprintf("%s phase=%s park=%q open_call=%s runs=[%s]",
		id, s.row.Phase, s.row.Parked, call, strings.Join(runs, ", "))
}

// waiting reports whether every controller epic has been passed to its planner park, and every remote epic waits on its
// open host call.
func (rig *passRig) waiting(t *testing.T) bool {
	t.Helper()
	for _, id := range rig.controllers {
		if rig.state(t, id).row.Parked == "" {
			return false
		}
	}
	for _, id := range rig.remotes {
		if !rig.state(t, id).open {
			return false
		}
	}
	return true
}

// passCalls returns the log lines of the host calls the pass made, which guardPassHosts logs.
func (rig *passRig) passCalls() []string {
	var calls []string
	for _, line := range strings.Split(rig.logs.String(), "\n") {
		if strings.Contains(line, passWiringGuardLine) {
			calls = append(calls, line)
		}
	}
	return calls
}

// assertNoPassCall fails the test for each host call the pass made, as the recorder saw it and as the guard logged it.
func (rig *passRig) assertNoPassCall(t *testing.T) {
	t.Helper()
	if calls := rig.recorder.seen(); len(calls) != 0 {
		t.Errorf("the pass made host calls, the recorder saw %q", calls)
	}
	if calls := rig.passCalls(); len(calls) != 0 {
		t.Errorf("the pass made host calls, the guard logged %q", calls)
	}
}

// hostEnded waits until the host call seq of epic ends, and returns its outcome.
func (rig *passRig) hostEnded(t *testing.T, epic string, seq int64) string {
	t.Helper()
	what := fmt.Sprintf("host call %d of %s to end", seq, epic)
	awaitPassWiring(t, rig, what, func() bool { return rig.callOutcome(t, epic, seq) != "" })
	return rig.callOutcome(t, epic, seq)
}

// passedRun reports whether the node run at path of runs ended passed.
func passedRun(runs []store.NodeRun, path string) bool {
	for _, run := range runs {
		if run.Path == path && run.State == store.NodeEnded && run.Outcome == "passed" {
			return true
		}
	}
	return false
}

// TestPassNoHostCallWired checks that the interpreter's pass makes no host call, as orreryd wires it. The Hosts of
// the interpreter, its builder, steps, planner, reviewers, evidence and node checks are wrapped with
// hostexec.GuardPass, which logs each host call a pass makes, and the test's own recorder sees each one too. Three fake
// hosts sit behind a real Keeper: one is heard with no open Take, one reports a protocol behind the controller's, and
// one has an open Take that never answers a git. Each waits on its own host call without a pass call, the controller's
// epics advance in the same passes, and each host call runs its epic on once it completes. The last subtest makes a
// call of the pass through the Hosts the components are given, which both the guard and the recorder must report.
// Serial: its subtests run in order on one rig, and the tparallel lint refuses a parallel test with serial subtests.
func TestPassNoHostCallWired(t *testing.T) {
	rig := startPassRig(t)

	t.Run("no_call_from_the_pass", func(t *testing.T) {
		awaitPassWiring(t, rig, "each controller epic to park and each remote epic to wait on its host call",
			func() bool { return rig.waiting(t) })
		rig.assertNoPassCall(t)
	})

	t.Run("other_epics_advance", func(t *testing.T) {
		advanced := 0
		for _, id := range rig.controllers {
			s := rig.state(t, id)
			if s.row.Parked != "" && passedRun(s.runs, "red") && passedRun(s.runs, "cost") {
				advanced++
			}
		}
		if advanced != len(rig.controllers) {
			t.Errorf("%d of %d controller epics advanced past their cost run, want all of them", advanced,
				len(rig.controllers))
		}
		for name, id := range rig.remotes {
			if !rig.state(t, id).open {
				t.Errorf("host %s has no open host call while the controller's epics advance", name)
			}
		}
	})

	t.Run("each_waiting_epic_records_its_host_call", func(t *testing.T) {
		for name, id := range rig.remotes {
			s := rig.state(t, id)
			if !s.open || s.call.Host != name || !strings.HasPrefix(s.call.Call, "work") {
				t.Errorf("epic %s open host call = %+v (open %v), want an open work call naming %s",
					id, s.call, s.open, name)
			}
			if s.row.Parked != "" || s.row.Phase == store.PhaseStopped {
				t.Errorf("epic %s parked %q in phase %q, want it waiting on its call", id, s.row.Parked, s.row.Phase)
			}
			for _, run := range s.runs {
				if run.Outcome == "failed" {
					t.Errorf("epic %s node run %s failed, want no step failure", id, run.Path)
				}
			}
		}
	})

	t.Run("runs_on_when_the_call_completes", func(t *testing.T) {
		// Each waiting call is read open before the trigger that sends it, since the trigger can end the call at once.
		// Opening the heard host's Take sends its waiting call, which the fake agent answers.
		heard := rig.openCall(t, passWiringHeard)
		rig.takes[passWiringHeard] = startPassTake(t, rig.keeper, passWiringHeard, passGitAnswer, rig.replies)
		rig.takes[passWiringHeard].startAnswering(t.Context())
		rig.runsOn(t, passWiringHeard, heard)

		// The behind host's agent reports the controller's protocol, so its waiting call is sent and answered.
		behind := rig.openCall(t, passWiringBehind)
		reportPassHeartbeat(t, rig.keeper, passWiringBehind, fleetctl.ProtocolVersion)
		rig.runsOn(t, passWiringBehind, behind)

		// The silent host answers the git it was sent, and so ends its call.
		silent := rig.openCall(t, passWiringSilent)
		rig.takes[passWiringSilent].startAnswering(t.Context())
		rig.runsOn(t, passWiringSilent, silent)

		rig.assertNoPassCall(t)
	})

	t.Run("guard_reports_a_pass_call", func(t *testing.T) {
		// The Hosts startSessions gave its components resolves the controller's host. A Stat on a context marked as the
		// pass's is a host call of the pass, so the guard's log line names the host and op, and the recorder sees it.
		h, err := rig.host.passHosts.Host(passWiringController)
		if err != nil {
			t.Fatalf("resolve host %s: %v", passWiringController, err)
		}
		if _, err := h.Stat(hostexec.WithPass(t.Context()), t.TempDir()); err != nil {
			t.Fatalf("stat on the pass: %v", err)
		}
		if want := passWiringController + " Stat"; !slices.Contains(rig.recorder.seen(), want) {
			t.Errorf("the recorder saw %q, want it to see %q", rig.recorder.seen(), want)
		}
		logged := "host=" + passWiringController + " op=Stat"
		if !slices.ContainsFunc(rig.passCalls(), func(line string) bool { return strings.Contains(line, logged) }) {
			t.Errorf("the guard logged %q, want a line naming %q", rig.passCalls(), logged)
		}
	})
}

// openCall returns the open host call of host's epic. The test reads it before it triggers the call, so the call is the
// one the trigger ends.
func (rig *passRig) openCall(t *testing.T, host string) store.HostCall {
	t.Helper()
	epic := rig.remotes[host]
	s := rig.state(t, epic)
	if !s.open {
		t.Fatalf("epic %s has no open host call before its host's trigger", epic)
	}
	return s.call
}

// runsOn waits for call, the open host call of host's epic that the test read before its trigger, to end, which must
// end done, and for the epic to run on past the call: its cost run, which the call's prepare belongs to, ends passed.
func (rig *passRig) runsOn(t *testing.T, host string, call store.HostCall) {
	t.Helper()
	epic := rig.remotes[host]
	if outcome := rig.hostEnded(t, epic, call.Seq); outcome != store.HostCallDone {
		t.Errorf("host call %d of %s ended %q, want done", call.Seq, epic, outcome)
	}
	what := fmt.Sprintf("the cost run of %s to pass", epic)
	awaitPassWiring(t, rig, what, func() bool { return passedRun(rig.state(t, epic).runs, "cost") })
}
