package store

import (
	"context"
	"testing"
	"time"
)

// gateCheckEpic is the epic the gate test's checks belong to, and gateCheckStep the step the test's step check belongs
// to.
const (
	gateCheckEpic = "repo/gate-epic"
	gateCheckStep = "step-gate"
)

// TestProcessRunTestsNodeCheckGate checks the gate a node check names. A check stored with a gate reads it back from
// each read of checks, and a check stored before migration 00199_node_check_gate.sql, which adds the gate column, reads
// back with no gate, since the migration gives every stored check the empty gate.
func TestProcessRunTestsNodeCheckGate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// The check stored before the migration is stored by the schema of version 198, which has no gate column.
	s, provider := storeAtVersion(t, 198)
	if _, err := s.fixtureExec(ctx, `INSERT INTO epic_node_checks
		(id, epic, path, revision, argv, limit_seconds, needs, state, created)
		VALUES ('old', ?, 'lint', 'rev-1', '["./bin/lint"]', 60, '[]', 'running', 1700000000)`, gateCheckEpic,
	); err != nil {
		t.Fatalf("insert node check at version 198: %v", err)
	}
	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("migrate up to version 199: %v", err)
	}
	// The store's queries read every column of the newest schema, so the later migrations run before the check is read.
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("migrate up past version 199: %v", err)
	}
	old, err := s.NodeCheck(ctx, "old")
	if err != nil {
		t.Fatalf("NodeCheck old: %v", err)
	}
	if old.Gate != "" {
		t.Errorf("gate of a check stored before migration 00199 = %q, want empty", old.Gate)
	}

	gated := NodeCheck{
		ID: "gate", Epic: gateCheckEpic, Step: gateCheckStep, Path: "lint", Revision: "rev-1",
		Argv: []string{"./bin/lint"}, Limit: 60, Gate: "lint",
	}
	if err = s.AddNodeCheck(ctx, gated, time.Unix(1700000500, 0)); err != nil {
		t.Fatalf("AddNodeCheck: %v", err)
	}
	if got, err := s.NodeCheck(ctx, "gate"); err != nil || got.Gate != "lint" {
		t.Errorf("NodeCheck gate = %q (err %v), want lint", got.Gate, err)
	}
	epicChecks, err := s.NodeChecks(ctx, gateCheckEpic)
	if err != nil {
		t.Fatalf("NodeChecks: %v", err)
	}
	requireCheckGate(t, "NodeChecks", epicChecks, "gate", "lint")
	stepChecks, err := s.StepNodeChecks(ctx, gateCheckStep)
	if err != nil {
		t.Fatalf("StepNodeChecks: %v", err)
	}
	requireCheckGate(t, "StepNodeChecks", stepChecks, "gate", "lint")
	openChecks, err := s.OpenNodeChecks(ctx)
	if err != nil {
		t.Fatalf("OpenNodeChecks: %v", err)
	}
	requireCheckGate(t, "OpenNodeChecks", openChecks, "gate", "lint")
}

// requireCheckGate fails unless the check with id in checks, read by the query named by read, has the gate want.
func requireCheckGate(t *testing.T, read string, checks []NodeCheck, id, want string) {
	t.Helper()
	for _, check := range checks {
		if check.ID == id {
			if check.Gate != want {
				t.Errorf("%s gate of %s = %q, want %q", read, id, check.Gate, want)
			}
			return
		}
	}
	t.Errorf("%s has no check %s", read, id)
}
