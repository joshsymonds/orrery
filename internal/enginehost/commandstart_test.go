package enginehost

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// commandStartHost is the orrery name of the host a command start test's caller runs on. It is this machine.
const commandStartHost = "host-a"

// commandStartStep is the step a command start test's caller is: a step on commandStartHost, with no epic.
const commandStartStep = "step-a"

// commandStartUnix is the Unix second a command start test's clock reads.
const commandStartUnix = 1700000000

// commandStartTime returns the time a command start test's clock reads.
func commandStartTime() time.Time {
	return time.Unix(commandStartUnix, 0)
}

// commandStartFixture is a CommandRuns over a store that holds commandStartStep, whose machine pool file is written
// with the pools given. Its launch is replaced by one that counts each call and sends the run on launched.
type commandStartFixture struct {
	runs     *CommandRuns
	store    *store.Store
	launched chan store.CommandRun
	calls    *atomic.Int32
	dir      string
	machine  string
}

// newCommandStartFixture returns the fixture for the machine pool file text pools.
func newCommandStartFixture(t *testing.T, pools string) commandStartFixture {
	t.Helper()
	st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	add := store.StepAdd{
		ID:     commandStartStep,
		Agent:  "implementer",
		Agents: `{"implementer":{"tools":["Bash"]}}`,
		Prompt: "do it",
		Host:   commandStartHost,
	}
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{add}, commandStartTime()); err != nil {
		t.Fatalf("ApplyEngine add step %s: %v", commandStartStep, err)
	}
	home := t.TempDir()
	machine := filepath.Join(home, "orrery", "pools.toml")
	stepGateWriteFile(t, machine, pools)
	f := commandStartFixture{
		store: st, launched: make(chan store.CommandRun, 1), calls: new(atomic.Int32), dir: t.TempDir(),
		machine: machine,
	}
	f.runs = NewCommandRuns(CommandRunsConfig{
		Store:   st,
		Hosts:   hostexec.Map{commandStartHost: hostexec.NewLocal()},
		Environ: gateEnv("XDG_CONFIG_HOME=" + home),
		Now:     commandStartTime,
	})
	f.runs.launchRun = func(_ context.Context, run store.CommandRun) error {
		f.calls.Add(1)
		f.launched <- run
		return nil
	}
	return f
}

// commandStartRefused checks that err is a refusal of a command run that names text.
func commandStartRefused(t *testing.T, err error, text string) {
	t.Helper()
	if !errors.Is(err, ErrCommandRefused) {
		t.Fatalf("Start error = %v, want a refusal of a command run", err)
	}
	if !strings.Contains(err.Error(), text) {
		t.Fatalf("Start error = %q, want it to name %q", err, text)
	}
}

// commandStartNothingStored checks that the store holds no command run.
func commandStartNothingStored(t *testing.T, f commandStartFixture) {
	t.Helper()
	runs, err := f.store.OpenCommandRuns(t.Context())
	if err != nil {
		t.Fatalf("OpenCommandRuns: %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("stored %d command runs after a refusal, want none", len(runs))
	}
}

// TestCommandRunStartRefusesNoCaller: a run with no caller is refused and stores nothing.
func TestCommandRunStartRefusesNoCaller(t *testing.T) {
	t.Parallel()
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	_, err := f.runs.Start(t.Context(), "", []string{"/bin/true"}, time.Minute, f.dir)
	commandStartRefused(t, err, "must run from a session orrery started, whose environment names it")
	commandStartNothingStored(t, f)
}

// TestCommandRunStartRefusesEmptyArgv: a run that names no program is refused and stores nothing.
func TestCommandRunStartRefusesEmptyArgv(t *testing.T) {
	t.Parallel()
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	_, err := f.runs.Start(t.Context(), commandStartStep, nil, time.Minute, f.dir)
	commandStartRefused(t, err, "argv is empty")
	commandStartNothingStored(t, f)
}

// TestCommandRunStartRefusesMissingLimit: a run with no limit, zero or below, is refused and stores nothing.
func TestCommandRunStartRefusesMissingLimit(t *testing.T) {
	t.Parallel()
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	for _, limit := range []time.Duration{0, -time.Second} {
		_, err := f.runs.Start(t.Context(), commandStartStep, []string{"/bin/true"}, limit, f.dir)
		commandStartRefused(t, err, "--limit S is required and there is no default")
	}
	commandStartNothingStored(t, f)
}

// TestCommandRunStartRefusesRelativeDir: a run whose dir is not absolute is refused and stores nothing.
func TestCommandRunStartRefusesRelativeDir(t *testing.T) {
	t.Parallel()
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	_, err := f.runs.Start(t.Context(), commandStartStep, []string{"/bin/true"}, time.Minute, "relative")
	commandStartRefused(t, err, `dir "relative" is not absolute`)
	commandStartNothingStored(t, f)
}

// TestCommandRunStartRefusesDirMissingOnHost: a run whose dir is missing on the caller's host is refused with the host
// side refusal, and stores nothing.
func TestCommandRunStartRefusesDirMissingOnHost(t *testing.T) {
	t.Parallel()
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	missing := filepath.Join(f.dir, "missing")
	_, err := f.runs.Start(t.Context(), commandStartStep, []string{"/bin/true"}, time.Minute, missing)
	commandStartRefused(t, err, fmt.Sprintf("dir %s is missing on %s", missing, commandStartHost))
	if !errors.Is(err, errCommandHostSide) {
		t.Fatalf("Start error = %v, want the host side refusal", err)
	}
	commandStartNothingStored(t, f)
}

// TestCommandRunStartRefusesHostWithoutGatePool: a run on a host whose pool files declare no gate pool is refused with
// the host side refusal, names the machine pool file, and stores nothing.
func TestCommandRunStartRefusesHostWithoutGatePool(t *testing.T) {
	t.Parallel()
	f := newCommandStartFixture(t, stepGatePoolsText("other"))
	_, err := f.runs.Start(t.Context(), commandStartStep, []string{"/bin/true"}, time.Minute, f.dir)
	commandStartRefused(t, err, `declares the "gate" pool`)
	if !strings.Contains(err.Error(), f.machine) {
		t.Fatalf("Start error = %q, want it to name the machine pool file %s", err, f.machine)
	}
	if !errors.Is(err, errCommandHostSide) {
		t.Fatalf("Start error = %v, want the host side refusal", err)
	}
	commandStartNothingStored(t, f)
}

// TestCommandRunStartRefusesBareProgram: a run whose argv[0] is a bare name, which commandArgv refuses, is refused and
// stores nothing.
func TestCommandRunStartRefusesBareProgram(t *testing.T) {
	t.Parallel()
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	_, err := f.runs.Start(t.Context(), commandStartStep, []string{"true"}, time.Minute, f.dir)
	commandStartRefused(t, err, "must be a path, absolute or relative to the directory")
	commandStartNothingStored(t, f)
}

// TestCommandRunStartRefusesUnknownCaller: a caller that is no step has no host, so the run is refused with the host
// side refusal and stores nothing.
func TestCommandRunStartRefusesUnknownCaller(t *testing.T) {
	t.Parallel()
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	_, err := f.runs.Start(t.Context(), "step-unknown", []string{"/bin/true"}, time.Minute, f.dir)
	commandStartRefused(t, err, "step-unknown is no step orrery started")
	if !errors.Is(err, errCommandHostSide) {
		t.Fatalf("Start error = %v, want the host side refusal", err)
	}
	commandStartNothingStored(t, f)
}

// TestCommandRunStartStoresRunAnswersIDAndLaunchesOnce: an accepted run is stored with its command, its run, its host,
// its dir, its limit and its caller, answers the id c and its row id, and is launched once with the stored run.
func TestCommandRunStartStoresRunAnswersIDAndLaunchesOnce(t *testing.T) {
	t.Parallel()
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	argv := []string{"/bin/true", "ok"}
	id, err := f.runs.Start(t.Context(), commandStartStep, argv, 90*time.Second, f.dir)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	launched := <-f.launched

	stored, err := f.store.OpenCommandRuns(t.Context())
	if err != nil {
		t.Fatalf("OpenCommandRuns: %v", err)
	}
	if len(stored) != 1 {
		t.Fatalf("stored %d command runs, want one", len(stored))
	}
	row := stored[0]
	if want := "c" + strconv.FormatInt(row.ID, 10); id != want {
		t.Fatalf("Start id = %q, want %q", id, want)
	}
	if row.Caller != commandStartStep || row.Host != commandStartHost || row.Dir != f.dir {
		t.Fatalf("stored caller, host and dir = %q, %q, %q, want %q, %q, %q",
			row.Caller, row.Host, row.Dir, commandStartStep, commandStartHost, f.dir)
	}
	if !reflect.DeepEqual(row.Argv, argv) || !reflect.DeepEqual(row.Run, argv) {
		t.Fatalf("stored argv and run = %q and %q, want %q for both", row.Argv, row.Run, argv)
	}
	if row.Limit != 90*time.Second || row.State != store.CommandQueued || !row.Created.Equal(commandStartTime()) {
		t.Fatalf("stored limit, state and created = %v, %q, %v, want 90s, queued, %v",
			row.Limit, row.State, row.Created, commandStartTime())
	}
	if launched.ID != row.ID {
		t.Fatalf("launched run id = %d, want the stored run id %d", launched.ID, row.ID)
	}
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("launch was called %d times, want once", n)
	}
}

func TestCommandRunDirector(t *testing.T) {
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	ctx := t.Context()
	err := f.store.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: "director", Host: commandStartHost, Dir: f.dir, State: "working"},
		store.EngineAdd{ID: "idle", Host: commandStartHost, Dir: f.dir, State: "idle"},
	}, commandStartTime())
	if err != nil {
		t.Fatal(err)
	}
	run := func(id string) (string, error) {
		return f.runs.Start(ctx, id, []string{"/bin/true"}, time.Minute, f.dir)
	}
	if _, err = run("idle"); !errors.Is(err, ErrCommandRefused) {
		t.Fatal("accepted inactive caller", err)
	}
	commandStartNothingStored(t, f)
	id, err := run("director")
	if err != nil {
		t.Fatal(err)
	}
	launched := <-f.launched
	if launched.Caller != "director" || launched.Host != commandStartHost {
		t.Fatal(launched)
	}
	saved, err := f.store.SignalRequest(ctx, id)
	if err != nil || saved.GetProvenance().GetSession() != "director" ||
		saved.GetProvenance().GetProject() != "session:director" {
		t.Fatal(saved, err)
	}
	scope, err := resolveSignal(ctx, f.store, store.EpicCaller{Session: "director"})
	if err != nil || !scope.allows(saved.Provenance.Project) || scope.allows("session:other") || scope.Fleet {
		t.Fatalf("director cannot inspect own request in isolation: %+v %v", scope, err)
	}
}

func TestSessionCommandGuidance(t *testing.T) {
	for _, step := range []bool{false, true} {
		for _, h := range []string{"claude", "codex"} {
			sp := spawnSpec{step: step, harness: h, appendSystemPrompt: "Existing instructions."}
			got := sp.launchSpec("session", "dir").AppendSystemPrompt
			for _, want := range []string{"Existing instructions.", "orrery command run --limit", "uncertain", "Warden", "command_start", "command_wait", "command_end", "command_result", "omit unknown"} {
				if !strings.Contains(got, want) {
					t.Errorf("step %v %s missing %q", step, h, want)
				}
			}
		}
	}
}
