package pgtest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDisposableClusterScratch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "controller")
	Seed(t, path)
	db := Admin(t, path)
	defer db.Close()
	var data string
	var wal, template, clone int64
	// Admin also exercises the ordinary durability checks on this socket.
	err := db.QueryRowContext(t.Context(), `SELECT current_setting('data_directory'),
		pg_size_bytes(current_setting('max_wal_size')), pg_database_size('controller_template'),
		pg_database_size(current_database())`).Scan(&data, &wal, &template, &clone)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("data=%s WAL target=%d template=%d clone=%d bytes", data, wal, template, clone)
	if root := os.Getenv("ORRERY_TEST_PG_TMPDIR"); root != "" && filepath.Dir(filepath.Dir(data)) != filepath.Clean(root) {
		t.Errorf("cluster %q outside requested scratch %q", data, root)
	}
	if wal > 256<<20 {
		t.Errorf("WAL target %d exceeds the 256 MiB allowance per disposable cluster", wal)
	}
}
