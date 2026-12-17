package store

import (
	"database/sql/driver"
	"errors"
	"testing"
)

// A replacement connection must apply the same session defaults and schema checks.
func TestReplacementReaderIsReadOnly(t *testing.T) {
	s := openSyncStore(t)
	conn, err := s.read.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = conn.Raw(func(any) error { return driver.ErrBadConn }); !errors.Is(err, driver.ErrBadConn) {
		t.Fatal(err)
	}
	var readOnly, repeatable bool
	err = s.read.QueryRowContext(t.Context(), `SELECT current_setting('transaction_read_only')='on',
 current_setting('transaction_isolation')='repeatable read'`).Scan(&readOnly, &repeatable)
	if err != nil || !readOnly || !repeatable {
		t.Fatalf("replacement connection: read-only=%v repeatable=%v err=%v", readOnly, repeatable, err)
	}
}
