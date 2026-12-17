package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ErrSchema reports a controller schema that this binary cannot use.
var ErrSchema = errors.New("incompatible PostgreSQL controller schema")

//go:embed baseline.sql
var baseline string

//go:embed changes.sql
var changeCapture string

const schemaVersion = 1

// datcollate alone can say C when ICU actually supplies the sort order.
const controllerLocale = `datcollate='C' AND pg_encoding_to_char(encoding)='UTF8'
	AND (datlocprovider='c' OR (datlocprovider='b' AND datlocale='C'))`

func schemaDigest() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(baseline+"\x00"+changeCapture)))
}

// OpenController validates each new connection, including ones acquired
// after a server restart. It never creates a schema or migrates a database.
func (c Config) OpenController(ctx context.Context, readOnly bool) (*sql.DB, error) {
	return c.openPool(ctx, readOnly, true)
}

func checkController(ctx context.Context, conn *pgx.Conn) error {
	var present bool
	const exists = "SELECT to_regclass('orrery_internal.controller_schema') IS NOT NULL"
	if err := conn.QueryRow(ctx, exists).Scan(&present); err != nil {
		return fmt.Errorf("locate controller schema: %w", err)
	}
	if !present {
		return ErrSchema
	}
	var valid bool
	const query = `SELECT EXISTS (
		SELECT FROM orrery_internal.controller_schema
		WHERE singleton AND version=$1 AND digest=$2
	) AND ` + controllerLocale + `
	FROM pg_database WHERE datname=current_database()`
	if err := conn.QueryRow(ctx, query, schemaVersion, schemaDigest()).Scan(&valid); err != nil {
		return fmt.Errorf("check controller schema: %w", err)
	}
	if !valid {
		return ErrSchema
	}
	return nil
}

// Initialize provisions a fresh controller explicitly. The offline importer
// installs the same manifest after copying an existing store. Never call
// Initialize during controller startup.
func Initialize(ctx context.Context, db *sql.DB) (retErr error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin fresh controller: %w", err)
	}
	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			retErr = errors.Join(retErr, rollbackErr)
		}
	}()
	var fresh bool
	const empty = `SELECT ` + controllerLocale + `
		AND NOT EXISTS (SELECT FROM pg_namespace WHERE nspname !~ '^pg_'
			AND nspname NOT IN ('public','information_schema'))
		AND NOT EXISTS (SELECT FROM pg_class WHERE relnamespace='public'::regnamespace)
		AND NOT EXISTS (SELECT FROM pg_proc WHERE pronamespace='public'::regnamespace)
	FROM pg_database WHERE datname=current_database()`
	if err = tx.QueryRowContext(ctx, empty).Scan(&fresh); err != nil {
		return fmt.Errorf("inspect fresh controller: %w", err)
	}
	if !fresh {
		return ErrSchema
	}
	if _, err = tx.ExecContext(ctx, baseline); err != nil {
		return fmt.Errorf("install controller tables: %w", err)
	}
	if _, err = tx.ExecContext(ctx, changeCapture); err != nil {
		return fmt.Errorf("install change capture: %w", err)
	}
	const record = "INSERT INTO orrery_internal.controller_schema(version,digest) VALUES ($1,$2)"
	if _, err = tx.ExecContext(ctx, record, schemaVersion, schemaDigest()); err != nil {
		return fmt.Errorf("record controller schema: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit fresh controller: %w", err)
	}
	return nil
}
