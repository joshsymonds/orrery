package enginehost

import (
	"testing"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

func TestPageSchedulePrimaryAfterRestart(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	page := map[string]string{protocol.HeaderPage: "1"}
	const primary = "/work/app"
	const linked = primary + ".worktrees/topic"
	rig.starter.linked = map[string]string{linked: primary}
	create := func(dir string) string {
		t.Helper()
		made, err := callWith(t.Context(), page, &orreryv1.SchedulesCreateRequest{
			Project: &orreryv1.ScheduleProject{Host: otherHost, Dir: dir},
			Title:   "Check", Prompt: cachePrompt, Timing: recurring("0 11 * * *"),
		}, rig.Create)
		if err != nil {
			t.Fatal(err)
		}
		return made.Schedule.Id
	}
	id := create(linked)
	create(primary + ".worktrees/independent")

	// No pane or live link lookup is needed to recover the stored membership.
	rig.starter.linked = nil
	rig.restart()
	list, err := callWith(t.Context(), page, &orreryv1.SchedulesListRequest{
		Project: &orreryv1.ScheduleProject{Host: otherHost, Dir: primary},
	}, rig.List)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Schedules) != 1 || list.Schedules[0].Id != id || list.Schedules[0].Project.Dir != linked ||
		list.Schedules[0].PrimaryDir != primary {
		t.Fatalf("primary list = %v, want only %s at %s", list, id, linked)
	}
}
