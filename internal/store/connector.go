package store

import (
	"context"
	"database/sql/driver"
	"fmt"

	"github.com/jackc/pgx/v5/stdlib"
)

// Keep pgx's named arguments, session reset, ping and cancellation behavior.
// database/sql serializes operations on each physical connection.
type readConnector struct{ driver.Connector }

func observeReads(inner driver.Connector) driver.Connector { return readConnector{inner} }
func (c readConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	pg, ok := conn.(*stdlib.Conn)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("unexpected controller driver %T", conn)
	}
	return &observedReader{Conn: pg}, nil
}

type observedReader struct {
	*stdlib.Conn
	transaction *callTimer
}

func (c *observedReader) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	timer := timerOf(ctx)
	c.transaction = timer
	if timer != nil {
		timer.ran("BEGIN")
	}
	tx, err := c.Conn.BeginTx(ctx, opts)
	if err != nil || timer == nil {
		return tx, err
	}
	return &timedTx{Tx: tx, timer: timer}, nil
}

func (c *observedReader) QueryContext(
	ctx context.Context,
	query string,
	args []driver.NamedValue,
) (driver.Rows, error) {
	timer := timerOf(ctx)
	if timer == nil {
		timer = c.transaction
	}
	if timer != nil {
		timer.ran(query)
	}
	rows, err := c.Conn.QueryContext(ctx, query, args)
	if err != nil || timer == nil || timer.end != endAtRowsClose {
		return rows, err
	}
	return &timedRows{Rows: rows, timer: timer}, nil
}

func (c *observedReader) ExecContext(
	ctx context.Context,
	query string,
	args []driver.NamedValue,
) (driver.Result, error) {
	timer := timerOf(ctx)
	if timer == nil {
		timer = c.transaction
	}
	if timer != nil {
		timer.ran(query)
	}
	return c.Conn.ExecContext(ctx, query, args)
}
