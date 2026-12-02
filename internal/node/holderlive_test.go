package node

import (
	"context"
	"fmt"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
)

// launchCounter is a holderhost.Host that counts the launches it is asked to make, and otherwise is its Local.
type launchCounter struct {
	*holderhost.Local
	launches *int
}

// Launch counts the launch, and then starts the session on the Local.
func (c launchCounter) Launch(ctx context.Context, spec holderhost.Spec) (*session.Session, error) {
	*c.launches++
	return c.Local.Launch(ctx, spec)
}

// lockedHolders is a holderhost.Host whose launches fail as a holder launch does when another holder holds the session's
// lock. Every other op is the embedded Local's.
type lockedHolders struct {
	*holderhost.Local
}

// Launch fails with holder.ErrLocked, as a holder launch does when the session's lock is held.
func (lockedHolders) Launch(context.Context, holderhost.Spec) (*session.Session, error) {
	return nil, fmt.Errorf("session: start process: %w", holder.ErrLocked)
}

// holderLaunchWork returns the launch Work that starts the session id in dir.
func holderLaunchWork(id, dir string) *fleetv1.Work {
	return &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Launch{Launch: &fleetv1.Launch{
		Session: id, Launch: &fleetv1.LaunchSpec{Dir: dir},
	}}}
}

// TestNodeAnswersOnceLaunchOverLiveHolder launches a session, then launches it again while its holder lives. The second launch
// answers HOLDER_LIVE with a detail that names the session, starts no second child, and leaves the holder live. A holder launch
// that reports the session's lock held answers HOLDER_LIVE too.
func TestNodeAnswersOnceLaunchOverLiveHolder(t *testing.T) {
	local, stateDir := nodeLocal(t)
	launches := 0
	agent, err := NewAgent(AgentConfig{Holders: launchCounter{Local: local, launches: &launches}, StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	const id = "live"
	work := holderLaunchWork(id, t.TempDir())
	wantResult(t, agent.Answer(t.Context(), work), &fleetv1.Result{Id: answerID, Ok: true})
	wantResult(t, agent.Answer(t.Context(), work), &fleetv1.Result{
		Id:         answerID,
		Code:       string(CodeHolderLive),
		ResultCode: fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE,
		Detail:     "node: session live already has a live holder",
	})
	if launches != 1 {
		t.Fatalf("holder launches = %d, want 1: the live holder's child is started once", launches)
	}
	if live, err := holder.Live(v2HolderDir(stateDir, id)); err != nil || !live {
		t.Fatalf("holder live = %v, %v after the refused launch, want the holder still live", live, err)
	}

	t.Run("holder launch reports the lock held", func(t *testing.T) {
		lockedAgent, err := NewAgent(AgentConfig{Holders: lockedHolders{Local: local}, StateDir: stateDir})
		if err != nil {
			t.Fatal(err)
		}
		const other = "other"
		wantResult(t, lockedAgent.Answer(t.Context(), holderLaunchWork(other, t.TempDir())), &fleetv1.Result{
			Id:         answerID,
			Code:       string(CodeHolderLive),
			ResultCode: fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE,
			Detail:     "node: session other already has a live holder",
		})
	})
}

// TestNodeAnswersOnceGateLaunchOverLiveHolder starts a gate, then launches its session's gate again while its holder lives. The
// second launch answers HOLDER_LIVE with a detail that names the session, and the gate's holder keeps the child it started with.
func TestNodeAnswersOnceGateLaunchOverLiveHolder(t *testing.T) {
	agent, dirs := startV2Agent(t)
	g := newV2Gate(t)
	const id = "gate-live"
	spec := v2GateSpec(dirs.root, dirs.state, g, id, v2HeldScript)
	v2Launch(t, agent, spec)
	dir := v2HolderDir(dirs.state, id)
	g.awaitStarted(t)
	before := v2Pids(t, dir)

	work := &fleetv1.Work{
		Id:   answerID,
		Kind: &fleetv1.Work_GateLaunch{GateLaunch: &fleetv1.GateLaunch{Gate: protoGate(spec)}},
	}
	wantResult(t, agent.Answer(t.Context(), work), &fleetv1.Result{
		Id:         answerID,
		Code:       string(CodeHolderLive),
		ResultCode: fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE,
		Detail:     "node: session gate-live already has a live holder",
	})
	if after := v2Pids(t, dir); after != before {
		t.Fatalf(
			"pids after the refused launch = %+v, want %+v: the live holder's child is started once",
			after,
			before,
		)
	}
	if live, err := holder.Live(dir); err != nil || !live {
		t.Fatalf("holder live = %v, %v after the refused launch, want the holder still live", live, err)
	}
}
