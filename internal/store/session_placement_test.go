package store

import (
	"testing"
	"time"
)

func TestPlacementReasonTracksActualSession(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	now := engineNowAt()
	add := EngineAdd{ID: "active", Host: "a", State: "idle", PlacementReason: "Default"}
	stale := EngineAdd{ID: "stale", PlacementReason: "Old"}
	if err := s.ApplyEngine(ctx, []EngineOp{add, stale}, now); err != nil {
		t.Fatal(err)
	}
	check := func(id, want string) {
		t.Helper()
		row, err := s.EngineSession(ctx, id)
		if err != nil || row.PlacementReason != want {
			t.Fatalf("%s placement reason %q, %v, want %q", id, row.PlacementReason, err, want)
		}
	}
	later := now.Add(EventRetention + time.Hour)
	move := SavePlacement{Placement: SessionPlacement{
		ID: add.ID, Source: SessionLocation{Host: "a"}, Desired: SessionLocation{Host: "b"},
	}}
	if err := s.ApplyEngine(ctx, []EngineOp{move}, later); err != nil {
		t.Fatal(err)
	}
	if err := s.Prune(ctx, later); err != nil {
		t.Fatal(err)
	}
	check(add.ID, "Default")
	if err := s.ApplyEngine(ctx, []EngineOp{EngineAdd{ID: stale.ID}}, later); err != nil {
		t.Fatal(err)
	}
	check(stale.ID, "")
	// A session copied from a previous schema has no reason row to update.
	legacy := SavePlacement{Switch: true, Placement: SessionPlacement{
		ID: stale.ID, Desired: SessionLocation{Host: "c"},
	}}
	if err := s.ApplyEngine(ctx, []EngineOp{legacy}, later); err != nil {
		t.Fatal(err)
	}
	check(stale.ID, "Owner move")

	p, err := s.Placement(ctx, add.ID)
	if err != nil {
		t.Fatal(err)
	}
	move = SavePlacement{Placement: p, Switch: true}
	if err := s.ApplyEngine(ctx, []EngineOp{move, add}, later); err == nil {
		t.Fatal("duplicate add succeeded")
	}
	check(add.ID, "Default")
	if err := s.ApplyEngine(ctx, []EngineOp{move}, later); err != nil {
		t.Fatal(err)
	}
	check(add.ID, "Owner move")
}
