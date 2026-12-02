package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// holdersName is the subdirectory of the state directory that holds each session's holder directory.
const holdersName = "holders"

// CodeHolderLive is the code of a launch that a live holder answers: the session's holder holds its lock, so the launch
// does not start another. It is not a failure. The controller takes the live holder over and attaches it.
const CodeHolderLive Code = "holder-live"

// AgentConfig configures an Agent: the holders of this machine that it serves, the state directory those holders live in,
// the scope they run in, and its logger.
type AgentConfig struct {
	// Holders is this machine's holders, which the ops act on. In production it is a holderhost.Local over StateDir.
	Holders holderhost.Host
	// StateDir is the state directory that Holders keeps its sessions in, so each session's holder directory is
	// StateDir/holders/<id>. The attach and gate-attach links, the keepers and the end op reach a holder's socket and
	// lock there, so they fail when it is empty.
	StateDir string
	// Scope is the absolute path of systemd-run that runs each holder in its own user scope, as holderhost.LocalConfig.Scope
	// names it. Empty when the holders run plainly.
	Scope string
	// Panes is this machine's panes, which the pane ops serve. Nil means the agent serves no panes, and each pane op
	// answers CodeFailed.
	Panes HostPanes
	// Roots are the absolute directories whose folders the agent reports and checks. Each root's folders are reported
	// together, and a folder is admitted when it lies under any one of them. Empty serves none.
	Roots []string
	// ConfigDir is the orrery config directory, ~/.config/orrery or $XDG_CONFIG_HOME/orrery. The git, file, gate and
	// leftover ops may name paths under it, as they may under Roots and StateDir. Empty allows none.
	ConfigDir string
	// ClaudeDir is Claude's directory, ~/.claude, where the Claude agent definitions live. The git, file, gate and
	// leftover ops may name paths under it. Empty allows none.
	ClaudeDir string
	// ManagedDir is Claude Code's managed settings directory, agents.ManagedDir. The file ops that only read may name
	// paths under it, so a controller can resolve a step's agents here. Empty allows none.
	ManagedDir string
	// Local is this machine's hostexec.Local, which the git, file, gate and leftover ops act on. Nil takes
	// hostexec.NewLocal().
	Local *hostexec.Local
	// WakePane types text into pane of the tmux server column server when the pane is idle, and reports whether it did.
	// Nil wakes no pane.
	WakePane func(ctx context.Context, server, pane, text string) (bool, error)
	// HostState samples this machine's state, which the host-state op answers with. Nil serves no host state, and the op
	// answers CodeFailed. In production it is hostload.LocalState.
	HostState func(ctx context.Context) (grants.HostState, error)
	// Logger receives the agent's diagnostics. Nil discards them.
	Logger *slog.Logger
}

// Agent runs the host work of this machine's holders: Answer runs the work that needs no connection, and Link the work that
// splices one.
type Agent struct {
	cfg AgentConfig
	// mu guards keepers and splices.
	mu sync.Mutex
	// keepers holds the keeper running on each session that has one.
	keepers map[string]*keeper
	// splices counts the splices open on each session. No keeper attaches to a session while a splice is open on it.
	splices map[string]int
}

// NewAgent returns the Agent that cfg describes. It fails when cfg has no Holders, since an agent with no holders has
// nothing that its ops can act on.
func NewAgent(cfg AgentConfig) (*Agent, error) {
	if cfg.Holders == nil {
		return nil, errors.New("node: agent has no holders")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.Local == nil {
		cfg.Local = hostexec.NewLocal()
	}
	return &Agent{cfg: cfg, keepers: make(map[string]*keeper), splices: make(map[string]int)}, nil
}

// answer returns the one Response to req, for the ops that answer at once. An op this agent does not serve gets a failure
// that says so.
func (a *Agent) answer(ctx context.Context, req Request) Response {
	switch req.Op {
	case OpSessions:
		return a.sessions(ctx)
	case OpLaunch:
		return a.launch(ctx, req)
	case OpStop, OpKill, OpClear, OpStopOrphan:
		return a.act(ctx, req.Op, req.Session)
	case OpHostState:
		return a.hostState(ctx)
	case OpWakePane:
		return a.wakePane(ctx, req)
	case OpDeclinePane:
		return a.declinePane(ctx, req)
	default:
		return a.answerHostOp(ctx, req)
	}
}

// answerHostOp returns the one Response to req, for the git, file, gate, leftover and liveness ops, which act on this
// machine through the agent's Local and are confined to its allowed directories. An op this agent does not serve gets a
// failure that says so.
func (a *Agent) answerHostOp(ctx context.Context, req Request) Response {
	switch req.Op {
	case OpFile:
		return a.file(ctx, req.File)
	case OpGateLaunch:
		return a.gateLaunch(ctx, req.Gate)
	case OpGateStop:
		return a.gateStop(ctx, req.HolderDir)
	case OpGateClear:
		return a.gateClear(ctx, req.HolderDir)
	case OpExitRecord:
		return a.exitRecord(req.HolderDir)
	case OpKillLeftovers:
		return a.killLeftovers(req.HolderDir)
	case OpHolderAlive:
		return a.holderAlive(req.HolderDir)
	case OpProcessAlive:
		return Response{Alive: processAlive(req.PID, req.Start)}
	default:
		return Response{Code: CodeFailed, Message: fmt.Sprintf("node: agent does not serve op %s", req.Op)}
	}
}

// noPanes returns the Response that a pane op gets from an agent with no HostPanes.
func noPanes() Response {
	return Response{Code: CodeFailed, Message: "agent serves no panes"}
}

// hostState answers with the host's state, as the agent's HostState samples it. An agent with no HostState answers
// CodeFailed, as does a HostState that fails.
func (a *Agent) hostState(ctx context.Context) Response {
	if a.cfg.HostState == nil {
		return Response{Code: CodeFailed, Message: "agent serves no host state"}
	}
	state, err := a.cfg.HostState(ctx)
	if err != nil {
		return failed(err)
	}
	return Response{HostState: &state}
}

// wakePane types req.Text into pane req.Pane of the tmux server req.Server, through the agent's WakePane, and answers
// whether it typed the text. An agent with no WakePane answers CodeFailed, as does a WakePane that fails.
func (a *Agent) wakePane(ctx context.Context, req Request) Response {
	if a.cfg.WakePane == nil {
		return Response{Code: CodeFailed, Message: "agent wakes no panes"}
	}
	woke, err := a.cfg.WakePane(ctx, req.Server, req.Pane, req.Text)
	if err != nil {
		return Response{Code: CodeFailed, Message: err.Error()}
	}
	return Response{Woke: woke}
}

// declinePane declines the question req.QuestionHash names on pane req.Pane, through the agent's HostPanes. A refusal
// because the question is not open answers CodeQuestionNotOpen, one because the pane is in a tmux mode CodePaneInMode,
// and any other failure, or an agent with no HostPanes, CodeFailed.
func (a *Agent) declinePane(ctx context.Context, req Request) Response {
	if a.cfg.Panes == nil {
		return noPanes()
	}
	err := a.cfg.Panes.DeclinePane(ctx, req.Pane, req.QuestionHash)
	switch {
	case err == nil:
		return Response{}
	case errors.Is(err, ErrQuestionNotOpen):
		return Response{Code: CodeQuestionNotOpen, Message: err.Error()}
	case errors.Is(err, ErrPaneInMode):
		return Response{Code: CodePaneInMode, Message: err.Error()}
	default:
		return Response{Code: CodeFailed, Message: err.Error()}
	}
}

// sessions answers with the ids of the sessions that have a holder directory on this machine.
func (a *Agent) sessions(ctx context.Context) Response {
	ids, err := a.cfg.Holders.Sessions(ctx)
	if err != nil {
		return failed(err)
	}
	return Response{Sessions: ids}
}

// launch starts the session that req's Launch describes under a holder on this machine, and then detaches the launch's
// own process and keeps the holder attached. The launch's step flag and its claude agent, agents and schema options pass
// to the holder unchanged, so a step or a session that names those options runs on this machine too. A launch that names
// no spec is refused. A session whose holder is live answers CodeHolderLive, and so does a holder launch that reports
// the session's lock held, since the launch does not start a second holder over a live one.
func (a *Agent) launch(ctx context.Context, req Request) Response {
	spec := req.Launch
	if spec == nil {
		return Response{Code: CodeFailed, Message: "node: launch names no spec"}
	}
	dir, err := a.holderPath(req.Session)
	if err != nil {
		return failed(err)
	}
	live, err := holder.Live(dir)
	if err != nil {
		return failed(err)
	}
	if live {
		return holderLive(req.Session)
	}
	sess, err := a.cfg.Holders.Launch(ctx, holderhost.Spec{
		Session: req.Session,
		Dir:     spec.Dir,
		Resume:  spec.Resume,
		Model:   spec.Model,
		Agent:   spec.Agent,
		Agents:  spec.Agents,
		Schema:  spec.Schema,
		Step:    spec.Step,
	})
	if err != nil {
		if errors.Is(err, holder.ErrLocked) {
			return holderLive(req.Session)
		}
		return failed(err)
	}
	if err = sess.Detach(); err != nil {
		a.cfg.Logger.WarnContext(ctx, "node: detach a launched session", "session", req.Session, "err", err)
	}
	a.keep(ctx, req.Session)
	return Response{}
}

// holderLive returns the Response that a launch of session answers when a live holder already holds it. Its code is
// CodeHolderLive, and its message names the session.
func holderLive(session string) Response {
	return Response{Code: CodeHolderLive, Message: fmt.Sprintf("node: session %s already has a live holder", session)}
}

// act runs the holder op that stops, kills, clears or stops the orphan of session id, as Holders does it. The session must
// have a holder directory on this machine.
func (a *Agent) act(ctx context.Context, op Op, id string) Response {
	if _, err := a.holderOf(id); err != nil {
		return failed(err)
	}
	var err error
	switch op {
	case OpStop:
		err = a.cfg.Holders.Stop(ctx, id)
	case OpKill:
		err = a.cfg.Holders.Kill(ctx, id)
	case OpClear:
		err = a.cfg.Holders.Clear(ctx, id)
	case OpStopOrphan:
		err = a.cfg.Holders.StopOrphan(ctx, id)
	default:
		return Response{Code: CodeFailed, Message: fmt.Sprintf("node: op %s does not act on a session", op)}
	}
	if err != nil {
		return failed(err)
	}
	return Response{}
}

// endOf waits until session id's holder has ended, and answers with its exit record. The wait ends when ctx does, since
// a caller of Answer has no connection whose end would end it early.
func (a *Agent) endOf(ctx context.Context, id string) Response {
	dir, err := a.holderOf(id)
	if err != nil {
		return failed(err)
	}
	return waitEnded(ctx, dir)
}

// waitEnded waits until the holder in dir has ended, and answers with the exit record it wrote, when it wrote one.
func waitEnded(ctx context.Context, dir string) Response {
	exit, found, err := holder.Ended(ctx, dir)
	if err != nil {
		return failed(err)
	}
	resp := Response{}
	if found {
		resp.Exit = &exit
	}
	return resp
}

// dialHolder dials the socket of the holder in dir. A dial that fails is classed by the holder's lock, as
// holder.AttachError classes it.
func (a *Agent) dialHolder(ctx context.Context, dir string) (net.Conn, error) {
	sock, err := holder.SocketPath(dir)
	if err != nil {
		return nil, fmt.Errorf("node: socket of %s: %w", dir, err)
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", sock)
	if err != nil {
		return nil, fmt.Errorf("node: dial the holder of %s: %w", dir, holder.AttachError(dir, err))
	}
	return conn, nil
}

// pump copies bytes both ways between conn and holderConn until one side ends, and then closes both. The bytes that
// reader yields go to holderConn, and a link passes its conn as reader.
func (a *Agent) pump(ctx context.Context, conn net.Conn, reader io.Reader, holderConn net.Conn) {
	ended := make(chan error, 2)
	go func() {
		_, err := io.Copy(holderConn, reader)
		ended <- err
	}()
	go func() {
		_, err := io.Copy(conn, holderConn)
		ended <- err
	}()
	first := <-ended
	a.closeConn(ctx, conn)
	a.closeConn(ctx, holderConn)
	second := <-ended
	if err := errors.Join(first, second); err != nil {
		a.cfg.Logger.DebugContext(ctx, "node: splice ended", "remote", conn.RemoteAddr().String(), "err", err)
	}
}

// failed returns the Response that reports err. An error the holder package classes as ErrGone or ErrUnattachable keeps
// that class as its Code, and any other error is CodeFailed.
func failed(err error) Response {
	code := CodeFailed
	switch {
	case errors.Is(err, holder.ErrGone):
		code = CodeGone
	case errors.Is(err, holder.ErrUnattachable):
		code = CodeUnattachable
	}
	return Response{Code: code, Message: err.Error()}
}

// holderPath returns the holder directory of session id under the state directory. It fails when the agent names no state
// directory, or when id is not a session id.
func (a *Agent) holderPath(id string) (string, error) {
	if a.cfg.StateDir == "" {
		return "", errors.New("node: agent names no state directory")
	}
	dir, err := holder.SessionDir(filepath.Join(a.cfg.StateDir, holdersName), id)
	if err != nil {
		return "", fmt.Errorf("node: holder of session %s: %w", id, err)
	}
	return dir, nil
}

// holderOf returns the holder directory of session id, which must exist. A session with no holder directory is unknown to
// this agent, so the error for it wraps holder.ErrGone.
func (a *Agent) holderOf(id string) (string, error) {
	dir, err := a.holderPath(id)
	if err != nil {
		return "", err
	}
	if _, statErr := os.Lstat(dir); statErr != nil {
		if errors.Is(statErr, fs.ErrNotExist) {
			return "", fmt.Errorf("node: session %s is unknown: %w", id, holder.ErrGone)
		}
		return "", fmt.Errorf("node: inspect the holder of session %s: %w", id, statErr)
	}
	return dir, nil
}

// closeConn closes conn. A conn that is already closed is not an error.
func (a *Agent) closeConn(ctx context.Context, conn net.Conn) {
	if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		a.cfg.Logger.WarnContext(ctx, "node: close a connection", "remote", conn.RemoteAddr().String(), "err", err)
	}
}
