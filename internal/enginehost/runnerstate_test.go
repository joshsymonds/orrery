package enginehost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// stateTestUpProject is an invented project whose box runner names a state argv, and whose quiet runner names none.
const stateTestUpProject = `[release]

[[release.runners]]
name = "box"
argv = ["/opt/box/run"]
note = "Heavy captures."
state = ["/opt/box/state"]

[[release.runners]]
name = "quiet"
argv = ["/opt/quiet/run"]
note = "Light captures."
`

// stateTestFailedProject is an invented project whose three runners each name a state argv that fails in its own way: one
// exits non-zero, one runs past its limit, and one cannot start.
const stateTestFailedProject = `[release]

[[release.runners]]
name = "exits"
argv = ["/opt/exits/run"]
note = "Exits."
state = ["/opt/exits/state"]

[[release.runners]]
name = "slow"
argv = ["/opt/slow/run"]
note = "Slow."
state = ["/opt/slow/state"]

[[release.runners]]
name = "missing"
argv = ["/opt/missing/run"]
note = "Missing."
state = ["/opt/missing/state"]
`

// stateTestHost is the host of the state tests. Its Command answers each run through command and records the run; its git and
// files are a Local's, so the project file is read from the repository as it is.
type stateTestHost struct {
	hostexec.Host
	command func(ctx context.Context, call hostexec.CommandCall) ([]byte, error)

	mu    sync.Mutex
	calls []hostexec.CommandCall
}

// Command records call and answers it through the host's command.
func (h *stateTestHost) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	h.mu.Lock()
	h.calls = append(h.calls, call)
	h.mu.Unlock()
	return h.command(ctx, call)
}

// ran returns the runs the host answered, in order.
func (h *stateTestHost) ran() []hostexec.CommandCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.calls)
}

// stateTestHosts resolves every name to the one host of the state tests.
type stateTestHosts struct {
	host hostexec.Host
}

// Host returns the host of the state tests, whatever name it is asked for.
func (h stateTestHosts) Host(string) (hostexec.Host, error) {
	return h.host, nil
}

// stateTestTimer is one timer the Gatherers armed: its limit, and the channel that sends when the limit passes.
type stateTestTimer struct {
	limit time.Duration
	ticks chan time.Time
}

// stateTestTimers is the NewTimer of the state tests. A timer it arms passes only when the test fires it, so the wall clock is
// never read.
type stateTestTimers struct {
	mu    sync.Mutex
	armed []stateTestTimer
}

// newTimer arms a timer for limit, and returns its channel and a stop that takes no effect.
func (f *stateTestTimers) newTimer(limit time.Duration) (<-chan time.Time, func() bool) {
	ticks := make(chan time.Time, 1)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.armed = append(f.armed, stateTestTimer{limit: limit, ticks: ticks})
	return ticks, func() bool { return true }
}

// fire passes the limit of the newest timer armed for limit, as the clock would when the limit has run out.
func (f *stateTestTimers) fire(t *testing.T, limit time.Duration) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.armed) - 1; i >= 0; i-- {
		if f.armed[i].limit == limit {
			f.armed[i].ticks <- time.Time{}
			return
		}
	}
	t.Errorf("no timer armed for %s", limit)
}

// stateTestWorktrees is the Worktree of the state tests. It gives the worktree at path, and records each commit it is asked
// for and each release.
type stateTestWorktrees struct {
	path string

	mu       sync.Mutex
	asked    []string
	released int
}

// worktree records the epic and commit it is asked for, and gives the worktree at path with a release that records itself.
func (w *stateTestWorktrees) worktree(_ context.Context, epic, commit string) (string, func(), error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.asked = append(w.asked, epic+" "+commit)
	return w.path, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.released++
	}, nil
}

// askedFor returns the epic and commit of each worktree request, in order, and how many releases ran.
func (w *stateTestWorktrees) askedFor() ([]string, int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.asked), w.released
}

// stateTestGatherers returns a Gatherers over st and steps for the state tests, which probes its runners' states on host,
// takes worktrees from worktrees and arms timers on timers.
func stateTestGatherers(
	t *testing.T,
	st GathererStore,
	steps EvidenceSteps,
	deliveries *captureTestDeliveries,
	host hostexec.Host,
	worktrees *stateTestWorktrees,
	timers *stateTestTimers,
) *Gatherers {
	t.Helper()
	g := NewGatherers(GatherersConfig{
		Store:    st,
		Steps:    steps,
		Deliver:  deliveries.deliver,
		Hosts:    stateTestHosts{host: host},
		Getenv:   gathererTestGetenv(t, gathererTestRoles),
		NewTimer: timers.newTimer,
		Worktree: worktrees.worktree,
	})
	t.Cleanup(g.Close)
	return g
}

// stateTestRepo returns a repository whose base commit holds project as its project file.
func stateTestRepo(t *testing.T, project string) (string, string) {
	t.Helper()
	repo := stepGitTestRepo(t)
	base := stepGitTestCommit(t, repo, map[string]string{".orrery/project.toml": project})
	return repo, base
}

// stateTestPrompt starts a gatherer for the one waiting brief of gathererTestEpic and returns its prompt.
func stateTestPrompt(t *testing.T, g *Gatherers, steps *gathererTestSteps) string {
	t.Helper()
	g.Wake(t.Context(), gathererTestEpic)
	waittest.UntilIdle(t, g.idle, "the gatherer's step starts", func() bool { return len(steps.startedSteps()) == 1 })
	return steps.startedSteps()[0].Prompt
}

// hasLine reports whether text holds line as one of its lines.
func hasLine(text, line string) bool {
	return slices.Contains(strings.Split(text, "\n"), line)
}

// TestRunnerStateShown checks that each runner's line gives the first line its state argv printed, in the gatherer's prompt
// and in a brief delivered to it by event, and that a state argv that fails gives its cause in the line. A runner with no
// state argv shows none, and the probe runs in the base's worktree. A state that is not a list of non-blank strings is
// refused, naming the field.
func TestRunnerStateShown(t *testing.T) {
	t.Parallel()
	t.Run("an up state reaches the prompt and a brief delivered by event", func(t *testing.T) {
		t.Parallel()
		repo, base := stateTestRepo(t, stateTestUpProject)
		st := epicTestStore(t)
		gathererTestEpicIn(t, st, repo, base)
		gathererTestAddBrief(t, st, "brief-1", base, []string{"/bin/sh", "-c", "cat marker"})
		host := &stateTestHost{Host: hostexec.NewLocal(), command: func(
			context.Context, hostexec.CommandCall,
		) ([]byte, error) {
			return []byte("up: x\nsecond line\n"), nil
		}}
		timers := &stateTestTimers{}
		worktrees := &stateTestWorktrees{path: t.TempDir()}
		steps := &gathererTestSteps{}
		deliveries := &captureTestDeliveries{}
		g := stateTestGatherers(t, st, steps, deliveries, host, worktrees, timers)

		const box = `  box: argv prefix ["/opt/box/run"]; note: Heavy captures.; state: up: x`
		const quiet = `  quiet: argv prefix ["/opt/quiet/run"]; note: Light captures.`
		prompt := stateTestPrompt(t, g, steps)
		if !hasLine(prompt, box) {
			t.Errorf("prompt lacks the box line %q:\n%s", box, prompt)
		}
		if !hasLine(prompt, quiet) {
			t.Errorf("prompt lacks the quiet line %q with no state:\n%s", quiet, prompt)
		}

		gathererTestAddBrief(t, st, "brief-2", base, []string{"/bin/sh", "-c", "cat marker"})
		g.Wake(t.Context(), gathererTestEpic)
		waittest.UntilIdle(t, g.idle, "the brief reaches the gatherer", func() bool {
			return len(deliveries.requests()) == 1
		})
		text := deliveries.requests()[0].Text
		if !hasLine(text, box) || !hasLine(text, quiet) {
			t.Errorf("delivered brief lacks the runner lines %q and %q:\n%s", box, quiet, text)
		}

		for _, run := range host.ran() {
			if want := []string{"/opt/box/state"}; !slices.Equal(run.Argv, want) || run.Dir != worktrees.path {
				t.Errorf("probe ran %v in %s, want the box state argv in the base's worktree %s",
					run.Argv, run.Dir, worktrees.path)
			}
		}
		if got, want := len(host.ran()), 2; got != want {
			t.Errorf("probes ran %d times, want %d: the prompt and the delivered brief", got, want)
		}
		asked, released := worktrees.askedFor()
		if want := []string{gathererTestEpic + " " + base, gathererTestEpic + " " + base}; !slices.Equal(asked, want) {
			t.Errorf("worktrees asked for %q, want %q: the base's commit, for the prompt and the brief", asked, want)
		}
		if released != 2 {
			t.Errorf("worktrees released %d times, want 2", released)
		}
	})

	t.Run("a failed state shows its cause", func(t *testing.T) {
		t.Parallel()
		repo, base := stateTestRepo(t, stateTestFailedProject)
		st := epicTestStore(t)
		gathererTestEpicIn(t, st, repo, base)
		gathererTestAddBrief(t, st, "brief-1", base, []string{"/bin/sh", "-c", "cat marker"})
		timers := &stateTestTimers{}
		host := &stateTestHost{Host: hostexec.NewLocal(), command: func(
			ctx context.Context, call hostexec.CommandCall,
		) ([]byte, error) {
			switch call.Argv[0] {
			case "/opt/exits/state":
				return nil, &hostexec.CommandError{Argv: call.Argv, ExitCode: 3, Stderr: []byte("boom\n")}
			case "/opt/slow/state":
				timers.fire(t, runnerStateLimit)
				<-ctx.Done()
				return nil, &hostexec.CommandError{Argv: call.Argv, ExitCode: -1, Err: ctx.Err()}
			default:
				return nil, errors.New("fork/exec /opt/missing/state: no such file or directory")
			}
		}}
		worktrees := &stateTestWorktrees{path: t.TempDir()}
		steps := &gathererTestSteps{}
		g := stateTestGatherers(t, st, steps, &captureTestDeliveries{}, host, worktrees, timers)

		prompt := stateTestPrompt(t, g, steps)
		for _, want := range []string{
			`  exits: argv prefix ["/opt/exits/run"]; note: Exits.; state: exited 3: boom`,
			`  slow: argv prefix ["/opt/slow/run"]; note: Slow.; state: timed out after 30s`,
			`  missing: argv prefix ["/opt/missing/run"]; note: Missing.; ` +
				`state: could not start: fork/exec /opt/missing/state: no such file or directory`,
		} {
			if !hasLine(prompt, want) {
				t.Errorf("prompt lacks the line %q:\n%s", want, prompt)
			}
		}
		if got := len(host.ran()); got != 3 {
			t.Errorf("probes ran %d times, want 3, one per runner that names a state", got)
		}
	})

	t.Run("the state argv runs in the worktree on the local host", func(t *testing.T) {
		t.Parallel()
		repo, base := stateTestRepo(t, `[release]

[[release.runners]]
name = "probe"
argv = ["/opt/probe/run"]
note = "Local probe."
state = ["./state.sh"]
`)
		st := epicTestStore(t)
		gathererTestEpicIn(t, st, repo, base)
		gathererTestAddBrief(t, st, "brief-1", base, []string{"/bin/sh", "-c", "cat marker"})
		dir := t.TempDir()
		script := `#!/bin/sh
printf 'up: %s\n' "$(basename "$(pwd -P)")"
`
		if err := os.WriteFile(filepath.Join(dir, "state.sh"), []byte(script), 0o700); err != nil {
			t.Fatalf("write state.sh: %v", err)
		}
		local := hostexec.NewLocal()
		host := &stateTestHost{Host: local, command: local.Command}
		worktrees := &stateTestWorktrees{path: dir}
		steps := &gathererTestSteps{}
		g := stateTestGatherers(t, st, steps, &captureTestDeliveries{}, host, worktrees, &stateTestTimers{})

		want := `  probe: argv prefix ["/opt/probe/run"]; note: Local probe.; state: up: ` + filepath.Base(dir)
		if prompt := stateTestPrompt(t, g, steps); !hasLine(prompt, want) {
			t.Errorf("prompt lacks the line %q:\n%s", want, prompt)
		}
	})

	t.Run("a state that is not a list of non-blank strings is refused naming the field", func(t *testing.T) {
		t.Parallel()
		for name, state := range map[string]string{
			"a string":      `state = "/opt/box/state"`,
			"an empty list": `state = []`,
			"a blank entry": `state = [" "]`,
		} {
			text := "[release]\n\n[[release.runners]]\nname = \"box\"\nargv = [\"/opt/box/run\"]\n" +
				"note = \"Heavy captures.\"\n" + state + "\n"
			_, err := ParseProjectRunners([]byte(text))
			var fieldErr *epicFieldError
			if !errors.As(err, &fieldErr) || !strings.HasPrefix(fieldErr.field, "release.runners[0].state") {
				t.Errorf("%s: ParseProjectRunners error = %v, want an epicFieldError naming release.runners[0].state",
					name, err)
			}
		}
	})
}
