package enginehost

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// assertGrantNames fails t unless req names epic as the epic it runs for and ref as its unit.
func assertGrantNames(t *testing.T, req grants.Request, epic, ref string) {
	t.Helper()
	if req.Epic != epic || req.Ref != ref {
		t.Errorf("grant request names epic %q and unit %q, want epic %q and unit %q", req.Epic, req.Ref, epic, ref)
	}
}

// TestGateGrantNamesEpic checks that the grant request of each gate orreryd launches names the epic it runs for and the unit
// it runs as: a capture its capture id, a step gate its step id and a node check its node check id.
func TestGateGrantNamesEpic(t *testing.T) {
	t.Parallel()
	const epic = "orrery-0668c87/epic-grant"
	home := t.TempDir()
	stepGateWriteFile(t, filepath.Join(home, "orrery", "pools.toml"), stepGatePoolsText(gates.DefaultPool))
	environ := gateEnv("XDG_CONFIG_HOME=" + home)

	t.Run("capture", func(t *testing.T) {
		t.Parallel()
		c := evidenceCaptureFor(t, &fakeGatePools{}).forEpic(epic)
		req, err := c.captureGrantRequest(t.Context(), t.TempDir(), "capture-1", evidenceCaptureItem())
		if err != nil {
			t.Fatalf("capture grant request: %v", err)
		}
		assertGrantNames(t, req, epic, "capture-1")
	})

	t.Run("step gate", func(t *testing.T) {
		t.Parallel()
		s := &Steps{environ: environ}
		start := StepStart{
			ID: "step-1", Epic: epic, Workspace: t.TempDir(),
			CommandGate: &gates.Gate{Name: "unit", Argv: []string{"/bin/true"}, Limit: time.Minute},
		}
		gate, err := s.resolveStepGate(t.Context(), "local", hostexec.NewLocal(), start)
		if err != nil {
			t.Fatalf("resolve step gate: %v", err)
		}
		assertGrantNames(t, gate.grant, epic, "step-1")
	})

	t.Run("node check", func(t *testing.T) {
		t.Parallel()
		n := NewNodeChecks(NodeChecksConfig{StateDir: t.TempDir(), Environ: environ})
		check := store.NodeCheck{ID: "check-1", Epic: epic, Argv: []string{"/bin/true"}}
		req, err := n.request(t.Context(), hostexec.NewLocal(), "local", t.TempDir(), check)
		if err != nil {
			t.Fatalf("node check grant request: %v", err)
		}
		assertGrantNames(t, req, epic, "check-1")
	})
}
