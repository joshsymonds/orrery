// Package panehost serves one machine's panes to the controllers that watch it. A Host runs the machine's session
// registry watch, applies each registry update to its own tmux as the daemon does, and publishes each applied update as
// a node.PaneEvent. It also summarizes its panes and marks them seen on its own tmux, and publishes each summary or
// label it writes. Each watcher first gets a full listing of the panes the host lists, then every event, and a fresh
// full listing on each tick.
package panehost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/vada/internal/autoseen"
	"github.com/joshsymonds/vada/internal/conversation"
	"github.com/joshsymonds/vada/internal/daemon"
	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	"github.com/joshsymonds/vada/internal/node"
	"github.com/joshsymonds/vada/internal/open"
	"github.com/joshsymonds/vada/internal/paneregistry"
	"github.com/joshsymonds/vada/internal/panewatch"
	"github.com/joshsymonds/vada/internal/protocol"
	serverapi "github.com/joshsymonds/vada/internal/server"
	"github.com/joshsymonds/vada/internal/tmuxctl"
)

// listingInterval is how often Run sends a full listing to every watcher when Config.Ticks is nil.
const listingInterval = 10 * time.Second

// viewTimeout bounds the tmux calls of one done transition's auto-seen check. Observers must return quickly.
const viewTimeout = 2 * time.Second

// Config configures a Host.
type Config struct {
	// Name is the Vada name of the host. Handler names it as the host of each pane it serves.
	Name string
	// Dir is the session registry directory, ~/.claude/sessions.
	Dir string
	// Home is the home directory. Its .claude/projects holds the transcripts, and context stamps are searched under it.
	Home string
	// Proc tells whether a pid is alive, and reads the environment of a process.
	Proc paneregistry.Proc
	// DefaultServer is the machine's default tmux server. Its panes are listed even when no update names it.
	DefaultServer tmuxctl.Server
	// Ticks, when non-nil, is where Run takes the ticks that send each watcher a fresh full listing, in place of a ticker
	// every 10 s. It is a test seam: production leaves it nil.
	Ticks <-chan time.Time
	// Watch, when non-nil, runs the registry watch in place of panewatch.Run. It is a test seam: production leaves it nil.
	Watch func(ctx context.Context, cfg panewatch.Config) error
	// Claude is the path of the claude binary that runs each summary of the host's panes.
	Claude string
	// Models maps each proxy context name to its summary model, as summary.Config.Models does.
	Models map[string]string
	// Viewer reports whether a client of a pane's tmux server shows the pane, for the auto-seen check of a done pane. Nil
	// takes autoseen.Viewing.
	Viewer autoseen.Viewer
	// Seen, when non-nil, is called with a pane and the seen time once a done pane's auto-seen check marks the pane
	// seen. The host calls it while it holds its lock, so it must not wait on the host. Nil reports nothing.
	Seen func(pane string, seen int64)
	// Sends reads the sends to a pane for the echo marking of its conversations, as serverapi.HostPanesConfig.Sends
	// does. Nil marks no echo.
	Sends func(ctx context.Context, pane string, from, to int64) ([]conversation.Send, error)
	// ReportSeen receives the pane and the seen time of each MarkSeen, as serverapi.HostPanesConfig.Seen does. Nil reports
	// nothing.
	ReportSeen serverapi.SeenReporter
	// LiveSeen reports a verified live read to the controller.
	LiveSeen serverapi.LiveSeenReporter
	// ReportRead receives the pane and the read time of each read, as serverapi.HostPanesConfig.Read does. Nil reports
	// nothing.
	ReportRead serverapi.ReadReporter
	// Now is the clock that stamps each state change. Nil takes time.Now.
	Now func() time.Time
	// Logger receives what the host does beyond its events. Nil discards it.
	Logger *slog.Logger
}

// Host serves one machine's panes. It implements node.HostPanes. Run runs it, and Watch hands its events to a caller.
type Host struct {
	cfg     Config
	logger  *slog.Logger
	applier *daemon.Applier
	// tmux is the client of DefaultServer, which Handler serves.
	tmux *tmuxctl.Client
	// mu serializes each apply, each listing and each watcher's join, so that a watcher's first listing falls between
	// two events. It guards servers and watchers too.
	mu sync.Mutex
	// servers holds each tmux server that a listing covers, keyed by its column: DefaultServer, and each server an
	// update named.
	servers map[string]tmuxctl.Server
	// summarizers holds the summarizer of each tmux server that a summary ran on, keyed by its column. It is guarded by
	// mu, but waitSummaries reads it once Run has made its last apply.
	summarizers map[string]*serverSummarizer
	// held holds each done transition that waits for its Stop summary, keyed by its pane. It is guarded by mu.
	held map[heldKey]*heldDone
	// watchers holds each watcher that Watch has joined and not yet left.
	watchers map[*watcher]struct{}
}

var (
	_ node.HostPanes  = (*Host)(nil)
	_ node.PaneOpener = (*Host)(nil)
)

// New returns a Host for cfg. It fails when cfg.DefaultServer names both a Name and a Socket.
func New(cfg Config) (*Host, error) {
	tmux, err := tmuxctl.New(cfg.DefaultServer)
	if err != nil {
		return nil, fmt.Errorf("panehost: default server: %w", err)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Viewer == nil {
		cfg.Viewer = autoseen.Viewing
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Host{
		cfg:         cfg,
		logger:      logger,
		applier:     daemon.NewApplier(cfg.Home, cfg.Now, logger),
		tmux:        tmux,
		servers:     map[string]tmuxctl.Server{cfg.DefaultServer.Column(): cfg.DefaultServer},
		summarizers: map[string]*serverSummarizer{},
		held:        map[heldKey]*heldDone{},
		watchers:    map[*watcher]struct{}{},
	}, nil
}

// Run runs the host until ctx ends. It runs the registry's pane watch, applies each update to tmux, publishes its event
// and runs its observers, and sends a fresh full listing to every watcher on each tick. It returns nil when ctx's end
// is what ends it, and otherwise the error that ended the registry watch. Run is called once. As it ends, it publishes
// each held done and returns only once every summary run has finished, and the runs end with it.
func (h *Host) Run(ctx context.Context) error {
	runCtx, cancelRuns := context.WithCancel(ctx)
	defer h.waitSummaries()
	defer h.publishAllHeld(context.WithoutCancel(ctx))
	defer cancelRuns()
	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	updates := make(chan daemon.PaneUpdate)
	registry := make(chan error, 1)
	watch := panewatch.Run
	if h.cfg.Watch != nil {
		watch = h.cfg.Watch
	}
	go func() { registry <- watch(watchCtx, h.watchConfig(updates)) }()
	ticks := h.cfg.Ticks
	if ticks == nil {
		ticker := time.NewTicker(listingInterval)
		defer ticker.Stop()
		ticks = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			stopWatch()
			return endOf(ctx, <-registry)
		case err := <-registry:
			return endOf(ctx, err)
		case update := <-updates:
			h.applyAndPublish(runCtx, update)
		case <-ticks:
			h.broadcastListing(ctx)
		}
	}
}

// Handler serves vada.v1.Panes over the panes of DefaultServer, with Host set to Name.
func (h *Host) Handler() http.Handler {
	_, handler := serverapi.HostPanesHandler(serverapi.HostPanesConfig{
		Tmux:     h.tmux,
		Host:     h.cfg.Name,
		Now:      h.cfg.Now,
		Sends:    h.cfg.Sends,
		Seen:     h.cfg.ReportSeen,
		LiveSeen: h.cfg.LiveSeen,
		Read:     h.cfg.ReportRead,
	})
	return handler
}

// Open carries out the picker action req names on DefaultServer, through open.ExecuteAction, and answers with the session
// and pane it reached, and with Acted set once the action ran. A pane the action named is its pane; otherwise it is the
// active pane of the session the action reached. When req names no action, Open runs nothing and looks up the active
// pane of req's session alone. A DefaultServer with no server running wraps node.ErrNoServer, and opens nothing.
func (h *Host) Open(ctx context.Context, req *fleetv1.OpenPane) (*fleetv1.OpenAnswer, error) {
	if _, err := h.tmux.ListPanes(ctx); err != nil {
		if noServer(err) {
			return &fleetv1.OpenAnswer{}, fmt.Errorf("%w: %w", node.ErrNoServer, err)
		}
		return &fleetv1.OpenAnswer{}, fmt.Errorf("panehost: list panes: %w", err)
	}
	answer := &fleetv1.OpenAnswer{Session: req.GetSession(), Acted: true}
	if action := req.GetAction(); action != nil {
		cfg := open.Config{Tmux: h.tmux, Claude: h.cfg.Claude, Home: h.cfg.Home}
		target, err := open.ExecuteAction(ctx, cfg, open.Action{
			Kind:    node.ActionKindOf(action.GetKind()),
			Pane:    action.GetPane(),
			Dir:     action.GetDir(),
			Prompt:  action.GetPrompt(),
			Session: action.GetSession(),
		})
		if err != nil {
			return &fleetv1.OpenAnswer{}, fmt.Errorf("panehost: picker action: %w", err)
		}
		answer.Session, answer.Pane = target.Session, target.Pane
	}
	if answer.Pane == "" {
		if answer.Session == "" {
			return &fleetv1.OpenAnswer{}, errors.New("panehost: picker open names no action and no session")
		}
		pane, err := h.activePane(ctx, answer.Session)
		if err != nil {
			return answer, err
		}
		answer.Pane = pane
	}
	return answer, nil
}

// activePane returns the active pane of session on DefaultServer. A session with no active pane is an error.
func (h *Host) activePane(ctx context.Context, session string) (string, error) {
	out, err := h.tmux.Run(ctx, "display-message", "-p", "-t", "="+session+":", "#{pane_id}")
	if err != nil {
		return "", fmt.Errorf("panehost: session %q pane: %w", session, err)
	}
	pane := strings.TrimSpace(out)
	if pane == "" {
		return "", fmt.Errorf("panehost: session %q has no active pane", session)
	}
	return pane, nil
}

// noServer reports whether err is tmux's report that no server is running, or that it cannot connect to one.
func noServer(err error) bool {
	return strings.Contains(err.Error(), "no server running") || strings.Contains(err.Error(), "error connecting to")
}

// endOf returns err, the error that the registry watch ended with, unless ctx's end caused it.
func endOf(ctx context.Context, err error) error {
	if errors.Is(err, ctx.Err()) {
		return nil
	}
	return err
}

// watchConfig returns the config of the registry watch, which sends its updates on updates.
func (h *Host) watchConfig(updates chan<- daemon.PaneUpdate) panewatch.Config {
	return panewatch.Config{
		Dir:     h.cfg.Dir,
		Home:    h.cfg.Home,
		Proc:    h.cfg.Proc,
		Updates: updates,
		Unreadable: func(path string, err error) {
			h.logger.Warn("unreadable session file", "path", path, "error", err)
		},
		Logger: h.logger,
	}
}

// applyAndPublish applies update to tmux, and queues its event for every watcher: the pane's snapshot, and its
// transition when the update changed the state. A done transition runs its auto-seen check first, so the transition
// carries the reading, and then it is held until its Stop summary settles, unless it is a StopFailure, whose notice
// names its API error and publishes at once. Any other change runs the observers of that
// change after its event. While a done of the pane is held, an update that changes nothing publishes nothing: the held
// done publishes the pane's snapshot when its summary settles. An update that changes the state releases the held done
// ahead of its own event. It holds mu throughout, so the events fall in order with the listings. The apply runs to its
// end even when ctx is done, as the daemon's applyUpdates does, so a shutdown leaves no pane half-written.
func (h *Host) applyAndPublish(ctx context.Context, update daemon.PaneUpdate) {
	h.mu.Lock()
	defer h.mu.Unlock()
	applyCtx := context.WithoutCancel(ctx)
	server := h.serverOf(update.Tmux)
	h.servers[server.Column()] = server
	applied, err := h.applier.Apply(applyCtx, update)
	if err != nil {
		h.logger.ErrorContext(applyCtx, "apply pane update", "pane", update.PaneID, "error", err)
		return
	}
	session, window, err := paneLocation(applyCtx, server, update.PaneID)
	if err != nil {
		h.logger.ErrorContext(applyCtx, "read pane location", "pane", update.PaneID, "error", err)
	}
	pane := node.PaneSnapshot{
		Server:  server.Column(),
		Pane:    update.PaneID,
		ID:      h.ensureID(applyCtx, server, update.PaneID, applied.ID),
		Session: session,
		Window:  window,
		Fields:  applied.Fields,
	}
	event := node.PaneEvent{Pane: &pane}
	if applied.Changed {
		event.Transition = transitionOf(applied.Transition)
		if applied.Transition.To == protocol.StateDone {
			viewed, viewErr := h.autoSeen(applyCtx, server, applied.Transition)
			event.Transition.Viewed = viewed
			if viewErr != nil {
				h.logger.ErrorContext(applyCtx, "auto-seen check", "pane", update.PaneID, "error", viewErr)
				event.Transition.ViewError = viewErr.Error()
			}
		}
	}
	key := heldKey{server: server.Column(), pane: update.PaneID}
	if held, ok := h.held[key]; ok {
		if !applied.Changed {
			return
		}
		h.releaseHeld(key, held)
	}
	if applied.Changed && applied.Transition.To == protocol.StateDone {
		if applied.Transition.Failed {
			// A StopFailure's notice names its API error, not the summary, so it is not held. Its Stop summary still runs.
			h.summarize(ctx, server, applied.Transition)
			h.publish(event)
			return
		}
		h.holdDone(ctx, server, applied.Transition, event)
		return
	}
	h.publish(event)
	if applied.Changed {
		h.observe(ctx, server, applied.Transition)
	}
}

// serverOf returns the tmux server an update's pane is on, as vadad resolves it: the server the host is configured with,
// or else the server that the update's $TMUX names. A configured server is the one the host's listing covers, so the
// update's snapshot and the listing name a pane's server alike.
func (h *Host) serverOf(tmuxEnv string) tmuxctl.Server {
	if h.cfg.DefaultServer != (tmuxctl.Server{}) {
		return h.cfg.DefaultServer
	}
	return daemon.ServerOf(tmuxEnv)
}

// paneLocation returns the tmux session name and window index of pane on server, read in one tmux invocation.
func paneLocation(ctx context.Context, server tmuxctl.Server, pane string) (string, int, error) {
	client, err := tmuxctl.New(server)
	if err != nil {
		return "", 0, fmt.Errorf("resolve tmux server: %w", err)
	}
	values, err := client.PaneValues(ctx, pane, "session_name", "window_index")
	if err != nil {
		return "", 0, fmt.Errorf("read pane %s location: %w", pane, err)
	}
	window, err := strconv.Atoi(values[1])
	if err != nil {
		return "", 0, fmt.Errorf("window index %q: %w", values[1], err)
	}
	return values[0], window, nil
}

// autoSeen runs the auto-seen check of transition, a done transition, on the tmux server its pane runs on. It reads
// whether a client of that server shows the pane with recent input, as the viewer reports it. When one does, it writes
// the pane's seen mark as the time now, and then calls Seen with the pane and that time. It returns the reading, and
// the error that ended the check, if any. The caller holds mu.
func (h *Host) autoSeen(ctx context.Context, server tmuxctl.Server, transition daemon.Transition) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, viewTimeout)
	defer cancel()
	client, err := tmuxctl.New(server)
	if err != nil {
		return false, fmt.Errorf("resolve tmux server: %w", err)
	}
	now := h.cfg.Now()
	viewed, err := h.cfg.Viewer(ctx, client, transition.PaneID, now)
	if err != nil {
		return false, fmt.Errorf("pane clients: %w", err)
	}
	if !viewed {
		return false, nil
	}
	seen := now.Unix()
	mark := strconv.FormatInt(seen, 10)
	if err = client.SetPaneOption(ctx, transition.PaneID, protocol.OptionSeen, mark); err != nil {
		return true, fmt.Errorf("set seen: %w", err)
	}
	if h.cfg.Seen != nil {
		h.cfg.Seen(transition.PaneID, seen)
	}
	return true, nil
}

// ensureID returns id, the @vada_id of pane on server, or else a minted id set on the pane. A minted id that cannot
// be set is logged and reported as "", since a snapshot carries an id only when tmux holds it.
func (h *Host) ensureID(ctx context.Context, server tmuxctl.Server, pane, id string) string {
	if id != "" {
		return id
	}
	minted, err := daemon.MintID()
	if err == nil {
		err = daemon.SetPaneID(ctx, server, pane, minted)
	}
	if err != nil {
		h.logger.ErrorContext(ctx, "mint pane id", "server", server.Column(), "pane", pane, "error", err)
		return ""
	}
	return minted
}

// transitionOf returns the wire form of change, the state change that an applied update made.
func transitionOf(change daemon.Transition) *node.PaneTransition {
	return &node.PaneTransition{
		From:        change.From,
		To:          change.To,
		Cwd:         change.Cwd,
		BaseURL:     change.BaseURL,
		Transcript:  change.Transcript,
		LastMessage: change.LastMessage,
		Failed:      change.Failed,
		APIError:    change.APIError,
	}
}
