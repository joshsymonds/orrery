package delivery

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestScheduleOnlyShipper(t *testing.T) {
	y := newYard(t)
	project := localProject(y.repo)
	schedule := store.Schedule{
		ID:          "later",
		ProjectHost: y.host,
		ProjectDir:  y.repo,
		Data:        []byte(`{"status":"paused"}`),
	}
	if ok, err := y.db.CreateSchedule(t.Context(), schedule); err != nil || !ok {
		t.Fatal("create schedule", err)
	}
	web, phone, _ := threadClients(t, y, true)
	id := oneProject(t, web, project, 0)
	stream := phone.open(t, id)
	defer stream.Close()
	if got := nextThread(t, stream); got.State.GetSession().GetRepositoryId() != project.key() || len(got.Items) != 0 {
		t.Fatal("wrong idle Shipper", got)
	}
}
