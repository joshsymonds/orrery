package enginehost

import (
	"context"
	"io/fs"
	"log/slog"
	"sync"
	"testing"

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
	noHostLiveStep = "live-step"
	noHostDeadStep = "dead-step"
)

// TestStartWaitsOnNoHost checks that re-adopting and reconciling the open steps of a host that never answers returns,
// as orreryd's start must while the host cannot yet reach it: a step whose holder runs is re-adopted, live and with its
// observer registered, having asked the host nothing; and a step whose holder is gone is ended engine_restarted at once,
// while the cleanup of its worktree on the host runs after Reconcile has returned.
func TestStartWaitsOnNoHost(t *testing.T) {
	t.Parallel()
	st := openTestStore(t, t.TempDir()+"/orrery.db")
	writer := NewWriter(WriterConfig{Applier: st})
	startRun(t, writer)
	host := unansweringHost{entered: make(chan string, 16)}
	schema := `{"type":"object","properties":{"status":{"type":"string"}}}`
	rows := []store.StepAdd{
		{
			ID: noHostLiveStep, Agent: "implementer", Prompt: "build it", Schema: schema, Workspace: "/work/repo",
			Owned: []string{"x"}, Host: "b",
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
		Sessions:  &stepCtlSessions{stepStartSessions: &stepStartSessions{writer: writer}},
		Store:     st,
		Writer:    writer,
		Worktrees: t.TempDir(),
		Logger:    slog.New(slog.DiscardHandler),
		Host:      "controller",
		Hosts:     hostexec.Map{"b": host},
	})
	t.Cleanup(steps.Close)
	adopter := &liveAdopter{
		live:     map[string]bool{noHostLiveStep: true},
		expected: map[string]StepObserver{},
	}

	// Each call returns only when nothing it does waits on the host; a call that waited would hang here.
	if err := steps.Readopt(t.Context(), adopter); err != nil {
		t.Fatalf("Readopt: %v", err)
	}
	if adopter.observer(noHostLiveStep) == nil {
		t.Errorf("step %s has no observer registered: its re-adopt must not need the host", noHostLiveStep)
	}
	if err := steps.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	steps.mu.Lock()
	_, looping := steps.loops[noHostLiveStep]
	steps.mu.Unlock()
	if !looping {
		t.Errorf("step %s has no loop after Reconcile, want it re-adopted", noHostLiveStep)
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
