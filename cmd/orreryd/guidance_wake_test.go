package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// guidanceWakeSteps is the Steps the warden of the test's host starts its steps through. It delegates every call to
// the daemon's real Steps, and after each Start tells wake, a one-slot channel, without blocking, so the test's wait
// reads the open steps once per start the warden makes.
type guidanceWakeSteps struct {
	enginehost.EvidenceSteps
	wake chan<- struct{}
}

func (s guidanceWakeSteps) Start(ctx context.Context, start enginehost.StepStart) (string, error) {
	id, err := s.EvidenceSteps.Start(ctx, start)
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return id, err
}

// startGuidanceWakeHost starts a --sessions host over st as startFlowWakeStepsHost does, with router as its notice
// router. The warden's step ends with a tell, which the warden routes as a notice, so the host needs a router to route
// it to. Each step the warden starts tells wake (see guidanceWakeSteps).
func startGuidanceWakeHost(
	t *testing.T, st *store.Store, getenv func(string) string, path string,
	router enginehost.Router, wake chan<- struct{},
) *sessionHost {
	t.Helper()
	opts := options{
		socket:           filepath.Join(filepath.Dir(path), "orreryd.sock"),
		claude:           eventWakeClaude(t),
		sessionShell:     eventWakeShell(t),
		flowTicks:        filepath.Join(t.TempDir(), "flow-passes"),
		callerEventTimer: neverFiringTimer,
	}
	opts.wardenSteps = func(steps enginehost.EvidenceSteps) enginehost.EvidenceSteps {
		return guidanceWakeSteps{EvidenceSteps: steps, wake: wake}
	}
	opts.fleet = controllerNodeFleet(t, st, flowWiringHost, opts, getenv)
	host, err := startSessions(t.Context(), opts, flowWiringHost, st, router, slog.New(slog.DiscardHandler), getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	t.Cleanup(func() {
		if err := host.stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	})
	return host
}

// guidanceWakeJudge starts a judging step in repo through the Steps of host, then stops it. Its start reads the guidance
// of repo, and the step is stopped at once, so nothing else of it runs.
func guidanceWakeJudge(t *testing.T, host *sessionHost, repo string) {
	t.Helper()
	id, err := host.steps.Start(t.Context(), enginehost.StepStart{
		Role:      "planner",
		Agent:     flowWakeStepsAgent,
		Agents:    flowWakeStepsAgents,
		Prompt:    flowWakeStepsPrompt,
		Schema:    flowWakeStepsSchema,
		Workspace: repo,
		ReadOnly:  true,
	})
	if err != nil {
		t.Fatalf("start judging step in %s: %v", repo, err)
	}
	if err := host.steps.Stop(t.Context(), id); err != nil {
		t.Fatalf("stop step %s: %v", id, err)
	}
}

// guidanceWakeMove commits text as the guidance file of dir and points origin's default branch at that commit, as a fetch
// of a changed guidance file does.
func guidanceWakeMove(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ".orrery", "guidance.md"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	buildWiringGit(t, dir, "add", ".orrery/guidance.md")
	buildWiringGit(t, dir, "commit", "-q", "-m", "guidance")
	buildWiringGit(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
}

// guidanceWakeWaits queues a capture request for repo behind a holder that holds the only member of a pool on host, so
// the board of host holds one request waiting for repo. Both Acquires end when the test does.
func guidanceWakeWaits(t *testing.T, host *sessionHost, repo string) {
	t.Helper()
	argv := []string{"sh", "-c", "exit 0"}
	pool := pools.Pool{
		Name: "guidance", Host: flowWiringHost, Cap: 1, Members: []string{"m1"},
		Status: argv, StatusLimit: time.Minute,
		Wake: argv, WakeLimit: time.Minute,
		Admit: argv, AdmitLimit: time.Minute,
	}
	need := []grants.Need{{Host: flowWiringHost, Pool: pool.Name, Count: 1}}

	holdCtx, releaseHolder := context.WithCancel(t.Context())
	t.Cleanup(releaseHolder)
	granted := make(chan struct{}, 1)
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- host.broker.Acquire(holdCtx, grants.Request{
			Project: "guidance-holder", Pools: []pools.Pool{pool}, Needs: need, ClientPID: os.Getpid(),
		}, func(e grants.Event) error {
			if e.Grant != nil {
				select {
				case granted <- struct{}{}:
				default:
				}
			}
			return nil
		})
	}()
	select {
	case <-granted:
	case err := <-holderDone:
		t.Fatalf("holder Acquire returned %v before it granted the member", err)
	}

	queued := make(chan struct{}, 1)
	waitDone := make(chan error, 1)
	waitCtx, cancelWait := context.WithCancel(t.Context())
	t.Cleanup(cancelWait)
	go func() {
		waitDone <- host.broker.Acquire(waitCtx, grants.Request{
			Project: "guidance-waiter", Kind: grants.KindCapture, Repository: repo,
			Pools: []pools.Pool{pool}, Needs: need, ClientPID: os.Getpid(),
		}, func(e grants.Event) error {
			if e.Grant == nil {
				select {
				case queued <- struct{}{}:
				default:
				}
			}
			return nil
		})
	}()
	select {
	case <-queued:
	case err := <-waitDone:
		t.Fatalf("waiter Acquire returned %v before it queued", err)
	}
	waiting := host.broker.Board(flowWiringHost).Waiting
	if len(waiting) != 1 || waiting[0].Repository != repo {
		t.Fatalf("board of %s waits %+v, want one request waiting for %s", flowWiringHost, waiting, repo)
	}
}

// guidanceWakeWait returns once ok holds. It checks ok, then blocks until wake is sent, which a warden step's start
// does, and checks ok again after each wake. guard ends the wait: it fails t, naming what it waited for, before the
// test binary's timeout ends the run.
func guidanceWakeWait(t *testing.T, wake <-chan struct{}, guard <-chan time.Time, what string, ok func() bool) {
	t.Helper()
	for !ok() {
		select {
		case <-wake:
		case <-guard:
			t.Fatalf("%s never happened before the test binary's deadline", what)
		}
	}
}

// guidanceWakeHoldBefore and guidanceWakeHoldAfter are the guidance texts the test writes. Each holds HANG, so the fake
// session of every warden step that reads it holds the turn open until the step is stopped. Neither holds a keyword the
// fake matches before HANG.
const (
	guidanceWakeHoldBefore = "Hold the turn open until stopped. HANG\n"
	guidanceWakeHoldAfter  = "Ship boldly. HANG\n"
)

// guidanceWakeOpenStep returns an open step of task whose prompt holds want, and false until one is open. An empty want
// matches any prompt. A read that fails fails t, since a store that cannot be read is not a step that is not open yet.
func guidanceWakeOpenStep(t *testing.T, st *store.Store, task, want string) (store.StepRow, bool) {
	t.Helper()
	rows, err := st.OpenSteps(t.Context())
	if err != nil {
		t.Fatalf("list open steps: %v", err)
	}
	for _, row := range rows {
		if row.Task == task && strings.Contains(row.Prompt, want) {
			return row, true
		}
	}
	return store.StepRow{}, false
}

// guidanceWakeHeld drives the scenario up to the woken warden step, and returns that step with the why line its prompt
// holds. The queued request's step is held open by HANG until the test stops it, and the woken step is held open until
// the test stops it, so the test reads each step while it is open. Each wait reads its step once per start of a warden
// step, as told on wake, and guard ends it.
func guidanceWakeHeld(
	t *testing.T, st *store.Store, host *sessionHost, repo string, wake <-chan struct{}, guard <-chan time.Time,
) (store.StepRow, string) {
	t.Helper()
	task := "warden:" + flowWiringHost
	guidanceWakeMove(t, repo, guidanceWakeHoldBefore)
	guidanceWakeJudge(t, host, repo)
	guidanceWakeWaits(t, host, repo)

	var queued store.StepRow
	guidanceWakeWait(t, wake, guard, "the warden's step for the queued request is open", func() bool {
		var ok bool
		queued, ok = guidanceWakeOpenStep(t, st, task, "")
		return ok
	})
	if err := host.steps.Stop(t.Context(), queued.ID); err != nil {
		t.Fatalf("stop warden step %s: %v", queued.ID, err)
	}

	guidanceWakeMove(t, repo, guidanceWakeHoldAfter)
	guidanceWakeJudge(t, host, repo)

	gitDir := buildWiringGit(t, repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	why := "owner guidance changed in " + gitDir
	var row store.StepRow
	guidanceWakeWait(t, wake, guard, "the warden's step names the owner guidance change in "+gitDir, func() bool {
		var ok bool
		row, ok = guidanceWakeOpenStep(t, st, task, why)
		return ok
	})
	return row, why
}

// TestGuidanceWake_DaemonWarden checks that a change to a repository's owner guidance, read at a judging step's start on
// the daemon's Steps, reaches the warden the daemon builds: a request waiting on the host for that repository wakes the
// warden with the reason owner guidance, and the warden's step names the change in its prompt.
//
// Each guidance text the test writes holds HANG, so the fake session holds the turn of every warden step that reads it
// open until the step is stopped. Without that, a warden step whose turn ends with no structured return fails its checks
// and ends on its own, between two polls of an open step. So the queued request's step stays open until the test stops
// it, and the woken step stays open until the test reads it. Every wait is bounded by guard, which fails it with what it
// waited for before the test binary's timeout ends the run.
func TestGuidanceWake_DaemonWarden(t *testing.T) {
	t.Parallel()
	st, getenv, path := openEventWakeStore(t)
	// The warden starts its step only when the role file names an agent for its role, as TestWardenWiring writes it. The
	// agent is a built-in one, which resolves with no agent file, so the warden's step starts.
	writeRoutingFile(t, filepath.Join(getenv("XDG_CONFIG_HOME"), "orrery", "roles.toml"),
		"warden = \"general-purpose\"\n")
	repo := guidanceDaemonRepo(t)
	wake := make(chan struct{}, 1)
	host := startGuidanceWakeHost(t, st, getenv, path, &wardenWiringRouter{told: make(chan struct{}, 1)}, wake)
	guard, stopGuard := waittest.Guard(t)
	t.Cleanup(stopGuard)

	row, _ := guidanceWakeHeld(t, st, host, repo, wake, guard)
	_, woken, found := strings.Cut(row.Prompt, "Woken at ")
	if !found {
		t.Fatalf("warden step prompt %q holds no wake line", row.Prompt)
	}
	if line, _, _ := strings.Cut(woken, "\n"); !strings.Contains(line, "owner guidance") {
		t.Errorf("warden step woke with %q, want the reason owner guidance", line)
	}
	if err := host.steps.Stop(t.Context(), row.ID); err != nil {
		t.Fatalf("stop woken warden step %s: %v", row.ID, err)
	}
}
