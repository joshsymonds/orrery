package workspace

import (
	"context"
	"errors"
	"testing"
)

// TestLockWaitEndsWithItsContext holds the lock itself, since only it can tell a waiting call from one yet to wait.
func TestLockWaitEndsWithItsContext(t *testing.T) {
	t.Parallel()
	p := place{repo: "/project", common: t.TempDir()}
	unlock, err := p.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = p.lock(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("lock while held = %v, want context.Canceled", err)
	}
	unlock()
	// The abandoned wait gets the lock and gives it up.
	unlock, err = p.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}
