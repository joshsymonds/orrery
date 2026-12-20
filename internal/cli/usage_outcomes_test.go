package cli

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

func outcomeSnapshot(t *testing.T, setup string) *sql.Tx {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	tx, err := db.BeginTx(context.WithoutCancel(t.Context()), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tx.Rollback(); err != nil {
			t.Error(err)
		}
	})
	if _, err := tx.ExecContext(t.Context(), setup); err != nil {
		t.Fatal(err)
	}
	return tx
}

// The controller connection cannot see the requests table. This ledger
// predates reasoning_effort and contains an unfinished and an unowned request.
func TestUsageIndependentSnapshots(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orrery.db")
	pgtest.Seed(t, path)
	pgtest.Populate(t, path, `
 INSERT INTO steps(id,epic,task,role,agent,started,ended,end_value,prompt,output_schema,workspace,revision,worktree,done_value,read_only,owned,gate,gate_limit,checks,result,status,reason)
 SELECT id,'e','','writer',agent,started,started+1,'ok','','','','','','',false,'','',0,'','','',''
 FROM (VALUES ('z','small',1),('a','big',3)) AS fixture(id,agent,started);
 INSERT INTO sessions(id,server,pane,claude_session) VALUES ('z','','','s"1'),('a','','','shared'),('other','','','shared');`)
	db, err := store.OpenReadPool(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	controller, err := db.BeginTx(context.WithoutCancel(t.Context()), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := controller.Rollback(); err != nil {
			t.Error(err)
		}
	})
	requests := outcomeSnapshot(t, `
        CREATE TABLE requests(id,claude_session,resolved_model,completed_at,list_cost_nano_usd,billed_cost_nano_usd);
        INSERT INTO requests VALUES (1,'s"1','m',2,7,0),(2,'s"1','m',NULL,10,0),
          (3,'shared','m',2,20,0),(4,'','m',2,40,0);`)
	row := &outcomeRow{}
	selected := map[outcomeKey]*outcomeRow{{"e", ""}: row}
	if err := (&outcomeQuery{change: "e"}).readOutcomeCosts(
		t.Context(),
		controller,
		requests,
		selected,
		&outcomeReport{},
	); err != nil {
		t.Fatal(err)
	}
	if row.Total.Requests != 1 || row.Total.ListNano != 7 || row.MissingUsageSteps != 1 ||
		row.Total.RequestsWithoutTokens != 1 ||
		len(row.Steps) != 2 || row.Steps[0].ID != "z" || row.Steps[1].ID != "a" ||
		len(row.Steps[0].Costs) != 1 || row.Steps[0].Costs[0].Effort != "" || len(row.Steps[1].Costs) != 0 {
		t.Fatalf("wrong attribution across snapshots: %+v", row)
	}
}
