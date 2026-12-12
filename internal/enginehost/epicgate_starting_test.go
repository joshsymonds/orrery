package enginehost

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// startingBuildGate is a command gate of a contract that declares all four starting keys.
func startingBuildGate() *v1.EpicGate {
	return &v1.EpicGate{
		Name: "build", Argv: []string{"scripts/build"}, Limit: 60, Cores: 2, Memory: "3G", Gpu: 1, Vram: "8G",
	}
}

// startingWant returns the requirement startingBuildGate declares, as gates.Define reads it.
func startingWant() gates.Requirement {
	return gates.Requirement{Cores: 2, MemBytes: 3 << 30, GPU: 1, VRAMBytes: 8 << 30}
}

// TestStartingContractGateKeptThroughEpicCheck: a contract whose command gate declares a starting requirement passes the
// epic check, and the requirement is kept on the defined gate, on its store form and on the message it is served as. A
// gate that declares none keeps none.
func TestStartingContractGateKeptThroughEpicCheck(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	req := epicTestRequest(repo)
	req.Contract.Gates = append(req.Contract.Gates, startingBuildGate())
	if err := checkEpic(t.Context(), hostexec.NewLocal(), req.Contract, req.Decisions, epicTestGetenv); err != nil {
		t.Fatalf("checkEpic refused a contract whose gate declares a starting requirement: %v", err)
	}
	defined, err := checkEpicGates(req.Contract.Gates)
	if err != nil {
		t.Fatalf("checkEpicGates: %v", err)
	}
	if defined[2].Starting != startingWant() {
		t.Errorf("checkEpicGates Starting = %+v, want %+v", defined[2].Starting, startingWant())
	}
	if defined[0].Starting != (gates.Requirement{}) {
		t.Errorf("checkEpicGates gave a gate that declares none Starting %+v", defined[0].Starting)
	}
	stored := epicGateOf(startingBuildGate())
	if stored.Cores != 2 || stored.Memory != "3G" || stored.GPU != 1 || stored.VRAM != "8G" {
		t.Errorf("epicGateOf = %+v, want the four starting keys", stored)
	}
	served := epicGateMessage(stored)
	if served.GetCores() != 2 || served.GetMemory() != "3G" || served.GetGpu() != 1 || served.GetVram() != "8G" {
		t.Errorf("epicGateMessage = %+v, want the four starting keys", served)
	}
}

// TestStartingContractGateRefusedByKey: a contract gate whose starting value is malformed, or an agent gate that
// declares one, is refused by the epic check, naming the gate and its key.
func TestStartingContractGateRefusedByKey(t *testing.T) {
	t.Parallel()
	runEpicRefusals(t, stepGitTestRepo(t), []epicRefusal{
		{
			name: "malformed memory",
			mutate: func(req *epicCreate) {
				req.Contract.Gates = append(req.Contract.Gates, &v1.EpicGate{
					Name: "build", Argv: []string{"scripts/build"}, Limit: 60, Memory: "3GB",
				})
			},
			want: `gates[2]: gate "build": memory "3GB" is not a byte size with a binary K, M, G or T suffix, such as 3G`,
		},
		{
			name: "agent gate with gpu",
			mutate: func(req *epicCreate) {
				req.Contract.Gates[1].Gpu = 1
			},
			want: `gates[1]: gate "review": gpu cannot sit beside agent`,
		},
	})
}

// TestStartingContractGateStoredInDatabase: a command gate's starting requirement is written to the store and read back
// by an epic, so the epic's gates keep it across a restart.
func TestStartingContractGateStoredInDatabase(t *testing.T) {
	t.Parallel()
	st, _ := openStore(t)
	at := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	const id = "demo-repo-0a1b2c3/starting"
	if err := st.CreateEpic(t.Context(), store.ChangeRow{
		ID: id, Repository: "/synthetic/repo", Title: "Starting", Intent: "Synthetic intent.", Care: "serious",
		Phase: "accepted", Created: at, Changed: at, Gates: []store.EpicGate{epicGateOf(startingBuildGate())},
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	row, err := st.Epic(t.Context(), id)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	if len(row.Gates) != 1 {
		t.Fatalf("Epic has %d gates, want 1", len(row.Gates))
	}
	got := epicGateMessage(row.Gates[0])
	if got.GetCores() != 2 || got.GetMemory() != "3G" || got.GetGpu() != 1 || got.GetVram() != "8G" {
		t.Errorf("stored gate = %+v, want the four starting keys", got)
	}
	defined, err := gates.Define(gates.Definition{
		Name: "build", Argv: row.Gates[0].Argv, Limit: row.Gates[0].Limit, Cores: row.Gates[0].Cores,
		Memory: row.Gates[0].Memory, GPU: row.Gates[0].GPU, VRAM: row.Gates[0].VRAM,
	})
	if err != nil {
		t.Fatalf("Define of the stored gate: %v", err)
	}
	if defined.Starting != startingWant() {
		t.Errorf("Define of the stored gate Starting = %+v, want %+v", defined.Starting, startingWant())
	}
}
