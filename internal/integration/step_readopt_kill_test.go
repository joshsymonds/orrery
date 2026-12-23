package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/exectest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// The test in this file SIGKILLs orreryd while a writing step runs, then restarts it on the same store and state
// directory. The fake claude holds the step's turn until fakeclaude.release exists in the step's worktree, then makes
// an empty commit and returns it as done. The test checks that the step ends done with the fake's return and with its
// commit checks passed.

// stepReadoptPrompt is the prompt that makes the fake claude end its turn with a done return.
const stepReadoptPrompt = "STEPDONE"

// stepReadoptSchema is the schema a step's done return must match.
const stepReadoptSchema = `{"type":"object","properties":{"status":{"type":"string"},"commit":{"type":"string"}},` +
	`"required":["status","commit"]}`

// stepReadoptOwned is the path a step owns. A writing step needs one, and the fake's empty commit changes no path.
const stepReadoptOwned = "notes.txt"

// stepReadoptAgent is the agent the step runs as. Its definition is a project agent in the step's worktree.
const stepReadoptAgent = "implementer"

// stepReadoptRig is a repository whose linked worktree a writing step runs in. turnRelease is the file whose creation
// lets the step's turn return.
type stepReadoptRig struct {
	f           *engineFixture
	scope       string
	stateDir    string
	worktree    string
	turnRelease string
	// caller is the headless session the rig's steps are started under, started by callerSession.
	caller string
}

// newStepReadoptRig builds the rig under the fixture's root. The repository ignores the fake claude's files, so the
// step's clean check passes, and it holds the agent and the commit the test starts from.
func newStepReadoptRig(t *testing.T) *stepReadoptRig {
	t.Helper()
	f, scope, _ := scopedFixture(t)
	// A project agent is read only from a directory under HOME, so the repository and its worktree live under it.
	home := filepath.Join(f.root, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatalf("make home: %v", err)
	}
	config := filepath.Join(f.root, "config")
	f.env = append(f.env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "XDG_CONFIG_HOME="+config)
	stepReadoptWrite(t, filepath.Join(config, "orrery", "role-definitions.toml"),
		fmt.Sprintf("[%q]\nharness = \"claude\"\n", stepReadoptAgent))
	repo := filepath.Join(home, "repo")
	stepReadoptGit(t, home, "init", "-q", "-b", "main", repo)
	stepReadoptWrite(t, filepath.Join(repo, ".gitignore"), "fakeclaude.*\n")
	stepReadoptWrite(t, filepath.Join(repo, "README"), "base\n")
	stepReadoptWrite(t, filepath.Join(repo, ".claude", "agents", stepReadoptAgent+".md"),
		"---\nname: "+stepReadoptAgent+"\ndescription: Implements a step\n---\n")
	stepReadoptGit(t, repo, "add", "-A")
	stepReadoptGit(t, repo, "commit", "-q", "-m", "base")

	worktree := filepath.Join(home, "worktree")
	stepReadoptGit(t, repo, "worktree", "add", "--detach", worktree, "HEAD")
	resolved, err := filepath.EvalSymlinks(worktree)
	if err != nil {
		t.Fatalf("resolve worktree: %v", err)
	}
	return &stepReadoptRig{
		f:           f,
		scope:       scope,
		stateDir:    filepath.Dir(f.dbPath),
		worktree:    resolved,
		turnRelease: filepath.Join(resolved, "fakeclaude.release"),
	}
}

// stepReadoptGit runs git in dir with the test's identity and its own config only, and returns its output. It fails the
// test when git fails.
func stepReadoptGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{
		"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false",
	}, args...)
	cmd := exec.CommandContext(t.Context(), "git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// stepReadoptWrite writes contents to path, creating its directory.
func stepReadoptWrite(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("make %s: %v", filepath.Dir(path), err)
	}
	exectest.WriteFile(t, path, []byte(contents), 0o600)
}

// stepReadoptTouch creates the empty file at path, or truncates it when it exists.
func stepReadoptTouch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatalf("touch %s: %v", path, err)
	}
}

// fileContains reports whether the file at path holds want. A file that does not exist holds nothing.
func fileContains(t *testing.T, path, want string) bool {
	t.Helper()
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.Contains(string(raw), want)
}

// callerSession returns the id of the headless session the rig's steps are started under. The first call starts it
// through the session socket, so the daemon must be listening. A StartStep whose caller resolves to no sessions row is
// refused, so every start the rig makes names this session.
func (r *stepReadoptRig) callerSession(t *testing.T) string {
	t.Helper()
	if r.caller == "" {
		engine := enginev1connect.NewEngineClient(r.f.client, cli.SessionBaseURL)
		resp, err := engine.Start(t.Context(), connect.NewRequest(&v1.StartRequest{
			Dir: r.f.sessionDir(t, "caller"), Prompt: "hello",
		}))
		if err != nil {
			t.Fatalf("start caller session: %v", err)
		}
		r.caller = resp.Msg.GetId()
	}
	return r.caller
}

// startRequest returns the StartStep request for msg, with the caller header of the rig's caller session.
func (r *stepReadoptRig) startRequest(t *testing.T, msg *v1.StartStepRequest) *connect.Request[v1.StartStepRequest] {
	t.Helper()
	req := connect.NewRequest(msg)
	req.Header().Set(protocol.HeaderSession, r.callerSession(t))
	return req
}

// startStep starts the rig's writing step with prompt through the Steps service on the session socket and returns its id.
func (r *stepReadoptRig) startStep(t *testing.T, prompt string) string {
	t.Helper()
	resp, err := r.steps().StartStep(t.Context(), r.startRequest(t, &v1.StartStepRequest{
		Agent:      stepReadoptAgent,
		Prompt:     prompt,
		Schema:     stepReadoptSchema,
		Workspace:  r.worktree,
		OwnedPaths: []string{stepReadoptOwned},
	}))
	if err != nil {
		t.Fatalf("start step: %v", err)
	}
	return resp.Msg.GetId()
}

// steps returns the Steps client of the session socket.
func (r *stepReadoptRig) steps() enginev1connect.StepsClient {
	return enginev1connect.NewStepsClient(r.f.client, cli.SessionBaseURL)
}

// step returns the row of step id as the Steps service reports it.
func (r *stepReadoptRig) step(t *testing.T, id string) *v1.Step {
	t.Helper()
	resp, err := r.steps().StepStatus(t.Context(), connect.NewRequest(&v1.StepStatusRequest{Id: id}))
	if err != nil {
		t.Fatalf("read step %s: %v", id, err)
	}
	return resp.Msg.GetStep()
}

// awaitEnd polls until step id has ended, and returns its row. daemon is the orreryd that runs the step, the one producer
// of its end: the wait fails, naming daemon's log, once daemon has exited with the step still open. It has no deadline of
// its own; a wait the test binary's timeout ends leaves daemon's log on disk.
func (r *stepReadoptRig) awaitEnd(t *testing.T, daemon *orreryProcess, id string) *v1.Step {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		if step := r.step(t, id); step.GetEnd() != "" {
			return step
		}
		select {
		case <-daemon.done:
			t.Fatalf("step %s never ended: %s exited first (%v); log %s",
				id, daemon.name, daemon.waitErr, daemon.logPath)
		case <-ticker.C:
		}
		stopIfFailed(t)
	}
}

// requireDone fails unless step ended done, its return names the worktree's HEAD, and its head, ancestry, clean and
// owned checks each passed once.
func (r *stepReadoptRig) requireDone(t *testing.T, step *v1.Step) {
	t.Helper()
	if step.GetEnd() != "done" {
		t.Fatalf("step %s ended %q (%s), want done", step.GetId(), step.GetEnd(), step.GetReason())
	}
	var ret struct {
		Status string `json:"status"`
		Commit string `json:"commit"`
	}
	if err := json.Unmarshal([]byte(step.GetResult()), &ret); err != nil {
		t.Fatalf("decode return %q: %v", step.GetResult(), err)
	}
	head := stepReadoptGit(t, r.worktree, "rev-parse", "HEAD")
	if ret.Status != "done" || ret.Commit != head {
		t.Fatalf("return = %+v, want status done at HEAD %s", ret, head)
	}
	passed := map[string]int{}
	for _, check := range step.GetChecks() {
		if !check.GetOk() {
			t.Fatalf("check %s of step %s failed: %s", check.GetName(), step.GetId(), check.GetDetail())
		}
		passed[check.GetName()]++
	}
	for _, name := range []string{"head", "ancestry", "clean", "owned"} {
		if passed[name] != 1 {
			t.Fatalf("step %s passed its %s check %d times, want once", step.GetId(), name, passed[name])
		}
	}
}

// TestStepReadoptSigkillDuringTurnEndsDone proves that orreryd killed while a writing step's turn runs, before the turn
// returns, re-adopts the step after the restart. The turn's return reaches the restarted orreryd, and the step ends done.
func TestStepReadoptSigkillDuringTurnEndsDone(t *testing.T) {
	t.Parallel()
	r := newStepReadoptRig(t)
	r.f.nodeClock = newClockDriver(t)
	daemon := r.f.startOrreryd(t, true, "--holder-scope", r.scope)
	id := r.startStep(t, stepReadoptPrompt)
	t.Cleanup(func() { clearHolder(t, filepath.Join(r.stateDir, "holders", id)) })
	waitUntil(t, func() bool {
		return fileContains(t, filepath.Join(r.worktree, "fakeclaude.stdin"), stepReadoptPrompt)
	})

	pid := fakeClaudePID(t, r.worktree)

	killOrreryd(t, daemon)
	restarted := r.f.startOrreryd(t, true, "--holder-scope", r.scope)
	if end := r.step(t, id).GetEnd(); end != "" {
		t.Fatalf("step %s ended %q after the restart, want it still running its turn", id, end)
	}
	requireProcessRunning(t, pid)

	stepReadoptTouch(t, r.turnRelease)
	r.requireDone(t, r.awaitEnd(t, restarted, id))
	if n := promptsWritten(t, r.worktree, stepReadoptPrompt); n != 1 {
		t.Fatalf("fake claude read the step prompt %d times, want 1", n)
	}
	waitGone(t, pid)
	wantExit(t, restarted.stop(t), 0)
}

// followWallClock makes driver's clock follow the wall clock until daemon exits or the test ends, so the waits daemon
// arms after the ask end as their wall time passes. A Follow error fails the test when the test ends.
func followWallClock(t *testing.T, driver *clock.Driver, daemon *orreryProcess) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	followed := make(chan error, 1)
	go func() { followed <- driver.Follow(ctx) }()
	go func() {
		<-daemon.done
		cancel()
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-followed; err != nil {
			t.Errorf("follow the test clock with the wall clock: %v", err)
		}
	})
}
