package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"path/filepath"
	"sync"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// holdersName is the subdirectory of the state directory that holds each session's holder directory.
const holdersName = "holders"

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
	// fails.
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
	// fails. In production it is hostload.LocalState.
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

// hostState answers with the host's state, as the agent's HostState samples it. An agent with no HostState fails, as
// does a HostState that fails.
func (a *Agent) hostState(ctx context.Context, result *fleetv1.Result) error {
	if a.cfg.HostState == nil {
		return errors.New("agent serves no host state")
	}
	state, err := a.cfg.HostState(ctx)
	if err != nil {
		return err
	}
	result.Answer = &fleetv1.Result_HostState{HostState: hostStateAnswer(state)}
	return nil
}

// wakePane types wake's text into pane wake's pane of the tmux server wake's server, through the agent's WakePane, and
// answers whether it typed the text. An agent with no WakePane fails, as does a WakePane that fails.
func (a *Agent) wakePane(ctx context.Context, wake *fleetv1.WakePane, result *fleetv1.Result) error {
	if a.cfg.WakePane == nil {
		return errors.New("agent wakes no panes")
	}
	woke, err := a.cfg.WakePane(ctx, wake.GetServer(), wake.GetPane(), wake.GetText())
	if err != nil {
		return err
	}
	result.Answer = &fleetv1.Result_WakePane{WakePane: &fleetv1.WakePaneAnswer{Woke: woke}}
	return nil
}

// declinePane declines the question decline's question hash names on pane decline's pane, through the agent's
// HostPanes. A refusal because the question is not open, or because the pane is in a tmux mode, keeps the result_code
// that its error names, and any other failure, or an agent with no HostPanes, fails.
func (a *Agent) declinePane(ctx context.Context, decline *fleetv1.DeclinePane) error {
	if a.cfg.Panes == nil {
		return errors.New("agent serves no panes")
	}
	if err := a.cfg.Panes.DeclinePane(ctx, decline.GetPane(), decline.GetQuestionHash()); err != nil {
		return fmt.Errorf("node: decline the question on pane %s: %w", decline.GetPane(), err)
	}
	return nil
}

// sessions answers with the ids of the sessions that have a holder directory on this machine.
func (a *Agent) sessions(ctx context.Context, result *fleetv1.Result) error {
	ids, err := a.cfg.Holders.Sessions(ctx)
	if err != nil {
		return fmt.Errorf("node: list the sessions: %w", err)
	}
	result.Answer = &fleetv1.Result_Sessions{Sessions: &fleetv1.SessionsAnswer{Sessions: ids}}
	return nil
}

// launch starts the session that launch names under a holder on this machine, and then detaches the launch's own
// process and keeps the holder attached. The launch's step flag and its claude agent, agents and schema options pass to
// the holder unchanged, so a step or a session that names those options runs on this machine too. A launch that names
// no spec is refused. A session whose holder is live fails with HOLDER_LIVE, and so does a holder launch that reports
// the session's lock held, since the launch does not start a second holder over a live one.
func (a *Agent) launch(ctx context.Context, launch *fleetv1.Launch) error {
	spec := launch.GetLaunch()
	if spec == nil {
		return errors.New("node: launch names no spec")
	}
	session := launch.GetSession()
	dir, err := a.holderPath(session)
	if err != nil {
		return err
	}
	live, err := holder.Live(dir)
	if err != nil {
		return fmt.Errorf("node: holder of session %s: %w", session, err)
	}
	if live {
		return holderLive(session)
	}
	sess, err := a.cfg.Holders.Launch(ctx, holderhost.Spec{
		Session: session,
		Dir:     spec.GetDir(),
		Resume:  spec.GetResume(),
		Model:   spec.GetModel(),
		Agent:   spec.GetAgent(),
		Agents:  spec.GetAgents(),
		Schema:  spec.GetSchema(),
		Step:    spec.GetStep(),
	})
	if err != nil {
		if errors.Is(err, holder.ErrLocked) {
			return holderLive(session)
		}
		return fmt.Errorf("node: launch session %s: %w", session, err)
	}
	if err = sess.Detach(); err != nil {
		a.cfg.Logger.WarnContext(ctx, "node: detach a launched session", "session", session, "err", err)
	}
	a.keep(ctx, session)
	return nil
}

// holderLive returns the error that a launch of session fails with when a live holder already holds it. Its result_code
// is HOLDER_LIVE, which the controller takes over rather than reports, and its message names the session.
func holderLive(session string) error {
	return codedError{
		code: fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE,
		err:  fmt.Errorf("node: session %s already has a live holder", session),
	}
}

// holderOp runs op, which ends, clears or stops the orphan of the holder of session id as Holders does, on the session.
// The session must have a holder directory on this machine.
func (a *Agent) holderOp(ctx context.Context, id string, op func(context.Context, string) error) error {
	if _, err := a.holderOf(id); err != nil {
		return err
	}
	return op(ctx, id)
}

// end waits until session id's holder has ended, and answers with the exit record it wrote, when it wrote one. The wait
// ends when ctx does, since a caller of Answer has no connection whose end would end it early.
func (a *Agent) end(ctx context.Context, id string, result *fleetv1.Result) error {
	dir, err := a.holderOf(id)
	if err != nil {
		return err
	}
	exit, found, err := holder.Ended(ctx, dir)
	if err != nil {
		return fmt.Errorf("node: wait for the holder of session %s to end: %w", id, err)
	}
	var record *holder.Exit
	if found {
		record = &exit
	}
	result.Answer = &fleetv1.Result_End{End: exitAnswer(record)}
	return nil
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
	if _, statErr := lstatUnder(filepath.Dir(dir), filepath.Base(dir)); statErr != nil {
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
