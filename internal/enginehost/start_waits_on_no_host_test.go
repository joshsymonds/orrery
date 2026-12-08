package enginehost

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// unansweringHost is a host that never answers, as a remote host does while orreryd starts, before its node can reach
// the relay: each call names itself on entered and then waits for its context to end. Only the calls a step's re-adopt,
// its rebuild and a restarted step's cleanup make are answered so; any other call reaches the nil Host and panics, which
// fails the test as loudly.
type unansweringHost struct {
	hostexec.Host
	entered chan string
}

func (h unansweringHost) wait(ctx context.Context, op string) error {
	h.entered <- op
	<-ctx.Done()
	return ctx.Err()
}

func (h unansweringHost) Git(ctx context.Context, _ hostexec.GitCall) ([]byte, error) {
	return nil, h.wait(ctx, "git")
}

func (h unansweringHost) Command(ctx context.Context, _ hostexec.CommandCall) ([]byte, error) {
	return nil, h.wait(ctx, "command")
}

func (h unansweringHost) ReadFile(ctx context.Context, _ string) ([]byte, error) {
	return nil, h.wait(ctx, "read_file")
}

func (h unansweringHost) ReadRooted(ctx context.Context, _, _ string) ([]byte, error) {
	return nil, h.wait(ctx, "read_rooted")
}

func (h unansweringHost) Stat(ctx context.Context, _ string) (fs.FileInfo, error) {
	return nil, h.wait(ctx, "stat")
}

func (h unansweringHost) Lstat(ctx context.Context, _ string) (fs.FileInfo, error) {
	return nil, h.wait(ctx, "lstat")
}

func (h unansweringHost) ReadDir(ctx context.Context, _ string) ([]fs.DirEntry, error) {
	return nil, h.wait(ctx, "read_dir")
}

func (h unansweringHost) EvalSymlinks(ctx context.Context, _ string) (string, error) {
	return "", h.wait(ctx, "eval_symlinks")
}

func (h unansweringHost) RemoveAll(ctx context.Context, _ string) error {
	return h.wait(ctx, "remove_all")
}

func (h unansweringHost) Stop(ctx context.Context, _ string) error {
	return h.wait(ctx, "stop")
}

func (h unansweringHost) Clear(ctx context.Context, _ string) error {
	return h.wait(ctx, "clear")
}

// liveAdopter is the StepAdopter of a restart that finds the holders of the steps in live and no other: it reports
// those live, as the manager does for a step whose host it could not list, and records each observer it is given.
type liveAdopter struct {
	live map[string]bool

	mu       sync.Mutex
	expected map[string]StepObserver
}

func (a *liveAdopter) ExpectStep(id string, observer StepObserver) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expected[id] = observer
}

func (a *liveAdopter) StepLive(id string) bool {
	return a.live[id]
}

func (a *liveAdopter) observer(id string) StepObserver {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.expected[id]
}

// Step ids of the rows the restart finds open on the host that never answers.
const (
	noHostGatedStep   = "gated-step"
	noHostCheckedStep = "checked-step"
	noHostDeadStep    = "dead-step"
)

// TestStartWaitsOnNoHost checks that re-adopting and reconciling the open steps of a host that never answers returns,
// as orreryd's start must while the host cannot yet reach it: a step whose named gate's grant is read from the host's
// pool files, and a step whose return check the Steps' ReadoptCheck reads from the host, are both re-adopted, live and
// with their observers registered, having asked the host nothing; and a step whose holder is gone is ended
// engine_restarted at once, while the cleanup of its worktree on the host runs after Reconcile has returned.
func TestStartWaitsOnNoHost(t *testing.T) {
	t.Parallel()
	st := openTestStore(t, t.TempDir()+"/orrery.db")
	writer := NewWriter(WriterConfig{Applier: st})
	startRun(t, writer)
	host := unansweringHost{entered: make(chan string, 16)}
	schema := `{"type":"object","properties":{"status":{"type":"string"}}}`
	rows := []store.StepAdd{
		{
			ID: noHostGatedStep, Agent: "implementer", Prompt: "build it", Schema: schema, Workspace: "/work/repo",
			Owned: []string{"x"}, Gate: []string{"/bin/true"}, GateName: "unit", GateSource: "/work/repo/gates.toml",
			GateLimit: time.Minute, Host: "b",
		},
		{
			ID: noHostCheckedStep, Agent: "orchestrator", Prompt: "plan it", Schema: schema, Workspace: "/work/repo",
			ReadOnly: true, Worktree: "/work/checked", Host: "b",
		},
		{
			ID: noHostDeadStep, Agent: "reviewer", Prompt: "review it", Schema: schema, Workspace: "/work/repo",
			ReadOnly: true, Worktree: "/work/dead", Host: "b",
		},
	}
	for _, add := range rows {
		if err := st.ApplyEngine(t.Context(), []store.EngineOp{add}, fixedClock()); err != nil {
			t.Fatalf("store step %s: %v", add.ID, err)
		}
	}
	steps := NewSteps(StepsConfig{
		Sessions:     &stepCtlSessions{stepStartSessions: &stepStartSessions{writer: writer}},
		Store:        st,
		Writer:       writer,
		Worktrees:    t.TempDir(),
		Logger:       slog.New(slog.DiscardHandler),
		GateStateDir: gateShortStateDir(t),
		Host:         "controller",
		Hosts:        hostexec.Map{"b": host},
		// The orchestrator's return check is read from its epic's host, as build.ReadoptCheck reads it.
		ReadoptCheck: func(ctx context.Context, row store.StepRow) (func(context.Context, json.RawMessage) []string, error) {
			if row.ID == noHostCheckedStep {
				if _, err := host.Stat(ctx, row.Workspace); err != nil {
					return nil, err
				}
			}
			return func(context.Context, json.RawMessage) []string { return nil }, nil
		},
	})
	t.Cleanup(steps.Close)
	adopter := &liveAdopter{
		live:     map[string]bool{noHostGatedStep: true, noHostCheckedStep: true},
		expected: map[string]StepObserver{},
	}

	// Each call returns only when nothing it does waits on the host; a call that waited would hang here.
	if err := steps.Readopt(t.Context(), adopter); err != nil {
		t.Fatalf("Readopt: %v", err)
	}
	for _, id := range []string{noHostGatedStep, noHostCheckedStep} {
		if adopter.observer(id) == nil {
			t.Errorf("step %s has no observer registered: its re-adopt must not need the host", id)
		}
	}
	if err := steps.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	for _, id := range []string{noHostGatedStep, noHostCheckedStep} {
		steps.mu.Lock()
		_, looping := steps.loops[id]
		steps.mu.Unlock()
		if !looping {
			t.Errorf("step %s has no loop after Reconcile, want it re-adopted", id)
		}
	}
	row, err := steps.Status(t.Context(), noHostDeadStep)
	if err != nil {
		t.Fatalf("Status of %s: %v", noHostDeadStep, err)
	}
	if row.End != stepRestartedEnd {
		t.Errorf("step %s end = %q, want %s", noHostDeadStep, row.End, stepRestartedEnd)
	}
	// The dead step's worktree is removed on its host after Reconcile has returned; the host never answers, so the
	// cleanup waits until Close cancels it.
	if op := <-host.entered; op != "git" {
		t.Errorf("the restarted step's cleanup first asked the host %q, want git to remove its worktree", op)
	}
	select {
	case op := <-host.entered:
		t.Errorf(
			"the host was asked %q beyond the restarted step's cleanup, want nothing until a step checks a return",
			op,
		)
	default:
	}
}

// TestCaptureResumeWaitsOnNoHost checks that taking up a running capture whose runner is not the local one returns while
// its epic's host never answers, as orreryd's start must: the runner's argv is read from the epic's project on that host
// by the capture's drive, after Resume has returned, not by Resume.
func TestCaptureResumeWaitsOnNoHost(t *testing.T) {
	t.Parallel()
	st := captureTestStore{Store: openTestStore(t, t.TempDir()+"/orrery.db")}
	created := time.Unix(1700000000, 0)
	if err := st.CreateEpic(t.Context(), store.EpicRow{
		ID: captureTestEpic, Repository: "/work/repo", Base: "base", Host: "b", Created: created, Changed: created,
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	if err := st.AddCapture(t.Context(), store.Capture{
		ID: "remote-capture", Epic: captureTestEpic, Repository: "/work/repo", Step: captureTestStep,
		Role: captureRoleStep, Runner: "box", Commit: "base", Argv: []string{"/bin/true"}, Limit: 60, Created: created,
	}); err != nil {
		t.Fatalf("AddCapture: %v", err)
	}
	host := unansweringHost{entered: make(chan string, 16)}
	rig := captureTestNewRig(t, st, "")
	c := NewCaptures(CapturesConfig{
		Store: rig.st, Steps: rig.steps, Deliver: rig.deliveries.deliver, Pools: rig.pools, Environ: rig.environ,
		StateDir: rig.stateDir, GateStateDir: rig.gateRoot, Hosts: hostexec.Map{"b": host},
	})
	t.Cleanup(c.Close)

	// Resume returns only when nothing it does waits on the host; a Resume that read the runner would hang here.
	if err := c.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	// The capture's drive then reads the runner from the host, which never answers, so the drive waits until Close.
	<-host.entered
}
