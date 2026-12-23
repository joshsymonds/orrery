package main

import (
	"os"
	"testing"

	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestNativeUsageWithoutGateway(t *testing.T) {
	st, getenv := openSessionStore(t)
	storePath, err := store.Path(getenv)
	if err != nil {
		t.Fatal(err)
	}
	host, _ := startSessionsHost(t, st, getenv, &recordingRouter{})
	defer func() {
		if err := host.stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	}()
	path := ledger.Path(storePath)
	if _, err = os.Stat(path); err != nil {
		t.Fatalf("session host did not open the ledger beside the store: %v", err)
	}
	if _, err = ledger.NewReader(path).ModelSessionTotals(t.Context(), 0, 1); err != nil {
		t.Fatalf("ledger is not ready to read: %v", err)
	}
}
