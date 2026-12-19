package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
)

//go:embed schema.sql
var schema string

// Install adds the ledger tables to a freshly initialized disposable
// controller. PostgreSQL runs the multi-statement script as one transaction.
func Install(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("install delivery ledger: %w", err)
	}
	return nil
}
