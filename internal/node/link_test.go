package node

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
)

// linkID is the id of the host-work Work that the link tests deliver.
const linkID = "h5"

// newLinkAgent returns an Agent over holders and stateDir, whose roots are roots, and the channel on which its keepers
// report their attaches. A link test calls Link directly.
func newLinkAgent(t *testing.T, holders holderhost.Host, stateDir string, roots ...string) (*Agent, <-chan string) {
	t.Helper()
	kept := make(chan string, 64)
	agent, err := NewAgent(AgentConfig{
		Holders:  holders,
		StateDir: stateDir,
		Roots:    roots,
		Logger:   slog.New(keptLog{kept: kept}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return agent, kept
}

// launchLinkSession launches the headless session id on agent, and waits until the session's keeper attaches to it.
func launchLinkSession(t *testing.T, agent *Agent, kept <-chan string, id string) {
	t.Helper()
	work := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Launch{Launch: &fleetv1.Launch{
		Session: id, Launch: &fleetv1.LaunchSpec{Dir: t.TempDir()},
	}}}
	if res := agent.Answer(t.Context(), work); !res.GetOk() {
		t.Fatalf("launch %s: %v", id, res)
	}
	awaitKept(t, kept, id)
}

// pipeLink returns the dial that Link calls, which hands Link the host end of an in-memory link, and the controller end.
// The controller end is closed when the test ends, unless the test closes it first.
func pipeLink(t *testing.T) (func(context.Context) (net.Conn, error), net.Conn) {
	t.Helper()
	host, controller := net.Pipe()
	t.Cleanup(func() {
		if err := controller.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	})
	return func(context.Context) (net.Conn, error) { return host, nil }, controller
}

// attachWork returns the attach Work of linkID, which splices onto the holder of session at offset.
func attachWork(session string, offset int64) *fleetv1.Work {
	return &fleetv1.Work{
		Id:   linkID,
		Kind: &fleetv1.Work_Attach{Attach: &fleetv1.Attach{Session: session, Offset: offset}},
	}
}

// gateAttachWork returns the gate_attach Work that id names, which splices onto the holder of the gate directory dir.
func gateAttachWork(id, dir string) *fleetv1.Work {
	return &fleetv1.Work{Id: id, Kind: &fleetv1.Work_GateAttach{GateAttach: &fleetv1.GateAttach{HolderDir: dir}}}
}

// goneWork returns the gone Work that id names, which streams the spool of session's gone holder from offset.
func goneWork(id, session string, offset int64) *fleetv1.Work {
	return &fleetv1.Work{Id: id, Kind: &fleetv1.Work_Gone{Gone: &fleetv1.Gone{Session: session, Offset: offset}}}
}

// TestHostLinkAttachSplicesHolder links an attach of a launched session. The controller end of the link speaks the holder
// wire, and reads the child's output from offset 0. Once the controller closes the link, the splice ends, and the keeper
// attaches to the holder again.
func TestHostLinkAttachSplicesHolder(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent, kept := newLinkAgent(t, local, stateDir)
	launchLinkSession(t, agent, kept, "s1")

	dial, controller := pipeLink(t)
	res := agent.Link(t.Context(), attachWork("s1", 0), dial)
	if !res.GetOk() || res.GetId() != linkID || res.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_UNSPECIFIED {
		t.Fatalf("attach = %+v, want the ok Result of work %s", res, linkID)
	}
	frames := spliceAttach(t, controller, bufio.NewReader(controller), 0)
	if got, want := readOutput(t, frames, 0, len(firstLine)+len(secondLine)), firstLine+secondLine; got != want {
		t.Fatalf("stdout from offset 0 = %q, want %q", got, want)
	}
	if err := controller.Close(); err != nil {
		t.Fatal(err)
	}
	awaitKept(t, kept, "s1")
}

// TestHostLinkGateAttach links a gate_attach of a gate that is running. The controller end speaks the holder wire. Once the
// gate's child is released and ends, the holder's exit frame comes over the link, with the child's stdout tail that a gate
// keeps.
func TestHostLinkGateAttach(t *testing.T) {
	local, stateDir := nodeLocal(t)
	root := t.TempDir()
	agent, _ := newLinkAgent(t, local, stateDir, root)
	g := newV2Gate(t)
	const session = "gated"
	spec := v2GateSpec(root, stateDir, g, session, v2HeldScript)
	if res := call(t, agent, v2GateLaunchWork(spec)); !res.GetOk() {
		t.Fatalf("gate launch: %v", res)
	}
	g.awaitStarted(t)

	dial, controller := pipeLink(t)
	res := agent.Link(t.Context(), gateAttachWork(linkID, v2HolderDir(stateDir, session)), dial)
	if !res.GetOk() || res.GetId() != linkID || res.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_UNSPECIFIED {
		t.Fatalf("gate attach = %+v, want the ok Result of work %s", res, linkID)
	}
	frames := spliceAttach(t, controller, bufio.NewReader(controller), 0)
	g.releaseChild(t)
	exit := readHolderFrame(t, frames)
	if exit.Type != holder.TypeExit || exit.Exit == nil || exit.Exit.Reason != holder.ReasonExited ||
		exit.Exit.Stdout != "done\n" {
		t.Fatalf("frame after the release = %+v, want the exited record with stdout done", exit)
	}
	if err := controller.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestHostLinkGoneStreamsSpool stops a launched session and waits until its holder has ended. The gone link answers with
// the stopped exit record, and then streams the spool, which the controller end reads to the link's close.
func TestHostLinkGoneStreamsSpool(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent, kept := newLinkAgent(t, local, stateDir)
	launchLinkSession(t, agent, kept, "ended")
	// The child's two lines are read through an attach, which waits until the holder has spooled them. The keeper then
	// attaches again once the splice ends, so the holder is stopped only after both.
	attachDial, attached := pipeLink(t)
	if res := agent.Link(t.Context(), attachWork("ended", 0), attachDial); !res.GetOk() {
		t.Fatalf("attach = %+v, want the ok Result of work %s", res, linkID)
	}
	frames := spliceAttach(t, attached, bufio.NewReader(attached), 0)
	readOutput(t, frames, 0, len(firstLine)+len(secondLine))
	if err := attached.Close(); err != nil {
		t.Fatal(err)
	}
	awaitKept(t, kept, "ended")
	if err := local.Stop(t.Context(), "ended"); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if _, found, err := holder.Ended(t.Context(), v2HolderDir(stateDir, "ended")); err != nil || !found {
		t.Fatalf("holder.Ended after stop = found %v, err %v, want the stopped record", found, err)
	}

	dial, controller := pipeLink(t)
	res := agent.Link(t.Context(), goneWork(linkID, "ended", 0), dial)
	if !res.GetOk() || res.GetId() != linkID {
		t.Fatalf("gone = %+v, want the ok Result of work %s", res, linkID)
	}
	gone := res.GetGone()
	if !gone.GetWritten() || gone.GetExit().GetExitReason() != fleetv1.ExitReason_EXIT_REASON_STOPPED {
		t.Fatalf("gone answer = %+v, want the written stopped exit record", gone)
	}
	spool, err := io.ReadAll(controller)
	if err != nil {
		t.Fatalf("read the spool: %v", err)
	}
	if got, want := string(spool), firstLine+secondLine; got != want {
		t.Fatalf("spool = %q, want %q", got, want)
	}
}

// TestHostLinkGoneHolderNotFound links a gone of a session that has no holder. The Result fails with not_found, and the
// link is never dialed.
func TestHostLinkGoneHolderNotFound(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent, _ := newLinkAgent(t, local, stateDir)
	dialed := false
	dial := func(context.Context) (net.Conn, error) {
		dialed = true
		return nil, errors.New("the link of an unknown holder was dialed")
	}
	res := agent.Link(t.Context(), goneWork(linkID, "unknown", 0), dial)
	if res.GetOk() || res.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_NOT_FOUND {
		t.Fatalf("gone of an unknown session = %+v, want a failed Result with result_code NOT_FOUND", res)
	}
	if dialed {
		t.Fatal("the link of an unknown session was dialed")
	}
}
