package node

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/exectest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
)

// fakeClaudeScript stands in for claude. It writes two stdout lines, and then reads its stdin until the stdin ends.
const fakeClaudeScript = `#!/bin/sh
printf '%s\n' '{"type":"system","subtype":"init"}'
printf '%s\n' '{"type":"fake","n":2}'
while IFS= read -r _; do :; done
`

// firstLine and secondLine are the two stdout lines that the fake claude writes.
const (
	firstLine  = "{\"type\":\"system\",\"subtype\":\"init\"}\n"
	secondLine = "{\"type\":\"fake\",\"n\":2}\n"
)

// keptLog is a slog handler that sends the session of each keeper's attach on kept. A test waits on kept for a keeper to
// attach, so that it never sleeps.
type keptLog struct {
	kept chan<- string
}

func (keptLog) Enabled(context.Context, slog.Level) bool { return true }

func (k keptLog) Handle(_ context.Context, record slog.Record) error {
	if record.Message != keptMessage {
		return nil
	}
	record.Attrs(func(attr slog.Attr) bool {
		if attr.Key == "session" {
			k.kept <- attr.Value.String()
		}
		return true
	})
	return nil
}

func (k keptLog) WithAttrs([]slog.Attr) slog.Handler { return k }

func (k keptLog) WithGroup(string) slog.Handler { return k }

// newShortRoot creates a temporary directory to use as a state directory. A socket path must fit in the socket address
// limit, which a t.TempDir path can exceed. The caller removes the root.
func newShortRoot() (string, error) {
	root, err := os.MkdirTemp("", "node")
	if err != nil {
		return "", fmt.Errorf("make state directory: %w", err)
	}
	return root, nil
}

// shortStateDir returns a state directory from newShortRoot, which is removed when the test ends.
func shortStateDir(t *testing.T) string {
	t.Helper()
	root, err := newShortRoot()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove %s: %v", root, err)
		}
	})
	return root
}

// nodeLocal returns the Local that an agent serves in these tests, and the state directory it keeps its holders in. The
// Local runs the fake claude under sh and has a HOME of its own. Every session it holds is cleared when the test ends.
func nodeLocal(t *testing.T) (*holderhost.Local, string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte(fakeClaudeScript), 0o700)
	stateDir := shortStateDir(t)
	local := holderhost.NewLocal(holderhost.LocalConfig{
		Shell:    sh,
		Claude:   claude,
		Environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		StateDir: stateDir,
	})
	t.Cleanup(func() { clearSessions(t, local) })
	return local, stateDir
}

// clearSessions clears every session that local holds, so that no holder outlives the test.
func clearSessions(t *testing.T, local *holderhost.Local) {
	t.Helper()
	ids, err := local.Sessions(context.Background())
	if err != nil {
		t.Errorf("list sessions: %v", err)
	}
	for _, id := range ids {
		if err = local.Clear(context.Background(), id); err != nil {
			t.Errorf("clear session %s: %v", id, err)
		}
	}
}

// awaitKept waits until a keeper reports that it attached to session id.
func awaitKept(t *testing.T, kept <-chan string, id string) {
	t.Helper()
	if got := <-kept; got != id {
		t.Fatalf("keeper attached to session %q, want %q", got, id)
	}
}

// exitStopped reports whether exit is the exit record of a child that a stop ended.
func exitStopped(exit *holder.Exit) bool {
	return exit != nil && exit.Reason == holder.ReasonStopped
}

// spliceAttach speaks the holder wire over the splice that conn is: it greets the holder, attaches at offset, and returns
// the frames that the holder sends from then on.
func spliceAttach(t *testing.T, conn net.Conn, reader *bufio.Reader, offset int64) *holder.FrameReader {
	t.Helper()
	writeHolderFrame(t, conn, holder.Frame{Type: holder.TypeHello, Version: holder.WireVersion})
	frames := holder.NewFrameReader(reader)
	if got := readHolderFrame(t, frames); got.Type != holder.TypeHello {
		t.Fatalf("holder answered hello with %q, want hello", got.Type)
	}
	writeHolderFrame(t, conn, holder.Frame{Type: holder.TypeAttach, ReplayFrom: offset})
	if got := readHolderFrame(t, frames); got.Type != holder.TypeAttached {
		t.Fatalf("holder answered attach with %q, want attached", got.Type)
	}
	return frames
}

// writeHolderFrame writes frame to conn in the holder wire's form.
func writeHolderFrame(t *testing.T, conn net.Conn, frame holder.Frame) {
	t.Helper()
	if err := holder.WriteFrame(conn, frame); err != nil {
		t.Fatalf("write a %s frame: %v", frame.Type, err)
	}
}

// readHolderFrame reads the next frame that the holder sent.
func readHolderFrame(t *testing.T, frames *holder.FrameReader) holder.Frame {
	t.Helper()
	frame, err := frames.Read()
	if err != nil {
		t.Fatalf("read a holder frame: %v", err)
	}
	return frame
}

// readOutput reads the child's stdout from frames, which start at offset, until it has n bytes, and returns them. Each out
// frame must start where the one before it ended.
func readOutput(t *testing.T, frames *holder.FrameReader, offset int64, n int) string {
	t.Helper()
	var out []byte
	for len(out) < n {
		frame := readHolderFrame(t, frames)
		if frame.Type != holder.TypeOut {
			t.Fatalf("holder sent a %s frame, want out", frame.Type)
		}
		if want := offset + int64(len(out)); frame.Offset != want {
			t.Fatalf("out frame at offset %d, want %d", frame.Offset, want)
		}
		out = append(out, frame.Data...)
	}
	return string(out)
}

// launchRecorder is a holderhost.Host that records the Spec of each launch, and refuses the launch, so a test sees the
// Spec an agent hands its Holders without a session starting. Every other op is the embedded Local's.
type launchRecorder struct {
	*holderhost.Local
	specs chan holderhost.Spec
}

// Launch records spec, and refuses the launch with an error that names it.
func (r launchRecorder) Launch(_ context.Context, spec holderhost.Spec) (*session.Session, error) {
	r.specs <- spec
	return nil, errors.New("recorded launch")
}

// call returns the Response that the agent gives req: serve answers each op with the outcome of the op that req names, as
// Answer and Link do for the Work of that op.
func call(t *testing.T, agent *Agent, req Request) Response {
	t.Helper()
	return agent.serve(t.Context(), req)
}

// TestNodeAgentLaunchesAttachesAndStaysAttached launches a headless session on the agent's Local, under the agent's state
// directory. It attaches to the session's holder over a link from the start and then from an offset, reading the child's
// output each time. Once the controller closes each link, the agent keeps the holder attached.
func TestNodeAgentLaunchesAttachesAndStaysAttached(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent, kept := newLinkAgent(t, local, stateDir)
	launchLinkSession(t, agent, kept, "s1")
	if _, err := os.Stat(filepath.Join(stateDir, holdersName, "s1")); err != nil {
		t.Fatalf("the session has no holder directory under the agent's state directory: %v", err)
	}

	dial, controller := pipeLink(t)
	if res := agent.Link(t.Context(), attachWork("s1", 0), dial); !res.GetOk() {
		t.Fatalf("attach from offset 0 = %+v, want the ok Result", res)
	}
	frames := spliceAttach(t, controller, bufio.NewReader(controller), 0)
	if got, want := readOutput(t, frames, 0, len(firstLine)+len(secondLine)), firstLine+secondLine; got != want {
		t.Fatalf("stdout from offset 0 = %q, want %q", got, want)
	}
	if err := controller.Close(); err != nil {
		t.Fatal(err)
	}
	awaitKept(t, kept, "s1")

	dial, controller = pipeLink(t)
	if res := agent.Link(t.Context(), attachWork("s1", int64(len(firstLine))), dial); !res.GetOk() {
		t.Fatalf("attach from offset %d = %+v, want the ok Result", len(firstLine), res)
	}
	frames = spliceAttach(t, controller, bufio.NewReader(controller), int64(len(firstLine)))
	if got := readOutput(t, frames, int64(len(firstLine)), len(secondLine)); got != secondLine {
		t.Fatalf("stdout from offset %d = %q, want %q", len(firstLine), got, secondLine)
	}
	if err := controller.Close(); err != nil {
		t.Fatal(err)
	}
	awaitKept(t, kept, "s1")
}

// TestNodeAgentPassesStepAndClaudeOptionsToHolders hands a step launch, and a launch that names claude's agent, agents or
// schema options, to the agent's Holders with each field set, since steps and such sessions run on the agent's machine.
func TestNodeAgentPassesStepAndClaudeOptionsToHolders(t *testing.T) {
	local, stateDir := nodeLocal(t)
	specs := make(chan holderhost.Spec, 4)
	agent, _ := newLinkAgent(t, launchRecorder{Local: local, specs: specs}, stateDir)
	for _, tc := range []struct {
		name string
		spec LaunchSpec
		want holderhost.Spec
	}{
		{name: "step", spec: LaunchSpec{Step: true}, want: holderhost.Spec{Step: true}},
		{name: "agent", spec: LaunchSpec{Agent: "reviewer"}, want: holderhost.Spec{Agent: "reviewer"}},
		{name: "agents", spec: LaunchSpec{Agents: `{"a":{}}`}, want: holderhost.Spec{Agents: `{"a":{}}`}},
		{name: "schema", spec: LaunchSpec{Schema: `{"type":"object"}`}, want: holderhost.Spec{Schema: `{"type":"object"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := tc.spec
			spec.Dir = t.TempDir()
			resp := call(t, agent, Request{Op: OpLaunch, Session: tc.name, Launch: &spec})
			if resp.Code != CodeFailed {
				t.Fatalf("launch with %s got %+v, want the recorder's refusal", tc.name, resp)
			}
			select {
			case got := <-specs:
				want := tc.want
				want.Session = tc.name
				want.Dir = spec.Dir
				if got != want {
					t.Fatalf("holders got spec %+v, want %+v", got, want)
				}
			default:
				t.Fatalf("launch with %s never reached the agent's holders", tc.name)
			}
		})
	}
}

// TestNodeAgentSessionsListsSessionAndAnswersUnknownsWithErrors lists the session that a launch started. It answers an op
// that the agent does not serve, and an op on a session the agent does not know, with an error response, and an attach to
// such a session fails its link with not_found.
func TestNodeAgentSessionsListsSessionAndAnswersUnknownsWithErrors(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent, kept := newLinkAgent(t, local, stateDir)
	launchLinkSession(t, agent, kept, "listed")

	listed := call(t, agent, Request{Op: OpSessions})
	if !slices.Equal(listed.Sessions, []string{"listed"}) {
		t.Fatalf("sessions = %v, want [listed]", listed.Sessions)
	}
	if resp := call(t, agent, Request{Op: "bogus"}); resp.Code != CodeFailed {
		t.Fatalf("an unknown op got %+v, want code %q", resp, CodeFailed)
	}
	for _, op := range []Op{OpStop, OpKill, OpClear, OpStopOrphan, OpEnd} {
		if resp := call(t, agent, Request{Op: op, Session: "unknown"}); resp.Code != CodeGone {
			t.Fatalf("%s of an unknown session got %+v, want code %q", op, resp, CodeGone)
		}
	}
	dial, _ := pipeLink(t)
	res := agent.Link(t.Context(), attachWork("unknown", 0), dial)
	if res.GetOk() || res.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_NOT_FOUND {
		t.Fatalf("attach to an unknown session = %+v, want a failed Result with result_code NOT_FOUND", res)
	}
}

// TestNodeAgentEndWaitsUntilStop has end wait on a session while the controller stops it, and then answers with the exit
// record that the stop left.
func TestNodeAgentEndWaitsUntilStop(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent, kept := newLinkAgent(t, local, stateDir)
	launchLinkSession(t, agent, kept, "ended")

	ended := make(chan Response, 1)
	go func() { ended <- call(t, agent, Request{Op: OpEnd, Session: "ended"}) }()
	if resp := call(t, agent, Request{Op: OpStop, Session: "ended"}); resp.Code != "" {
		t.Fatalf("stop: %+v", resp)
	}
	if end := <-ended; end.Code != "" || !exitStopped(end.Exit) {
		t.Fatalf("end = %+v, want code none and the stopped exit record", end)
	}
}

// TestNodeAgentStopKillAndClearEndSession ends three sessions. Stop ends one, and end then answers with the record of that
// stop. Kill ends another, and end answers once its lock is free. Clear removes the third holder's directory, so end finds
// the session unknown and sessions no longer lists it.
func TestNodeAgentStopKillAndClearEndSession(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent, kept := newLinkAgent(t, local, stateDir)
	for _, id := range []string{"stopped", "killed", "cleared"} {
		launchLinkSession(t, agent, kept, id)
	}

	if resp := call(t, agent, Request{Op: OpStop, Session: "stopped"}); resp.Code != "" {
		t.Fatalf("stop: %+v", resp)
	}
	stopped := call(t, agent, Request{Op: OpEnd, Session: "stopped"})
	if !exitStopped(stopped.Exit) {
		t.Fatalf("end after stop = %+v, want the stopped exit record", stopped)
	}

	if resp := call(t, agent, Request{Op: OpKill, Session: "killed"}); resp.Code != "" {
		t.Fatalf("kill: %+v", resp)
	}
	if resp := call(t, agent, Request{Op: OpEnd, Session: "killed"}); resp.Code != "" {
		t.Fatalf("end after kill = %+v, want no code", resp)
	}

	if resp := call(t, agent, Request{Op: OpClear, Session: "cleared"}); resp.Code != "" {
		t.Fatalf("clear: %+v", resp)
	}
	if resp := call(t, agent, Request{Op: OpEnd, Session: "cleared"}); resp.Code != CodeGone {
		t.Fatalf("end after clear = %+v, want code %q", resp, CodeGone)
	}

	resp := call(t, agent, Request{Op: OpSessions})
	if !slices.Equal(resp.Sessions, []string{"killed", "stopped"}) {
		t.Fatalf("sessions after clear = %v, want [killed stopped]", resp.Sessions)
	}
}
