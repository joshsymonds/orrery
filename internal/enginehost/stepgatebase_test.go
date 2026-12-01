package enginehost

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepGateBaseStale is the ORRERY_GATE_BASE every case's configured environ carries, as orreryd's own environment
// might. No gate, node check or capture may run with it.
const stepGateBaseStale = "ORRERY_GATE_BASE=inherited-stale"

// stepGateBaseLaunches is a Host that records the environment of each Launch it receives, then delegates the Launch to
// the Host it wraps, a hostexectest.Recorder in the remote case.
type stepGateBaseLaunches struct {
	hostexec.Host

	// mu guards envs.
	mu   sync.Mutex
	envs [][]string
}

// Launch records the environment of the Launch, then delegates it to the Host it wraps.
func (h *stepGateBaseLaunches) Launch(ctx context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	h.mu.Lock()
	h.envs = append(h.envs, slices.Clone(cfg.Env))
	h.mu.Unlock()
	return h.Host.Launch(ctx, cfg)
}

// launchEnvs returns the environment of each Launch recorded so far, in order.
func (h *stepGateBaseLaunches) launchEnvs() [][]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.envs)
}

// stepGateBaseIn returns the entries of env that name ORRERY_GATE_BASE, in order.
func stepGateBaseIn(env []string) []string {
	var named []string
	for _, entry := range env {
		if strings.HasPrefix(entry, "ORRERY_GATE_BASE=") {
			named = append(named, entry)
		}
	}
	return named
}

// stepGateBaseWritten returns the environment a command wrote to path with env, one entry to a line, and fails the test
// when no environment was written.
func stepGateBaseWritten(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the command did not write its environment: %v", err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// stepGateBaseConfig returns a configure func that makes the fixture's step a writing step in dir, starting at start,
// whose done gate is gate and runs on host. Its environ is stepDoneWriting's with stepGateBaseStale added.
func stepGateBaseConfig(dir, start string, gate []string, host hostexec.Host) func(*stepRunConfig) {
	configure := stepDoneWriting(dir, start, gate, time.Minute, &fakeGatePools{})
	return func(cfg *stepRunConfig) {
		configure(cfg)
		cfg.environ = append(cfg.environ, stepGateBaseStale)
		cfg.host = host
	}
}

// TestStepGateBaseLocalDoneGateSeesItsStart runs a writing step on this machine whose done return is green. Its gate
// writes its environment, which names ORRERY_GATE_BASE once, with the commit the step started at and not the stale
// value.
func TestStepGateBaseLocalDoneGateSeesItsStart(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	marker := filepath.Join(t.TempDir(), "environ")
	gate := stepDoneScript(t, fmt.Sprintf("env > %q", marker))
	f := newStepDoneFixture(t, stepGateBaseConfig(dir, start, []string{gate}, hostexec.NewLocal()))
	_, done := f.start(t)

	f.run.Return(stepDoneReturn(commit))
	waitRunEnd(t, done)

	if row := f.row(t); row.End != stepLoopEndDone {
		t.Fatalf("end = %q, want done for a green gate", row.End)
	}
	want := []string{"ORRERY_GATE_BASE=" + start}
	if got := stepGateBaseIn(stepGateBaseWritten(t, marker)); !slices.Equal(got, want) {
		t.Errorf("gate environment names %q, want %q once", got, want)
	}
}

// TestStepGateBaseRemoteDoneGateCarriesItsStart runs a writing step whose gate is launched through a remote host, which
// is a hostexectest.Recorder over this machine. The recorded Launch's environment names ORRERY_GATE_BASE once, with the
// commit the step started at.
func TestStepGateBaseRemoteDoneGateCarriesItsStart(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	gate := stepDoneScript(t, "exit 0")
	_, b, _ := hostRoutingGatesHosts()
	host := &stepGateBaseLaunches{Host: b}
	f := newStepDoneFixture(t, stepGateBaseConfig(dir, start, []string{gate}, host))
	_, done := f.start(t)

	f.run.Return(stepDoneReturn(commit))
	waitRunEnd(t, done)

	if row := f.row(t); row.End != stepLoopEndDone {
		t.Fatalf("end = %q, want done for a green gate", row.End)
	}
	launches := host.launchEnvs()
	if len(launches) != 1 {
		t.Fatalf("host launched %d times, want the gate's one launch", len(launches))
	}
	want := []string{"ORRERY_GATE_BASE=" + start}
	if got := stepGateBaseIn(launches[0]); !slices.Equal(got, want) {
		t.Errorf("recorded Launch environment names %q, want %q once", got, want)
	}
}

// TestStepGateBaseNoStartGateRunsWithNone runs a writing step's gate with no start commit. The done path never reaches
// a gate with an empty start, since its ancestry check fails first, so the gate is launched as the done path launches
// it, through runDoneGate. Its environment names no ORRERY_GATE_BASE.
func TestStepGateBaseNoStartGateRunsWithNone(t *testing.T) {
	t.Parallel()
	dir, _ := stepDoneRepo(t)
	marker := filepath.Join(t.TempDir(), "environ")
	gate := stepDoneScript(t, fmt.Sprintf("env > %q", marker))
	f := newStepDoneFixture(t, stepGateBaseConfig(dir, "", []string{gate}, hostexec.NewLocal()))

	result, err := f.run.runDoneGate(t.Context(), 1)
	if err != nil {
		t.Fatalf("runDoneGate: %v", err)
	}
	if result.Exit != 0 {
		t.Fatalf("gate exit = %d, want 0", result.Exit)
	}
	if got := stepGateBaseIn(stepGateBaseWritten(t, marker)); len(got) != 0 {
		t.Errorf("gate environment names %q, want no ORRERY_GATE_BASE", got)
	}
}

// TestStepGateBaseNodeCheckRunsWithNone runs a node check whose command writes its environment. The check's gate runs
// with no ORRERY_GATE_BASE, though the environ the checks are configured with names one.
func TestStepGateBaseNodeCheckRunsWithNone(t *testing.T) {
	t.Parallel()
	f := nodeCheckSetupWith(t, func(cfg *NodeChecksConfig) {
		cfg.Environ = append(cfg.Environ, stepGateBaseStale)
	})
	marker := filepath.Join(t.TempDir(), "environ")
	argv := []string{"/bin/sh", "-c", fmt.Sprintf("env > %q", marker)}
	if _, err := f.checks.Run(t.Context(), nodeCheckOf(f.head, 60, argv...)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	nodeCheckEnded(t, f.ended)

	got := nodeCheckStored(t, f.st)
	if got.State != store.NodeEnded || got.NotRun != "" || got.TimedOut || got.Exit != 0 {
		t.Fatalf("stored check = %+v, want ended with exit 0", got)
	}
	if named := stepGateBaseIn(stepGateBaseWritten(t, marker)); len(named) != 0 {
		t.Errorf("node check environment names %q, want no ORRERY_GATE_BASE", named)
	}
}

// TestStepGateBaseEvidenceCaptureRunsWithNone runs an evidence capture whose command writes its environment. The
// capture's gate runs with no ORRERY_GATE_BASE, though the environ the capture is configured with names one.
func TestStepGateBaseEvidenceCaptureRunsWithNone(t *testing.T) {
	t.Parallel()
	repo, head := evidenceCaptureRepo(t)
	c := evidenceCaptureFor(t, &fakeGatePools{}, stepGateBaseStale)
	marker := filepath.Join(t.TempDir(), "environ")
	item := evidence.Item{Capture: []string{"/bin/sh", "-c", fmt.Sprintf("env > %q", marker)}, Limit: 60}

	got, err := c.run(t.Context(), repo, head, "base", item, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if got.NotCaptured != "" || got.Exit != 0 {
		t.Fatalf("capture = %+v, want exit 0 and captured", got)
	}
	if named := stepGateBaseIn(stepGateBaseWritten(t, marker)); len(named) != 0 {
		t.Errorf("capture environment names %q, want no ORRERY_GATE_BASE", named)
	}
}
