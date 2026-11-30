package server

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// releaseVersionStore is the epic store a release version test serves: epicStoreFake's stored epics, each listed with
// the release tag it holds, as the engine's ListEpics lists a summary with its epic's tag.
type releaseVersionStore struct {
	*epicStoreFake
}

// ListEpics lists the stored epics as epicStoreFake does, and sets each summary's release tag to its stored epic's.
func (f releaseVersionStore) ListEpics(
	ctx context.Context,
	req *connect.Request[enginev1.ListEpicsRequest],
) (*connect.Response[enginev1.ListEpicsResponse], error) {
	resp, err := f.epicStoreFake.ListEpics(ctx, req)
	if err != nil {
		return nil, err
	}
	tags := make(map[string]string, len(f.stored))
	for _, epic := range f.stored {
		tags[epic.GetContract().GetId()] = epic.GetReleaseTag()
	}
	for _, summary := range resp.Msg.GetEpics() {
		summary.ReleaseTag = tags[summary.GetId()]
	}
	return resp, nil
}

// TestEpicReleaseVersionServedOnListAndGet answers the release tag of two stored epics through List and Get: a released
// epic whose tag step named a tag serves that tag, and an epic with no tag step serves none.
func TestEpicReleaseVersionServedOnListAndGet(t *testing.T) {
	t.Parallel()
	tagged := storedEpicOf("repoa/tagged", "released", epicsAgo(time.Hour))
	tagged.ReleaseTag = "v0.1.4"
	untagged := storedEpicOf("repoa/untagged", "accepted", epicsAgo(2*time.Hour))
	client := epicStoreServe(t, &epicsFake{}, releaseVersionStore{
		&epicStoreFake{stored: []*enginev1.StoredEpic{tagged, untagged}},
	})

	want := map[string]string{"repoa/tagged": "v0.1.4", "repoa/untagged": ""}
	listed := make(map[string]string, len(want))
	for _, epic := range epicsList(t, client) {
		listed[epic.GetId()] = epic.GetReleaseTag()
	}
	for id, tag := range want {
		if got, ok := listed[id]; !ok || got != tag {
			t.Errorf("List %s release tag = %q (listed %t), want %q", id, got, ok, tag)
		}
		if got := epicsGet(t, client, id).GetEpic().GetReleaseTag(); got != tag {
			t.Errorf("Get %s release tag = %q, want %q", id, got, tag)
		}
	}
}
