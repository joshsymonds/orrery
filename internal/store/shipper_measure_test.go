//go:build measure

package store

import (
	"fmt"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// Inspect actual buffers and loops separately from the statement-count test.
// The input contains ordinary decisions and no shipping instructions.
func TestMeasureShippingQueue(t *testing.T) {
	ctx := t.Context()
	s := openEpicStore(t)
	for i := range 12 {
		createEpic(t, s, fullEpic(fmt.Sprintf("work-%d", i)))
	}
	db := pgtest.Admin(t, fixturePath(s))
	defer db.Close()
	for _, size := range []int{0, 4096} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			err := s.writeDB(ctx, func(tx sqlcgen.DBTX) error {
				_, err := tx.ExecContext(ctx, `INSERT INTO epic_decisions(epic,seq,client_id,text,time)
 SELECT e.id,100+n,'note-'||n,'ordinary decision',1 FROM epics e CROSS JOIN generate_series(1,$1::int) n`, size)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = db.ExecContext(ctx, "ANALYZE epic_decisions, epics, epic_release_steps"); err != nil {
				t.Fatal(err)
			}
			rows, err := s.read.QueryContext(ctx, "EXPLAIN (ANALYZE,BUFFERS,TIMING OFF) "+shippingRows)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			for rows.Next() {
				var line string
				if err = rows.Scan(&line); err != nil {
					t.Fatal(err)
				}
				t.Log(size, line)
			}
			if err = rows.Err(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
