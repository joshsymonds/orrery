package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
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
	if err := keeper.Report(ctx, host, req); err != nil {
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
	if err := keeper.Report(t.Context(), host, req); err != nil {
		t.Fatalf("report the heartbeat of %s: %v", host, err)
	}
}

// passRig is orreryd as orreryd runs it: a --sessions host over a store, with a real Keeper that has three fake hosts
// behind it. controllers are the controller's epics, and remotes maps each remote host to the epic it runs. takes
// holds each fake host's Take that the test opened.
type passRig struct {
	st          *store.Store
	storePath   string
	keeper      *fleetctl.Keeper
	logs        *logBuffer
	controllers []string
	remotes     map[string]string
	takes       map[string]*passTake
	replies     *sync.WaitGroup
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
		Store: st, Hosts: remoteNames, Now: routingNow, After: clock.After, Logger: slog.New(slog.DiscardHandler),
	})
	rig := &passRig{
		st: st, storePath: path, keeper: keeper, logs: &logBuffer{}, remotes: map[string]string{},
		takes: map[string]*passTake{}, replies: &sync.WaitGroup{},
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
	}
	logger := slog.New(slog.NewTextHandler(rig.logs, nil))
	host, err := startSessions(t.Context(), opts, passWiringController, st, &recordingRouter{}, nil, logger, getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}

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
		if err := host.stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	})
	return rig
}

// createPassEpic stores the accepted epic id on host, over repo at base, with one requirement, so its flow starts.
func createPassEpic(t *testing.T, st *store.Store, id, host, repo, base string, created time.Time) {
	t.Helper()
	if err := st.CreateEpic(t.Context(), store.EpicRow{
		ID: id, Host: host, Repository: repo, Base: base, Title: "Run the flow", Approved: "approved text",
		Intent: "plan the next tasks", Care: "serious", Approach: "one planner turn", ReleaseThen: "release it",
		Checks: "just check", Phase: "accepted", Created: created, Changed: created,
		Requirements: []store.EpicRequirement{{ID: "R1", Text: "the flow runs", Evidence: "wiring test", Kind: "test"}},
	}); err != nil {
		t.Fatalf("create epic %s: %v", id, err)
	}
}

// passState is what the test reads of an epic: its row, its open host call, if it has one, and its node runs.
type passState struct {
	row  store.EpicRow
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
	db, err := sql.Open("sqlite3", rig.storePath)
	if err != nil {
		t.Fatalf("open store file: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store file: %v", err)
		}
	}()
	var outcome sql.NullString
	const query = "SELECT outcome FROM epic_host_calls WHERE epic = ? AND seq = ?"
	if err = db.QueryRowContext(t.Context(), query, epic, seq).Scan(&outcome); err != nil {
		t.Fatalf("read call %d of %s: %v", seq, epic, err)
	}
	return outcome.String
}

// awaitPassWiring polls until ok holds. Each poll yields, so the goroutines of the flow run, and the wait ends when the
// test's context does, which fails the test.
func awaitPassWiring(t *testing.T, ok func() bool) {
	t.Helper()
	for !ok() {
		if err := t.Context().Err(); err != nil {
			t.Fatalf("the wait ended before its condition held: %v", err)
		}
		runtime.Gosched()
	}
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

// passCalls returns the log lines of the host calls the pass made, which hostexec.GuardPass reports through
// passHostCalls.
func (rig *passRig) passCalls() []string {
	var calls []string
	for _, line := range strings.Split(rig.logs.String(), "\n") {
		if strings.Contains(line, passWiringGuardLine) {
			calls = append(calls, line)
		}
	}
	return calls
}

// hostEnded waits until the host call seq of epic ends, and returns its outcome.
func (rig *passRig) hostEnded(t *testing.T, epic string, seq int64) string {
	t.Helper()
	awaitPassWiring(t, func() bool { return rig.callOutcome(t, epic, seq) != "" })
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

// TestPassMakesNoHostCallWired checks that the interpreter's pass makes no host call, as orreryd wires it. The Hosts of
// the interpreter, its builder, steps, planner, reviewers, evidence and node checks are wrapped with
// hostexec.GuardPass, which logs each host call a pass makes. Three fake hosts sit behind a real Keeper: one is heard
// with no open Take, one reports a protocol behind the controller's, and one has an open Take that never answers a
// git. Each waits on its own host call without a pass call, the controller's epics advance in the same passes, and
// each host call runs its epic on once it completes.
func TestPassMakesNoHostCallWired(t *testing.T) {
	rig := startPassRig(t)

	t.Run("no_call_from_the_pass", func(t *testing.T) {
		awaitPassWiring(t, func() bool { return rig.waiting(t) })
		if calls := rig.passCalls(); len(calls) != 0 {
			t.Errorf("the pass made host calls: %q", calls)
		}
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

		if calls := rig.passCalls(); len(calls) != 0 {
			t.Errorf("the pass made host calls: %q", calls)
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
	awaitPassWiring(t, func() bool { return passedRun(rig.state(t, epic).runs, "cost") })
}
