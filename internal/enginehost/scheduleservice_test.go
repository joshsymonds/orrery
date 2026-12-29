package enginehost

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/protocol"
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
		made, err := callWith(t.Context(), page, &vadav1.SchedulesCreateRequest{
			Project: &vadav1.ScheduleProject{Host: otherHost, Dir: dir},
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
	list, err := callWith(t.Context(), page, &vadav1.SchedulesListRequest{
		Project: &vadav1.ScheduleProject{Host: otherHost, Dir: primary},
	}, rig.List)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Schedules) != 1 || list.Schedules[0].Id != id || list.Schedules[0].Project.Dir != linked ||
		list.Schedules[0].PrimaryDir != primary {
		t.Fatalf("primary list = %v, want only %s at %s", list, id, linked)
	}
}

func TestPageScheduleOfflineCheckout(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	page := map[string]string{protocol.HeaderPage: "1"}
	const primary = "/work/app"
	const linked = primary + ".worktrees/topic"
	rig.starter.away[otherHost] = true
	made, err := callWith(t.Context(), page, &vadav1.SchedulesCreateRequest{
		Project: &vadav1.ScheduleProject{Host: otherHost, Dir: linked},
		Title:   "Check", Prompt: cachePrompt, Timing: recurring("0 11 * * *"),
	}, rig.Create)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		list, err := callWith(t.Context(), page, &vadav1.SchedulesListRequest{TrimEnded: true}, rig.List)
		if err != nil {
			t.Fatal(err)
		}
		if len(list.Schedules) != 1 || list.Schedules[0].Id != made.Schedule.Id ||
			list.Schedules[0].Project.Dir != linked || list.Schedules[0].Effective.Dir != linked ||
			list.Schedules[0].PrimaryDir != want {
			t.Fatalf("page inventory = %v, want primary %q with original checkout", list, want)
		}
	}
	check("")
	report := func(root string) {
		t.Helper()
		data, err := proto.Marshal(&fleetv1.Heartbeat{Checkouts: map[string]string{linked: root}})
		if err != nil {
			t.Fatal(err)
		}
		if err := rig.st.SaveHostReport(t.Context(), otherHost, time.Unix(1, 0), data); err != nil {
			t.Fatal(err)
		}
		rig.restart()
	}
	delete(rig.starter.away, otherHost)
	report(primary)
	check(primary)
	report(linked)
	check("")
}
