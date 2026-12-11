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

// startGuidanceWakeHost starts a --sessions host over st as startFlowWakeStepsHost does, with router as its notice router.
// The warden's step ends with a tell, which the warden routes as a notice, so the host needs a router to route it to.
func startGuidanceWakeHost(
	t *testing.T, st *store.Store, getenv func(string) string, path string, router enginehost.Router,
) *sessionHost {
	t.Helper()
	opts := options{
		socket:           filepath.Join(filepath.Dir(path), "orreryd.sock"),
		claude:           eventWakeClaude(t),
		sessionShell:     eventWakeShell(t),
		flowTicks:        filepath.Join(t.TempDir(), "flow-passes"),
		callerEventTimer: neverFiringTimer,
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

// guidanceWakeEnded returns a channel that closes when guard fires, so a waittest wait ends with what it waited for named
// before the test binary's timeout ends the run. It closes with the test's context otherwise, so no goroutine is left.
func guidanceWakeEnded(ctx context.Context, guard <-chan time.Time) <-chan struct{} {
	ended := make(chan struct{})
	go func() {
		select {
		case <-guard:
			close(ended)
		case <-ctx.Done():
		}
	}()
	return ended
}

// guidanceWakeOpenStep returns an open step of task whose prompt holds want, and false until one is open. An empty want
// matches any prompt. A read that fails counts as not yet.
func guidanceWakeOpenStep(st *store.Store, task, want string) (store.StepRow, bool) {
	rows, err := st.OpenSteps(context.Background())
	if err != nil {
		return store.StepRow{}, false
	}
	for _, row := range rows {
		if row.Task == task && strings.Contains(row.Prompt, want) {
			return row, true
		}
	}
	return store.StepRow{}, false
}

// TestGuidanceWake_DaemonWarden checks that a change to a repository's owner guidance, read at a judging step's start on
// the daemon's Steps, reaches the warden the daemon builds: a request waiting on the host for that repository wakes the
// warden with the reason owner guidance, and the warden's step names the change in its prompt.
//
// The queued request wakes the warden, and the warden's step for it is held open by the fake session, which would queue
// the guidance wake behind it. So the test stops that step before it reads the change, and no warden step is open then.
// Every wait is bounded by guard, which fails it with what it waited for before the test binary's timeout ends the run.
func TestGuidanceWake_DaemonWarden(t *testing.T) {
	t.Parallel()
	st, getenv, path := openEventWakeStore(t)
	// The warden starts its step only when the role file names an agent for its role, as TestWardenWiring writes it. The
	// agent is a built-in one, which resolves with no agent file, so the warden's step starts.
	writeRoutingFile(t, filepath.Join(getenv("XDG_CONFIG_HOME"), "orrery", "roles.toml"),
		"warden = \"general-purpose\"\n")
	repo := guidanceDaemonRepo(t)
	host := startGuidanceWakeHost(t, st, getenv, path, &wardenWiringRouter{told: make(chan struct{}, 1)})
	guard, stopGuard := waittest.Guard(t)
	t.Cleanup(stopGuard)
	ended := guidanceWakeEnded(t.Context(), guard)
	task := "warden:" + flowWiringHost

	guidanceWakeJudge(t, host, repo)
	guidanceWakeWaits(t, host, repo)

	var queued store.StepRow
	waittest.Until(t, ended, "the warden's step for the queued request is open", func() bool {
		var ok bool
		queued, ok = guidanceWakeOpenStep(st, task, "")
		return ok
	})
	if err := host.steps.Stop(t.Context(), queued.ID); err != nil {
		t.Fatalf("stop warden step %s: %v", queued.ID, err)
	}

	guidanceWakeMove(t, repo, "Ship boldly.\n")
	guidanceWakeJudge(t, host, repo)

	gitDir := buildWiringGit(t, repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	why := "owner guidance changed in " + gitDir
	var row store.StepRow
	waittest.Until(t, ended, "the warden's step names the owner guidance change in "+gitDir, func() bool {
		var ok bool
		row, ok = guidanceWakeOpenStep(st, task, why)
		return ok
	})
	_, woken, found := strings.Cut(row.Prompt, "Woken at ")
	if !found {
		t.Fatalf("warden step prompt %q holds no wake line", row.Prompt)
	}
	if line, _, _ := strings.Cut(woken, "\n"); !strings.Contains(line, "owner guidance") {
		t.Errorf("warden step woke with %q, want the reason owner guidance", line)
	}
}
