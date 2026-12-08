package store

import "testing"

// TestSQLiteKeepsNoMemoryStatistics holds an open store, whose connections SQLite has allocated for, and requires
// SQLite to count no allocated byte: the count stays 0 only while its memory statistics are off, and with them on
// every allocation and free of every connection in the process takes one mutex.
func TestSQLiteKeepsNoMemoryStatistics(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	if err := s.db.DB.PingContext(t.Context()); err != nil {
		t.Fatalf("ping the open store: %v", err)
	}
	if used := sqliteMemoryUsed(); used != 0 {
		t.Fatalf("SQLite counts %d bytes allocated with a store open, want 0: its memory statistics are on", used)
	}
}
