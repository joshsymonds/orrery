package build

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestOrdinaryGateOwner(t *testing.T) {
	t.Parallel()
	task := ordinaryTask(store.TaskBuild{})
	task.Gate = "check"
	gate := gates.Gate{Name: task.Gate, Always: true, Argv: []string{"scripts/check"}}
	epic := store.ChangeRow{Tasks: []store.ChangeTask{task}, DoneGates: []string{task.Gate}}
	if !integrationOwnsGate(epic, task, gate) {
		t.Fatal("repeated the mandatory integration gate")
	}
	for name, edit := range map[string]func(*store.ChangeRow, *gates.Gate){
		"optional":    func(_ *store.ChangeRow, g *gates.Gate) { g.Always = false },
		"different":   func(e *store.ChangeRow, _ *gates.Gate) { e.DoneGates = []string{"other"} },
		"other tasks": func(e *store.ChangeRow, _ *gates.Gate) { e.Tasks = append(e.Tasks, store.ChangeTask{Seq: 3}) },
		"review":      func(e *store.ChangeRow, _ *gates.Gate) { e.ReviewGates = []string{"floor"} },
	} {
		e, g := epic, gate
		edit(&e, &g)
		if integrationOwnsGate(e, task, g) {
			t.Error("withheld task gate", name)
		}
	}
}
