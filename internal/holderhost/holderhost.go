// Package holderhost holds one host's session holders, by session id. A host is this machine, which Local runs
// sessions on, or another of the owner's machines, which a node Client reaches through that machine's agent. The
// session manager reaches every host through Host, so it never needs to know which one a session runs on.
//
// A session is never relaunched on another host: two copies of a session would write one tree.
package holderhost

import (
	"context"
	"errors"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
)

// ErrUnreachable means the host could not be reached: a remote host's agent did not answer, or the connection to it
// dropped before the answer came.
var ErrUnreachable = errors.New("holderhost: host unreachable")

// Host is one host's session holders, by session id. Each method acts on the holder of the session that id names, as
// the holder package's function of the same name acts on a session's holder directory.
type Host interface {
	// Launch starts the session that spec describes under a holder on the host, and returns it as a session, as
	// session.Start does. The session's id is spec.Session.
	Launch(ctx context.Context, spec Spec) (*session.Attached, error)
	// Reattach takes over the holder of session id, at replayFrom, speaking version, as holder.Reattach does. Its errors
	// match holder.ErrGone, holder.ErrUnattachable and holder.ErrNoAnswer exactly as holder.Reattach's do, or match
	// ErrUnreachable.
	Reattach(ctx context.Context, id string, replayFrom int64, version int) (Process, []string, error)
	// Stop ends the holder of session id, and leaves its directory in place, as holder.Stop does.
	Stop(ctx context.Context, id string) error
	// Kill ends the holder of session id without asking it, as holder.Kill does.
	Kill(ctx context.Context, id string) error
	// Clear empties the holder directory of session id so a new holder can start there, as holder.Clear does.
	Clear(ctx context.Context, id string) error
	// StopOrphan stops the child that the gone holder of session id recorded, as holder.StopOrphan does.
	StopOrphan(ctx context.Context, id string) error
	// Sessions returns the ids that have a holder directory on the host.
	Sessions(ctx context.Context) ([]string, error)
	// Reach reports whether the host is reachable now, and returns a channel that closes at the next change in that.
	Reach() (bool, <-chan struct{})
}

// Process is a session's child as its host hands it over: a session.Process that a caller may leave running, Detach, that
// takes the stdout offset its output resumes from, SetReplayFrom, whose exit record Exit returns, and that reports the wire
// version its holder speaks, Version. *holder.Process satisfies Process, and so does a process whose holder is followed
// through its host.
type Process interface {
	session.Process
	// Detach leaves the child running and ends the process, so that its holder keeps the child for the next attach.
	Detach() error
	// SetReplayFrom tells the process the stdout offset its output resumes from.
	SetReplayFrom(off int64)
	// Exit returns the exit record, and whether the holder wrote one. It is meaningful once the child has ended.
	Exit() (holder.Exit, bool)
	// Version returns the wire version the holder speaks.
	Version() int
}

var _ Process = (*holder.Process)(nil)

// Gone is a session's child as its gone holder leaves it: a session.Process whose exit record Exit returns. Its stdin
// takes no writes and its Stop does nothing, since the child has ended. *holder.Gone satisfies Gone.
type Gone interface {
	session.Process
	// Exit returns the exit record, and whether the holder wrote one.
	Exit() (holder.Exit, bool)
}

var _ Gone = (*holder.Gone)(nil)

// Spec describes one session's launch on its host. Session names the holder, Dir the working directory,
// and Resume the chosen harness's native thread or session ID. An empty Harness selects Claude.
// Agent identifies the step role. Agents carries only Claude's inline definitions. Both harnesses
// receive the role's model, effort, instructions, output schema and tool policy. Tools is nil when unset;
// an explicit empty list allows no tools. A harness that cannot enforce a policy refuses the launch.
// Step selects the restricted MCP server. ReadOnly selects Codex's read-only sandbox.
type Spec struct {
	// ReconcileHistory asks the controller to check carried prompts against the saved Codex thread.
	ReconcileHistory   bool
	Harness            string
	ReadOnly           bool
	Session            string
	Dir                string
	Resume             string
	Model              string
	Agent              string
	Agents             string
	Schema             string
	Effort             string
	AppendSystemPrompt string
	Tools              []string
	DisallowedTools    []string
	Step               bool
}
