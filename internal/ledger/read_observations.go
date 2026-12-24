package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Counter contains only closed vocabulary dimensions. No thread, model,
// account, command name, session or role is exported.
type Counter struct {
	Kind, Outcome, Usage string
	Count, Milliseconds  int64
}

// Counters reads the bounded rollup and the partial index of outstanding work.
func (r *Reader) Counters(ctx context.Context) (result []Counter, resultErr error) {
	db, ok, err := r.open(ctx)
	if !ok {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, db.Close()) }()
	rows, err := db.QueryContext(ctx, `SELECT kind,outcome,usage_state,observations,milliseconds FROM llm_counts
 UNION ALL SELECT operation,'write_failure','',failures,0 FROM llm_failures
 UNION ALL SELECT kind,'open','',count(*),0 FROM llm_events WHERE outcome='open' GROUP BY kind`)
	if err != nil {
		return nil, fmt.Errorf("query observation counters: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	var counters []Counter
	for rows.Next() {
		var c Counter
		if err = rows.Scan(&c.Kind, &c.Outcome, &c.Usage, &c.Count, &c.Milliseconds); err != nil {
			return nil, fmt.Errorf("read observation: %w", err)
		}
		counters = append(counters, c)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read observations: %w", err)
	}
	return counters, nil
}

func hasObservations(ctx context.Context, db *sql.DB) (bool, error) {
	var found bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='llm_events')`).
		Scan(&found); err != nil {
		return false, fmt.Errorf("read observation schema: %w", err)
	}
	return found, nil
}
