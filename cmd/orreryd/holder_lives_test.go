package main

import (
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/holder"
)

// TestHolderLivesWhileItsLockIsHeld checks that a holder counts as running from the moment it holds its session lock.
// A holder takes the lock before it starts its child and writes its pids record only after, so a dir whose lock is held
// and that has no record yet is a running holder, as a gate's holder is when its script has run and orreryd restarts at
// once. Once the lock is free, the holder has ended.
// The test runs alone, not in parallel: a child that a parallel test forks holds an inherited copy of this test's lock
// fd until it execs, so the lock would stay held after Close and the last check would fail.
func TestHolderLivesWhileItsLockIsHeld(t *testing.T) {
	dir := t.TempDir()
	live := func() bool {
		t.Helper()
		alive, err := holder.Live(dir)
		if err != nil {
			t.Fatalf("holder.Live(%s): %v", dir, err)
		}
		return alive
	}
	if live() {
		t.Fatal("a dir with no lock file counts as a running holder")
	}
	lock, err := holder.Lock(filepath.Join(dir, holder.LockName))
	if err != nil {
		t.Fatalf("take the session lock: %v", err)
	}
	if !live() {
		t.Fatal("a holder that holds its lock and has not written its pids record yet counts as gone")
	}
	if err = lock.Close(); err != nil {
		t.Fatalf("free the session lock: %v", err)
	}
	if live() {
		t.Fatal("a dir whose lock is free counts as a running holder")
	}
}
