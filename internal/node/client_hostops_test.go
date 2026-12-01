package node

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// TestRemoteGateEndedBeforeAttachKeepsItsRecord launches a gate whose child ends before the Client attaches to its holder,
// as a child that ends within the attach's round trip does. The agent launches the gate and leaves it detached, so the
// child is held until the test releases it, after the launch and before the attach. The attach then fails with the holder
// ended, and the failure must leave the gate's exit record in its directory: the engine reads a gate's outcome from that
// record when its launch fails, so clearing the record would make a gate that ran look like a launch that never did. The
// holder is waited for with holder.Ended, which waits on the holder's lock.
func TestRemoteGateEndedBeforeAttachKeepsItsRecord(t *testing.T) {
	env := remoteEnv(t)
	remote, ok := env.host.(*RemoteHost)
	if !ok {
		t.Fatalf("remoteEnv host is %T, want *RemoteHost", env.host)
	}
	client := remote.client
	ctx := t.Context()
	g := newV2Gate(t)
	cfg := conformanceLaunch(env, g, "ended-before-attach", v2HeldScript)
	dir, err := holder.SessionDir(filepath.Join(cfg.StateDir, holdersName), cfg.Session)
	if err != nil {
		t.Fatalf("SessionDir %s: %v", cfg.Session, err)
	}
	*env.launched = append(*env.launched, dir)
	defer clearLaunched(t, env)
	if err = client.hostGateLaunch(ctx, cfg); err != nil {
		t.Fatalf("gate launch of %s: %v", cfg.Session, err)
	}
	g.awaitStarted(t)
	g.releaseChild(t)
	if _, _, err = holder.Ended(ctx, dir); err != nil {
		t.Fatalf("wait for the holder of %s to end: %v", cfg.Session, err)
	}
	held, err := client.attachLaunched(ctx, cfg.Session, dir, cfg.Scope)
	if !errors.Is(err, holder.ErrGone) {
		t.Fatalf("attach to the ended gate = %v, %v: want the attach to fail as ErrGone", held, err)
	}
	exit, ok := env.host.ExitRecord(dir)
	if !ok || exit.Reason != hostexec.ReasonExited || exit.Code != 0 {
		t.Fatalf("exit record after the failed attach = %+v, %v: want the gate's exit 0", exit, ok)
	}
}
