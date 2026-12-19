package store

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"testing"
	"time"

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
