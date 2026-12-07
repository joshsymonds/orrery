package node

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// TestAgentHostReattachAfterStopGoneWhileObserved stops a held child on the agent, then holds the session lock itself, as
// an observer of the holder does, and reattaches. The holder has ended, so Reattach must answer ErrGone whatever process
// holds the lock. The test orders its steps by the launch's follow settling and by the lock alone, never by a clock.
func TestAgentHostReattachAfterStopGoneWhileObserved(t *testing.T) {
	env := remoteEnv(t)
	defer clearLaunched(t, env)
	ctx := t.Context()
	g := newV2Gate(t)
	held, dir := launchConformanceHeld(t, env, g, "reattach-gone-observed", v2HeldScript)
	g.awaitStarted(t)
	if err := env.host.Stop(ctx, dir); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// The launch's follow reads the holder's end on a goroutine of its own. Detach ends it and returns once it has settled.
	if err := held.Detach(); err != nil {
		t.Fatalf("Detach of the launched child: %v", err)
	}
	observer, err := takeSessionLock(filepath.Join(dir, holder.LockName))
	if err != nil {
		t.Fatalf("observer takes the session lock: %v", err)
	}
	_, reattachErr := env.host.Reattach(ctx, dir, "")
	if !errors.Is(reattachErr, hostexec.ErrGone) {
		t.Errorf("Reattach after Stop while an observer holds the lock = %v, want ErrGone", reattachErr)
	}
	if err = observer.Close(); err != nil {
		t.Fatalf("release the observer's session lock: %v", err)
	}
}

// takeSessionLock takes the session lock at path, as an observer of the holder does, and blocks until the lock is free. The
// holder's end is finished by goroutines of the agent that poll the lock until they can take it, so a non-blocking take
// could find one holding it. The blocking take waits on the lock alone: the kernel wakes it once the lock is let go.
func takeSessionLock(path string) (*os.File, error) {
	file, err := os.OpenFile(filepath.Clean(path), os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}
