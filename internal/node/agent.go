package node

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	"github.com/joshsymonds/vada/internal/holder"
	"github.com/joshsymonds/vada/internal/holderhost"
	"github.com/joshsymonds/vada/internal/hostexec"
	"github.com/joshsymonds/vada/internal/roles"
)

// holdersName is the subdirectory of the state directory that holds each session's holder directory.
const holdersName = "holders"

// Clock is the clock an Agent reads its time from and times its waits on. Now is its time, and After returns a channel that
// receives once d has passed.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// wallClock is the Clock of a running agent: the wall clock.
type wallClock struct{}

// Now returns the wall clock's time.
func (wallClock) Now() time.Time { return time.Now() }

// After returns time.After(d).
func (wallClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// AgentConfig configures an Agent: the holders of this machine that it serves, the state directory those holders live in,
// the scope they run in, and its logger.
type AgentConfig struct {
	RunCommand func(context.Context, string, string, *fleetv1.CommandWork) (*fleetv1.CommandAnswer, error)
	// Holders is this machine's holders, which the ops act on. In production it is a holderhost.Local over StateDir.
	Holders holderhost.Host
	// StateDir is the state directory that Holders keeps its sessions in, so each session's holder directory is
	// StateDir/holders/<id>. The follows and the end op reach a holder's socket and lock there, so they fail when it is
	// empty.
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
	// ConfigDir is the Vada config directory, ~/.config/vada or $XDG_CONFIG_HOME/vada. The git and file ops may
	// name paths under it, as they may under Roots and StateDir. Empty allows none.
	ConfigDir string
	// ClaudeDir is Claude's directory, ~/.claude, where its settings live. The git and file ops may name
	// paths under it. Empty allows none.
	ClaudeDir string
	// Local is this machine's hostexec.Local, which the git and file ops act on. Nil takes
	// hostexec.NewLocal().
	Local *hostexec.Local
	// WakePane types text into pane of the tmux server column server when the pane is idle, and reports whether it did.
	// Nil wakes no pane.
	WakePane func(ctx context.Context, server, pane, text string) (bool, error)
	// AttachClock selects a session's clock for attach attempts and retries. Nil uses the wall clock.
	AttachClock func(session string) Clock
	// Logger receives the agent's diagnostics. Nil discards them.
	Logger *slog.Logger
}

// Agent runs the host work of this machine's holders: Answer runs the work that needs no connection, and Follow the
// work that follows a holder's stdout.
type Agent struct {
	cfg          AgentConfig
	modelQueries singleflight.Group
	// mu guards tenders.
	mu sync.Mutex
	// tenders holds the tender of each follow Work that is running, by the Work's id.
	tenders map[string]*tender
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
	if cfg.AttachClock == nil {
		cfg.AttachClock = func(string) Clock { return wallClock{} }
	}
	return &Agent{
		cfg:     cfg,
		tenders: make(map[string]*tender),
	}, nil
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

// A native launch deliberately leaves the Claude field empty: a node that does not
// know the native field must reject the work rather than launch the wrong harness.
func launchOptions(launch *fleetv1.Launch) (*fleetv1.LaunchSpec, error) {
	spec, native := launch.GetLaunch(), launch.GetNative()
	switch {
	case spec != nil && native != nil:
		return nil, errors.New("node: launch names two specs")
	case native != nil:
		if !roles.Native(native.GetHarness()) {
			return nil, fmt.Errorf("node: unsupported native harness %q", native.GetHarness())
		}
		return native, nil
	case spec == nil:
		return nil, errors.New("node: launch names no spec")
	case spec.GetHarness() != "" && spec.GetHarness() != roles.HarnessClaude:
		return nil, fmt.Errorf("node: invalid Claude launch harness %q", spec.GetHarness())
	default:
		return spec, nil
	}
}

// launch starts a holder and detaches. A duplicate launch reports HOLDER_LIVE without
// starting another process; the controller will follow the one already started.
func (a *Agent) launch(ctx context.Context, launch *fleetv1.Launch) error {
	spec, err := launchOptions(launch)
	if err != nil {
		return err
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
	return a.launchDetached(ctx, holderhost.Spec{
		Harness:            spec.GetHarness(),
		ReadOnly:           spec.GetReadOnly(),
		Session:            session,
		Dir:                spec.GetDir(),
		Resume:             spec.GetResume(),
		Model:              spec.GetModel(),
		Agent:              spec.GetAgent(),
		Agents:             spec.GetAgents(),
		Schema:             spec.GetSchema(),
		Effort:             spec.GetEffort(),
		AppendSystemPrompt: spec.GetAppendSystemPrompt(),
		Generation:         spec.GetGeneration(),
		Tools:              toolNames(spec.GetTools()),
		DisallowedTools:    spec.GetDisallowedTools(),
		Step:               spec.GetStep(),
	})
}

// A Codex holder must be started raw. Only the controller initializes the app-server
// and starts or resumes the thread, after its follow is attached.
type codexLauncher interface {
	LaunchCodex(context.Context, holderhost.Spec) (*holder.Process, error)
}

func (a *Agent) launchDetached(ctx context.Context, spec holderhost.Spec) error {
	var sess interface{ Detach() error }
	var err error
	switch {
	case roles.Bridged(spec.Harness):
		local, ok := a.cfg.Holders.(interface {
			LaunchBridge(context.Context, holderhost.Spec) (*holder.Process, error)
		})
		if !ok {
			return fmt.Errorf("node: this host cannot launch %s", spec.Harness)
		}
		sess, err = local.LaunchBridge(ctx, spec)
	case spec.Harness == roles.HarnessCodex:
		local, ok := a.cfg.Holders.(codexLauncher)
		if !ok {
			return errors.New("node: this host cannot launch Codex")
		}
		sess, err = local.LaunchCodex(ctx, spec)
	default:
		sess, err = a.cfg.Holders.Launch(ctx, spec)
	}
	if err != nil {
		if errors.Is(err, holder.ErrLocked) {
			return holderLive(spec.Session)
		}
		return fmt.Errorf("node: launch session %s: %w", spec.Session, err)
	}
	if err = sess.Detach(); err != nil {
		a.cfg.Logger.WarnContext(ctx, "node: detach a launched session", "session", spec.Session, "err", err)
	}
	return nil
}

// toolNames returns the names of list as a slice, which is non-nil whenever list is set, even when it names none, so that
// an empty allow list reaches the holder as a set list. It is nil when list is unset.
func toolNames(list *fleetv1.ToolList) []string {
	if list == nil {
		return nil
	}
	return append([]string{}, list.GetNames()...)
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
