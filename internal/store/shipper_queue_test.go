package store

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

type shippingReader struct {
	sqlcgen.DBTX
	reads int
}

func (r *shippingReader) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	r.reads++
	return r.DBTX.QueryContext(ctx, query, args...)
}

func (r *shippingReader) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	r.reads++
	return r.DBTX.QueryRowContext(ctx, query, args...)
}

func TestShippingQueueReadsOnce(t *testing.T) {
	ctx := t.Context()
	s := openEpicStore(t)
	for i := range 12 {
		row := fullEpic(fmt.Sprintf("work-%d", i))
		createEpic(t, s, row)
	}
	if err := s.SetShippingInstruction(
		ctx,
		"work-3",
		"expedite",
		time.Time{},
		Maker{By: MakerOwner},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	db := &shippingReader{DBTX: s.read}
	q, err := shippingQueue(ctx, db, "work-3", time.Now())
	if err != nil || len(q) != 12 {
		t.Fatalf("%d queued: %v", len(q), err)
	}
	if db.reads != 1 {
		t.Errorf("queue issued %d reads, want one snapshot", db.reads)
	}
	for _, e := range q {
		if (e.ID == "work-3") != (e.Direction.Text == "expedite") {
			t.Errorf("wrong instruction for %s", e.ID)
		}
		if !reflect.DeepEqual(e.Steps, fullEpic(e.ID).ReleaseSteps) {
			t.Errorf("lost step order or parameters for %s", e.ID)
		}
	}
}

func TestShippingQueueAfterDependencyShips(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openEpicStore(t)
	now := epicCreated()
	api, app := executionChange("api"), executionChange("app", "api")
	plan := &v1.DeliveryPlan{Revision: 1, Changes: []*v1.DeliveryChange{api, app}}
	rows := executionRows(t, api, app)
	rows[1].ReleaseSteps = fullEpic("app").ReleaseSteps
	if err := executeGraph(t, s, nil, plan, rows); err != nil {
		t.Fatal(err)
	}
	entry := func() ShippingEntry {
		t.Helper()
		queue, err := s.ShippingQueue(ctx, "app", now)
		if err != nil || len(queue) != 1 {
			t.Fatalf("shipping queue: %v, %v", queue, err)
		}
		return queue[0]
	}
	if e := entry(); !e.Blocked || e.Phase != PhaseHeld {
		t.Fatalf("expected dependency hold, got %+v", e)
	}
	if err := s.EndEpic(ctx, "api", phaseReleased, "Shipped API", nil, now); err != nil {
		t.Fatal(err)
	}
	held := HeldEpic{ID: "app", Plan: plan.Revision}
	if err := s.StartHeldEpic(ctx, held, "new-head", "API released", now); err != nil {
		t.Fatal(err)
	}
	if err := s.EndEpic(ctx, "app", PhaseClean, "", nil, now); err != nil {
		t.Fatal(err)
	}
	run := NodeRun{Path: "release", ID: "app-release", Node: "release", Kind: "release"}
	if err := s.StartNodes(ctx, "app", []NodeRun{run}, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := s.StartRelease(ctx, "app", now); err != nil {
		t.Fatal(err)
	}
	if e := entry(); !e.Ready() || e.Dependencies != `["api"]` {
		t.Fatalf("expected ready app with its dependency history, got %+v", e)
	}
}
