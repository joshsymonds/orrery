package main

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

func TestPruneKeepsOpenDesignOrigins(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opt, calls := storetest.Counting()
	st := countedControllerStore(t, opt)
	start := time.Unix(1_700_000_000, 0)
	if err := st.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: "director", State: "idle"},
		store.EngineAdd{ID: "original", State: "idle"},
		store.EngineAdd{ID: "unrelated", State: "idle"},
	}, start); err != nil {
		t.Fatal(err)
	}
	save := func(id, director string, version int64, closed bool) {
		t.Helper()
		data, err := proto.Marshal(&v1.DeliveryRecord{
			Conversation: id,
			Design:       &v1.Design{Agreements: []*v1.AgreeRequest{{}}, DirectorSession: director},
		})
		if err != nil {
			t.Fatal(err)
		}
		row := store.DeliveryRecord{ID: "design-" + id, Version: version, Data: data, Closed: closed}
		if err := st.SaveDeliveryVersion(ctx, row, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	save("director", "director", 1, false)
	save("original", "", 1, false) // An older agreement still eligible for transfer.

	// Tidy also runs when the daemon serves no sessions.
	tidyCtx, stop := context.WithCancel(ctx)
	ticks := make(chan time.Time)
	done := startTidy(tidyCtx, st, nil, ticks, slog.New(slog.DiscardHandler), true)
	defer func() {
		stop()
		<-done
	}()
	now := start.Add(store.EventRetention + time.Hour)
	if err := st.Prune(ctx, now); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"director", "original"} {
		if _, err := st.EngineSession(ctx, id); err != nil {
			t.Errorf("open Design lost %s: %v", id, err)
		}
	}
	if _, err := st.EngineSession(ctx, "unrelated"); !errors.Is(err, store.ErrNoEngineSession) {
		t.Errorf("unrelated session after prune: %v", err)
	}
	save("director", "director", 2, true)
	if err := st.Prune(ctx, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EngineSession(ctx, "director"); !errors.Is(err, store.ErrNoEngineSession) {
		t.Errorf("closed Design's session after prune: %v", err)
	}
	// A broken snapshot must not turn a failed lookup into permission to delete.
	broken := store.DeliveryRecord{ID: "broken", Version: 1, Data: []byte{0xff}}
	if err := st.SaveDeliveryVersion(ctx, broken, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.Prune(ctx, now); err == nil {
		t.Error("expected an error reading the broken snapshot")
	}
	if _, err := st.EngineSession(ctx, "original"); err != nil {
		t.Errorf("lost origin on snapshot error: %v", err)
	}
	if n := calls.Reads("DeliveryHistory"); n != 0 {
		t.Errorf("prune read Design history %d times", n)
	}
}
