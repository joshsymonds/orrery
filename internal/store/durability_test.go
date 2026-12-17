package store

import "testing"

func TestControllerDurability(t *testing.T) {
	s := openSyncStore(t)
	for _, p := range []*pool{s.db, s.proofWriter, s.receiptWriter, s.promptWriter} {
		var ok bool
		if err := p.QueryRowContext(t.Context(), `SELECT current_setting('synchronous_commit')='on' AND current_setting('fsync')='on'`).
			Scan(&ok); err != nil ||
			!ok {
			t.Fatalf("durability %t: %v", ok, err)
		}
	}
}
