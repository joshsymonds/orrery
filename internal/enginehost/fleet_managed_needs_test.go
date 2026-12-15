package enginehost

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFleetR9_ManagedNeeds(t *testing.T) {
	for _, tc := range []struct {
		name, entry, pool string
		count             int
	}{
		{"omitted", "omitted", "", 0},
		{"explicit-identical", "explicit-identical", "gate", 1},
		{"explicit-other", "explicit-other", "other", 2},
		{"workflow", "workflow", "", 0},
		{"evidence", "evidence capture", "", 0},
		{"reproduction", "reproduction", "", 0},
		{"command", "native agent command", "", 0},
		{"restart", "restart", "", 0},
		{"legacy", "legacy", "gate", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			labManaged(t, tc.entry, &managedNeedsProof{pool: tc.pool, count: tc.count})
		})
	}
}

type managedNeedsProof struct {
	pool  string
	count int
	use   fleet.Use
}

func (m *managedNeedsProof) configure(l *controllerLab, p *managedPort) string {
	l.cfg.Ingress.Resolve = func(ctx context.Context, v FleetInvocation) (FleetProvenance, error) {
		source, err := p.resolve(ctx, v)
		source.Routes = []grants.Route{{Runner: "run", Classes: []string{"fixed"}, Argv: []string{"/synthetic"}}}
		return source, err
	}
	start := l.cfg.PreStart
	l.cfg.PreStart = func(ctx context.Context, use fleet.Use) error {
		m.use = use
		return start(ctx, use)
	}
	if m.pool == "other" {
		l.adjust = func(inv *fleet.InventoryVersion) { inv.Inventory.Pools[0].Name = "other" }
	}
	if m.count == 0 {
		return "unrelated"
	}
	return m.pool
}

func (m *managedNeedsProof) choose(t *testing.T, turn labTurn, action fleet.Action) fleet.Action {
	t.Helper()
	w := turn.Waiting[0]
	routes := make([]string, 0, len(w.Eligible))
	for _, e := range w.Eligible {
		place := e.Placement
		routes = append(routes, place.Destination.MachineId)
		if len(place.Members) != m.count {
			t.Fatal(place)
		}
		for _, member := range place.Members {
			if member.Host != "origin" || member.Pool != m.pool {
				t.Fatal(member)
			}
		}
		if place.Destination.MachineId == "roomy" {
			action.Placement = &place
			action.Reason = "choose authorized remote worker"
		}
	}
	slices.Sort(routes)
	want := []string{"origin", "roomy"}
	if m.count == 1 {
		want = []string{"origin", "origin"}
	}
	if m.count == 2 {
		want = []string{"origin"}
	}
	if !slices.Equal(routes, want) {
		t.Fatalf("eligible=%v want=%v findings=%v", routes, want, w.Findings)
	}
	t.Logf(
		"eligible=%v selected=%s members=%v",
		routes,
		action.Placement.Destination.MachineId,
		action.Placement.Members,
	)
	return action
}

func (m *managedNeedsProof) verify(t *testing.T, launches int) {
	t.Helper()
	dest := "roomy"
	if m.count > 0 {
		dest = "origin"
	}
	a := m.use.Attempt
	if a.GrantID == "" || a.Machine.GetMachineId() != dest || len(m.use.Placement.Members) != m.count || launches != 1 {
		t.Fatal(m.use, launches)
	}
	t.Logf("grant=%s destination=%s launches=%d", a.GrantID, dest, launches)
}

func labResolvedStep(t *testing.T, l *controllerLab, p *managedPort, entry string) *stepRun {
	t.Helper()
	ctx := t.Context()
	f := newStepGateFixture(t)
	f.steps.pools = p.ingress
	f.steps.environ = l.cfg.Commands.Environ
	repo, rev := captureTestRepo(t)
	def := gates.Definition{Name: "unit", Argv: []string{"/bin/true"}, Limit: 300, Cores: 2}
	switch entry {
	case "explicit-identical":
		def.Needs = []gates.Need{{Pool: "gate", Count: 1}}
	case "explicit-other":
		def.Needs = []gates.Need{{Pool: "other", Count: 2}}
	}
	gate, err := gates.Define(def)
	if err != nil {
		t.Fatal(err)
	}
	start := stepCommandGateStart(repo, &gate)
	if entry == "omitted" {
		file := filepath.Join(t.TempDir(), "gates.toml")
		stepGateWriteFile(t, file, "[gates.unit]\nargv = [\"/bin/true\"]\nlimit = 300\n")
		start = stepGateNamedStart(repo, "unit", file)
	}
	start.ID, start.Task = nodeCheckStepID, "T5"
	resolved, err := f.steps.resolveStepGate(ctx, "origin", p.host, start)
	if err != nil {
		t.Fatal(err)
	}
	add := store.StepAdd{
		ID:        start.ID,
		Task:      start.Task,
		Agent:     "worker",
		Prompt:    "test",
		Host:      "origin",
		Workspace: repo,
		Gate:      resolved.argv,
		GateName:  resolved.name,
		GateNeeds: resolved.needs,
	}
	if entry == "legacy" {
		add.GateNeeds = []store.StepNeed{{Pool: "gate", Count: 1}}
	}
	if err := f.store.ApplyEngine(ctx, []store.EngineOp{add}, l.clk.Now()); err != nil {
		t.Fatal(err)
	}
	if entry == "restart" || entry == "legacy" {
		row, err := f.store.Step(ctx, start.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(row.GateNeeds, add.GateNeeds) || len(row.GateNeeds) != 1 {
			t.Fatal(row.GateNeeds)
		}
		state, err := f.steps.readoptHostState(row, p.host)(ctx)
		if err != nil {
			t.Fatal(err)
		}
		resolved.grant = state.grant
	}
	return &stepRun{watch: newStepWatch(l.clk.Now(), time.Minute), stepRunConfig: stepRunConfig{
		id:        start.ID,
		task:      start.Task,
		dir:       repo,
		host:      p.host,
		grant:     resolved.grant,
		pools:     p.ingress,
		writer:    f.steps.writer,
		gate:      resolved.argv,
		gateLimit: resolved.limit,
		gateName:  resolved.name,
		now:       l.clk.Now,
		stateDir:  gateShortStateDir(t),
	}, roundCommit: rev}
}
