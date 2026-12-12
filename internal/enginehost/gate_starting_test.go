package enginehost

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// startingGateEnviron returns the environment a gate's grant request is built in: a pool file that declares the default
// gate pool, so every gate's needs resolve.
func startingGateEnviron(t *testing.T) []string {
	t.Helper()
	home := t.TempDir()
	stepGateWriteFile(t, filepath.Join(home, "orrery", "pools.toml"), stepGatePoolsText(gates.DefaultPool))
	return gateEnv("XDG_CONFIG_HOME=" + home)
}

// TestStartingSizeGateGrantCarriesStarting checks that the grant request of a gate carries the starting requirement the
// gate declares: a step gate given as data, and a node check of an epic's gate, which reads the requirement from the
// epic's stored gate. A gate that declares none carries none.
func TestStartingSizeGateGrantCarriesStarting(t *testing.T) {
	t.Parallel()
	const epic = "demo-repo-0a1b2c3/starting-size"
	want := grants.Requirement{Cores: 2, MemBytes: 3 << 30, GPU: 1, VRAMBytes: 8 << 30}

	t.Run("step gate", func(t *testing.T) {
		t.Parallel()
		s := &Steps{environ: startingGateEnviron(t)}
		start := StepStart{
			ID: "step-1", Epic: epic, Workspace: t.TempDir(),
			CommandGate: &gates.Gate{
				Name: "build", Argv: []string{"scripts/build"}, Limit: time.Minute,
				Starting: gates.Requirement{Cores: 2, MemBytes: 3 << 30, GPU: 1, VRAMBytes: 8 << 30},
			},
		}
		gate, err := s.resolveStepGate(t.Context(), "local", hostexec.NewLocal(), start)
		if err != nil {
			t.Fatalf("resolve step gate: %v", err)
		}
		if gate.grant.Starting != want {
			t.Errorf("step gate grant Starting = %+v, want %+v", gate.grant.Starting, want)
		}
	})

	t.Run("node check", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		at := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
		if err := st.CreateEpic(t.Context(), store.ChangeRow{
			ID: epic, Repository: "/synthetic/repo", Title: "Starting", Intent: "Synthetic intent.", Care: "serious",
			Phase: "accepted", Created: at, Changed: at,
			Gates: []store.EpicGate{
				epicGateOf(startingBuildGate()),
				epicGateOf(&v1.EpicGate{Name: "lint", Argv: []string{"scripts/lint"}, Limit: 60}),
			},
		}); err != nil {
			t.Fatalf("CreateEpic: %v", err)
		}
		n := NewNodeChecks(NodeChecksConfig{Store: st, StateDir: t.TempDir(), Environ: startingGateEnviron(t)})

		req, err := n.request(t.Context(), hostexec.NewLocal(), "local", t.TempDir(), store.NodeCheck{
			ID: "check-1", Epic: epic, Gate: "build", Argv: []string{"scripts/build"},
		})
		if err != nil {
			t.Fatalf("node check grant request: %v", err)
		}
		if req.Starting != want {
			t.Errorf("node check grant Starting = %+v, want %+v", req.Starting, want)
		}

		req, err = n.request(t.Context(), hostexec.NewLocal(), "local", t.TempDir(), store.NodeCheck{
			ID: "check-2", Epic: epic, Gate: "lint", Argv: []string{"scripts/lint"},
		})
		if err != nil {
			t.Fatalf("node check of a gate with no starting requirement: %v", err)
		}
		if !req.Starting.IsZero() {
			t.Errorf("node check of a gate with no starting requirement Starting = %+v, want none", req.Starting)
		}
	})

	t.Run("node check of an undefined gate on an epic with no base", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		at := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
		const noBase = "demo-repo-0a1b2c3/starting-nobase"
		if err := st.CreateEpic(t.Context(), store.ChangeRow{
			ID: noBase, Repository: "/synthetic/repo", Title: "Starting", Intent: "Synthetic intent.", Care: "serious",
			Phase: "accepted", Created: at, Changed: at,
			Gates: []store.EpicGate{epicGateOf(startingBuildGate())},
		}); err != nil {
			t.Fatalf("CreateEpic: %v", err)
		}
		n := NewNodeChecks(NodeChecksConfig{Store: st, StateDir: t.TempDir(), Environ: startingGateEnviron(t)})

		req, err := n.request(t.Context(), hostexec.NewLocal(), "local", t.TempDir(), store.NodeCheck{
			ID: "check-3", Epic: noBase, Gate: "unit", Argv: []string{"/bin/true"},
		})
		if err != nil {
			t.Fatalf("node check of an undefined gate with no base: %v", err)
		}
		if !req.Starting.IsZero() {
			t.Errorf("node check of an undefined gate with no base Starting = %+v, want none", req.Starting)
		}
	})
}
