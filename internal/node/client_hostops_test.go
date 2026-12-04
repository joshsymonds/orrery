package node

import (
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// TestRemoteGateEndedBeforeAttachKeepsItsRecord launches a gate through Answer whose child ends before a follow of its
// holder begins, as a child that ends within the follow's round trip does. The agent launches the gate and leaves it
// detached, so the child is held until the test releases it, after the launch and before the follow. The follow settles
// with the gate's exit record, and that record must stay in the gate's directory: the engine reads a gate's outcome
// from the record when its launch fails, so clearing the record would make a gate that ran look like a launch that
// never did. The holder is waited for with holder.Ended, which waits on the holder's lock.
func TestRemoteGateEndedBeforeAttachKeepsItsRecord(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})
	g := newV2Gate(t)
	const session = "ended-before-attach"
	spec := v2GateSpec(rig.root, rig.state, g, session, v2HeldScript)
	launchWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_GateLaunch{
		GateLaunch: &fleetv1.GateLaunch{Gate: spec},
	}}
	wantResult(t, rig.answer(t, launchWork), &fleetv1.Result{Id: answerID, Ok: true})
	dir := v2HolderDir(rig.state, session)
	g.awaitStarted(t)
	g.releaseChild(t)
	if _, _, err := holder.Ended(t.Context(), dir); err != nil {
		t.Fatalf("wait for the holder of %s to end: %v", session, err)
	}
	pushes := &followPushes{}
	follow := rig.agent.Follow(t.Context(), gateFollowWork(dir), pushes.push)
	exit := follow.GetFollow().GetExit()
	if !follow.GetOk() || !follow.GetFollow().GetWritten() ||
		exit.GetExitReason() != fleetv1.ExitReason_EXIT_REASON_EXITED || exit.GetCode() != 0 || exit.GetStdout() != "done\n" {
		t.Fatalf("follow of the ended gate = %v, want ok with the gate's exit 0 and its output", follow)
	}
	exitWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_ExitRecord{
		ExitRecord: &fleetv1.ExitRecord{HolderDir: dir},
	}}
	record := rig.answer(t, exitWork).GetExitRecord()
	if !record.GetWritten() || record.GetExit().GetExitReason() != fleetv1.ExitReason_EXIT_REASON_EXITED ||
		record.GetExit().GetCode() != 0 || record.GetExit().GetStdout() != "done\n" {
		t.Fatalf("exit record after the follow = %v: want the gate's exit 0 with its output", record)
	}
}
