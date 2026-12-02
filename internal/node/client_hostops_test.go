package node

import (
	"testing"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// TestRemoteGateEndedBeforeAttachKeepsItsRecord launches a gate through Answer whose child ends before a gate_attach Link
// reaches its holder, as a child that ends within the attach's round trip does. The agent launches the gate and leaves it
// detached, so the child is held until the test releases it, after the launch and before the attach. The Link then fails
// with not_found, and the failure must leave the gate's exit record in its directory: the engine reads a gate's outcome
// from that record when its launch fails, so clearing the record would make a gate that ran look like a launch that never
// did. The holder is waited for with holder.Ended, which waits on the holder's lock.
func TestRemoteGateEndedBeforeAttachKeepsItsRecord(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})
	g := newV2Gate(t)
	const session = "ended-before-attach"
	spec := v2GateSpec(rig.root, rig.state, g, session, v2HeldScript)
	launchWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_GateLaunch{
		GateLaunch: &fleetv1.GateLaunch{Gate: protoGate(spec)},
	}}
	wantResult(t, rig.answer(t, launchWork), &fleetv1.Result{Id: answerID, Ok: true})
	dir := v2HolderDir(rig.state, session)
	g.awaitStarted(t)
	g.releaseChild(t)
	if _, _, err := holder.Ended(t.Context(), dir); err != nil {
		t.Fatalf("wait for the holder of %s to end: %v", session, err)
	}
	dial, _ := pipeLink(t)
	res := rig.agent.Link(t.Context(), gateAttachWork(linkID, dir), dial)
	if res.GetOk() || res.GetCode() != connect.CodeNotFound.String() {
		t.Fatalf("gate attach to the ended gate = %v, want a failed Result with code %s", res, connect.CodeNotFound)
	}
	exitWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_ExitRecord{
		ExitRecord: &fleetv1.ExitRecord{HolderDir: dir},
	}}
	exit := rig.answer(t, exitWork).GetExitRecord()
	if !exit.GetWritten() || exit.GetExit().GetReason() != holder.ReasonExited || exit.GetExit().GetCode() != 0 ||
		exit.GetExit().GetStdout() != "done\n" {
		t.Fatalf("exit record after the failed attach = %v: want the gate's exit 0 with its output", exit)
	}
}
