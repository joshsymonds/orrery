package store

import (
	"context"
	"reflect"
	"testing"
)

// TestEpicRowsTypedStoresFailureVerbAndPremiseSurvivalAndReadsThemBack: an epic created with a failure's verb, one
// failure with no verb, and premises that survive and cannot survive, reads each back in its own row.
func TestEpicRowsTypedStoresFailureVerbAndPremiseSurvivalAndReadsThemBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = "orrery-1a2b3c4/epic-typed"
	yes, no := true, false
	row := fullEpic(id)
	row.Failures[0].Verb = "prevent"
	row.Failures[1].Verb = "accept"
	row.Premises[0].Survives = &yes
	row.Premises[1].Survives = &no
	createEpic(t, s, row)

	got, err := s.Epic(ctx, id)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	wantFailures := []EpicFailure{
		{ID: "F1", Text: "Rows come back reordered", Rating: "serious", Verb: "prevent", Response: "Order by position"},
		{ID: "F2", Text: "A decision changes later", Rating: "severe", Verb: "accept", Response: "No update query"},
	}
	if !reflect.DeepEqual(got.Failures, wantFailures) {
		t.Errorf("Failures round trip differs:\n got %+v\nwant %+v", got.Failures, wantFailures)
	}
	wantPremises := []EpicPremise{
		{ID: "P1", Text: "Position keeps insertion order", IfWrong: "Sort by rowid", Survives: &yes},
		{ID: "P2", Text: "Seeds arrive in order", IfWrong: "Refuse unordered seeds", Survives: &no},
	}
	if !reflect.DeepEqual(got.Premises, wantPremises) {
		t.Errorf("Premises round trip differs:\n got %+v\nwant %+v", got.Premises, wantPremises)
	}
}
