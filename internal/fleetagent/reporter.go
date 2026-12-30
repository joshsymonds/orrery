package fleetagent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/vada/internal/delivery/workspace"
	"github.com/joshsymonds/vada/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/hoststatus"
	"github.com/joshsymonds/vada/internal/node"
	"github.com/joshsymonds/vada/internal/protocol"
)

// panesBase is the URL that the agent's Panes client names. The client calls its handler in this process, so the URL
// reaches no host.
const panesBase = "http://panes"

// Report reports the host's state to the controller until ctx ends, or until the host's pane watch ends with an error.
// Each fleetctl.HeartbeatInterval on cfg.Clock it sends a heartbeat: the host's full pane listing, its folders and
// roots, its build and the protocol version. A heartbeat that cannot be built is logged and not sent.
// While filesystem discovery is pending, later ticks send health alone.
// Then, whether or not the heartbeat was sent, it sends a Health: the host's clock, the stats of cfg.HostStatus, its
// readings from cfg.Readings, and its build and the protocol version. Each pane change that cfg.Panes.Watch delivers is
// sent as a PaneReport, with the transition the change made when it moved the pane's state. A report that fails is
// logged and nothing is retried: the next heartbeat carries the host's state again, and the next tick sends the next
// Health. A report has no deadline of its own. On a remote host, one made while the controller cannot be dialed waits
// in the node's forwarder until the controller is back (hostrelay.Forward), and the heartbeats and pane reports behind
// it, which are sent one at a time, wait their turn and arrive in order.
func Report(ctx context.Context, cfg Config) error {
	rep := newReporter(cfg)
	watchCtx, stop := context.WithCancel(ctx)
	defer stop()
	watched := make(chan error, 1)
	go func() {
		watched <- cfg.Panes.Watch(watchCtx, func(event node.PaneEvent) error {
			return rep.watchEvent(ctx, event)
		})
	}()
	// Keep a single scan in flight. A stalled mount must neither serialize
	// pane changes nor cause an incomplete map to replace the last heartbeat.
	ready := make(chan struct{}, 1)
	scanning := false
	tick := cfg.Clock.After(fleetctl.HeartbeatInterval)
	for {
		select {
		case err := <-watched:
			return watchEnded(ctx, err)
		case <-ctx.Done():
			return watchEnded(ctx, <-watched)
		case <-tick:
			tick = cfg.Clock.After(fleetctl.HeartbeatInterval)
			if scanning {
				rep.health(ctx)
				continue
			}
			scanning = true
			go func() {
				rep.heartbeat(watchCtx, rep.discoverCheckouts())
				ready <- struct{}{}
			}()
		case <-ready:
			scanning = false
			rep.health(ctx)
		}
	}
}

// watchEnded returns the error that ended the pane watch, or nil when ctx ended it, since the watch ends with ctx.
func watchEnded(ctx context.Context, err error) error {
	if ctx.Err() != nil && (err == nil || errors.Is(err, ctx.Err())) {
		return nil
	}
	if err == nil {
		err = errors.New("the pane watch ended")
	}
	return fmt.Errorf("fleetagent: pane watch: %w", err)
}

// reporter sends the host's reports. Its mutex serializes the heartbeats and the pane reports, so a heartbeat whose
// listing was read before a pane change is never sent after that change's report.
type reporter struct {
	cfg Config
	// panes is the client of the host's Panes handler, which is called in this process.
	panes    vadav1connect.PanesClient
	mu       sync.Mutex
	revision uint64
	// snapshots holds the latest snapshot of each pane the watch delivered, by its Vada ID. The watch's listing carries
	// the tmux server and transcript of each pane, which the heartbeat adds to the pane's Panes.List answer.
	snapshots   map[string]node.PaneSnapshot
	hints       checkoutHints
	dirsUnsaved bool
}

// newReporter returns the reporter of cfg. A nil cfg.Logger discards what the reporter logs.
func newReporter(cfg Config) *reporter {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	client := &http.Client{Transport: handlerTransport{handler: cfg.Panes.Handler()}}
	return &reporter{
		cfg:       cfg,
		panes:     vadav1connect.NewPanesClient(client, panesBase),
		snapshots: make(map[string]node.PaneSnapshot),
		hints:     loadSessionDirs(cfg),
	}
}

// handlerTransport is the http.RoundTripper of the reporter's Panes client. It answers each request by calling the
// handler in this process, so the host's Panes.List is answered as the agent serves it.
type handlerTransport struct {
	handler http.Handler
}

// RoundTrip calls the handler with req, and returns the response it wrote.
func (t handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	t.handler.ServeHTTP(rec, req)
	if req.Body != nil {
		if err := req.Body.Close(); err != nil {
			return nil, fmt.Errorf("fleetagent: close the request body: %w", err)
		}
	}
	return rec.Result(), nil
}

// watchEvent applies one event of the pane watch: a full listing replaces the snapshots, and a pane event is kept and
// sent as a PaneReport. It returns nil, so that a report that fails is logged and the watch goes on.
func (r *reporter) watchEvent(ctx context.Context, event node.PaneEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case event.Full:
		previous := r.snapshots
		r.snapshots = make(map[string]node.PaneSnapshot, len(event.Listing))
		for _, snap := range event.Listing {
			r.remember(snap)
		}
		// The watch periodically repeats the entire listing. A scan can
		// take longer than that period even with no changes to the panes.
		if !maps.Equal(previous, r.snapshots) {
			r.revision++
		}
	case event.Pane != nil:
		r.revision++
		r.remember(*event.Pane)
		r.paneReport(ctx, *event.Pane, event.Transition)
	}
	return nil
}

// remember keeps snap as the latest snapshot of its pane. A snapshot with no Vada ID has no key, so it is not kept.
func (r *reporter) remember(snap node.PaneSnapshot) {
	if snap.ID == "" {
		return
	}
	r.snapshots[snap.ID] = snap
}

// paneReport sends the pane snap after a change, with transition when the change moved the pane's state.
func (r *reporter) paneReport(ctx context.Context, snap node.PaneSnapshot, transition *node.PaneTransition) {
	pane, err := r.paneOf(snap)
	if err != nil {
		r.cfg.Logger.WarnContext(ctx, "fleetagent: pane report not sent", "pane", snap.Pane, "error", err)
		return
	}
	report := &fleetv1.PaneReport{Pane: hostPane(pane, snap)}
	if transition != nil {
		report.Transition = transitionOf(transition)
	}
	r.send(ctx, "pane", &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Pane{Pane: report}})
}

// heartbeat builds the host's heartbeat and sends it. A heartbeat that cannot be built is logged and not sent, and the
// next tick builds it again.
func (r *reporter) heartbeat(ctx context.Context, scan checkoutScan) {
	// Discovery and durable writes can stall. Only serialize the snapshots
	// and final send with the watch. Rebuild if a pane event overtook us.
	for ctx.Err() == nil {
		r.mu.Lock()
		revision := r.revision
		r.mu.Unlock()
		hb, err := r.buildHeartbeat(ctx, scan)
		if err != nil {
			r.cfg.Logger.WarnContext(ctx, "fleetagent: heartbeat not built", "error", err)
			return
		}
		if ctx.Err() != nil || !r.rememberRoots(hb) {
			return
		}
		r.mu.Lock()
		if revision != r.revision {
			r.mu.Unlock()
			continue
		}
		resp := r.send(ctx, "heartbeat", &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Heartbeat{Heartbeat: hb}})
		r.mu.Unlock()
		if resp != nil {
			r.rememberSessionDirs(resp.SessionDirs, hb.Checkouts)
		}
		return
	}
}

// health builds the host's health message and sends it. It takes no lock: the status command and the readings do not
// read the pane snapshots the lock guards, and the status command may run for a while.
func (r *reporter) health(ctx context.Context) {
	now := timestamppb.New(r.cfg.Now())
	stats, statsUnread := r.hostStats(ctx)
	readings, readingsUnread := r.hostReadings(ctx)
	r.send(ctx, "health", &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Health{Health: &fleetv1.Health{
		Time:           now,
		Stats:          stats,
		StatsUnread:    statsUnread,
		Readings:       readings,
		ReadingsUnread: readingsUnread,
		Build:          r.cfg.Build,
		Protocol:       fleetctl.ProtocolVersion,
	}}})
}

// hostStats returns the stats of the host's status command. When no command is configured, or when it fails, it returns
// no stats and the reason.
func (r *reporter) hostStats(ctx context.Context) ([]*vadav1.HostStat, string) {
	if r.cfg.HostStatus == nil {
		return nil, "no host status command is configured"
	}
	stats, err := r.cfg.HostStatus(ctx)
	if err != nil {
		return nil, err.Error()
	}
	out := make([]*vadav1.HostStat, 0, len(stats))
	for _, stat := range stats {
		out = append(out, hostStat(stat))
	}
	return out, ""
}

// hostStat returns the HostStat of stat, with the percent copied so that the message does not share the stat's storage.
func hostStat(stat hoststatus.Stat) *vadav1.HostStat {
	hs := &vadav1.HostStat{Label: stat.Label, Value: stat.Value, Level: stat.Level}
	if stat.Percent != nil {
		percent := *stat.Percent
		hs.Percent = &percent
	}
	return hs
}

// hostReadings returns the host's readings. When no readings are configured, or when they fail, it returns none and the
// reason.
func (r *reporter) hostReadings(ctx context.Context) (*fleetv1.HostReadings, string) {
	if r.cfg.Readings == nil {
		return nil, "no readings are configured"
	}
	load, err := r.cfg.Readings(ctx)
	if err != nil {
		return nil, err.Error()
	}
	return &fleetv1.HostReadings{LoadPercent: load.LoadPercent, MemoryPercent: load.MemoryPercent}, ""
}

type checkoutScan struct {
	folders   []string
	checkouts map[string]string
	// Pane paths already followed in this scan, including negative lookups.
	paneDirs map[string]bool
}

// The single heartbeat worker owns the directory hints.
func (r *reporter) discoverCheckouts() checkoutScan {
	list := r.cfg.Folders
	if list == nil {
		list = node.FoldersUnder
	}
	folders := list(r.cfg.Roots)
	checkouts := map[string]string{}
	for _, dir := range slices.Concat(r.cfg.Roots, folders) {
		if root := r.projectRoot(dir); root != "" {
			checkouts[dir] = root
		}
	}
	node.VisitFolders(
		r.cfg.Roots,
		slices.Concat(r.hints.Dirs, r.hints.Independent, r.hints.PaneRoots),
		func(dir, resolved, boundary string) {
			checkout := r.indexCheckout(checkouts, resolved, boundary)
			if dir != resolved && checkout != "" {
				checkouts[dir] = checkout
			}
		},
	)
	r.preserveMissing(checkouts)
	return checkoutScan{folders: folders, checkouts: checkouts, paneDirs: make(map[string]bool)}
}

// buildHeartbeat returns the host's heartbeat: its panes, its folders and roots, its build and the protocol version. It
// fails when the host's panes cannot be listed.
func (r *reporter) buildHeartbeat(ctx context.Context, scan checkoutScan) (*fleetv1.Heartbeat, error) {
	listed, err := r.listPanes(ctx)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	panes := r.hostPanes(ctx, listed)
	r.mu.Unlock()
	checkouts := scan.checkouts
	for _, pane := range panes {
		dir := pane.GetPane().GetCwd()
		if !scan.paneDirs[dir] {
			r.indexCheckout(checkouts, dir, "")
			scan.paneDirs[dir] = true
		}
	}
	identities := map[string]string{}
	for dir := range checkouts {
		if id := workspace.CheckoutID(dir); id != "" {
			identities[dir] = id
		}
	}
	return &fleetv1.Heartbeat{
		CheckoutIds: identities,
		Checkouts:   checkouts,
		Panes:       panes,
		Folders:     scan.folders,
		Roots:       r.cfg.Roots,
		Build:       r.cfg.Build,
		Protocol:    fleetctl.ProtocolVersion,
	}, nil
}

// Look only along the path to the nearest checkout. Never scan a node's tree
// or probe a parent above the root admitting a controller-supplied directory.
func (r *reporter) indexCheckout(checkouts map[string]string, dir, boundary string) string {
	path, root := nearestCheckout(dir, boundary, func(at string) string {
		if root := checkouts[at]; root != "" {
			return root
		}
		return r.projectRoot(at)
	})
	if root != "" {
		checkouts[path] = root
	}
	return root
}

func nearestCheckout(dir, boundary string, lookup func(string) string) (string, string) {
	for filepath.IsAbs(dir) {
		if root := lookup(dir); root != "" {
			return dir, root
		}
		if dir == boundary || filepath.Dir(dir) == dir {
			break
		}
		dir = filepath.Dir(dir)
	}
	return "", ""
}

// listPanes returns the panes that the host's Panes.List answers.
func (r *reporter) listPanes(ctx context.Context) ([]*vadav1.Pane, error) {
	resp, err := r.panes.List(ctx, connect.NewRequest(&vadav1.PanesListRequest{}))
	if err != nil {
		return nil, fmt.Errorf("fleetagent: list panes: %w", err)
	}
	return resp.Msg.GetPanes(), nil
}

// hostPanes returns the host's full pane listing: each pane that Panes.List answered, with its tmux server and transcript
// from the watch's snapshot of it, then each pane the watch knows that Panes.List did not answer, such as a pane of a
// tmux server other than the host's default. A pane whose snapshot the watch has not delivered yet has no server, which
// is the default, and no transcript.
func (r *reporter) hostPanes(ctx context.Context, listed []*vadav1.Pane) []*fleetv1.HostPane {
	panes := make([]*fleetv1.HostPane, 0, len(listed)+len(r.snapshots))
	answered := make(map[string]bool, len(listed))
	for _, pane := range listed {
		id := pane.GetVadaId()
		answered[id] = true
		snap, known := r.snapshots[id]
		if known {
			// The listing's cwd is the pane's current path. The store keeps the session's directory, which the snapshot holds.
			pane.Cwd = snap.Fields.Dir
		}
		panes = append(panes, &fleetv1.HostPane{
			Pane:       pane,
			Server:     snap.Server,
			Transcript: snap.Fields.Transcript,
		})
	}
	for _, id := range slices.Sorted(maps.Keys(r.snapshots)) {
		if answered[id] {
			continue
		}
		snap := r.snapshots[id]
		pane, err := r.paneOf(snap)
		if err != nil {
			r.cfg.Logger.WarnContext(ctx, "fleetagent: pane left out of the heartbeat", "pane", snap.Pane, "error", err)
			continue
		}
		panes = append(panes, hostPane(pane, snap))
	}
	return panes
}

// send sends req to the controller's Fleet service. A send that fails is logged, and kind names the report in the log.
func (r *reporter) send(ctx context.Context, kind string, req *fleetv1.ReportRequest) *fleetv1.ReportResponse {
	resp, err := r.cfg.Fleet.Report(ctx, connect.NewRequest(req))
	if err != nil {
		r.cfg.Logger.WarnContext(ctx, "fleetagent: report not sent", "kind", kind, "error", err)
		return nil
	}
	return resp.Msg
}

// paneOf returns the Vada Pane of snap, with the fields the controller stores for a pane: its tmux pane id, its Vada
// ID, its session and window, and the options Vada mirrors onto a pane. It fails when a stamp is not a unix second
// count.
func (r *reporter) paneOf(snap node.PaneSnapshot) (*vadav1.Pane, error) {
	changed, err := unixOf(snap.Fields.Changed)
	if err != nil {
		return nil, fmt.Errorf("changed of pane %s: %w", snap.Pane, err)
	}
	seen, err := unixOf(snap.Fields.Seen)
	if err != nil {
		return nil, fmt.Errorf("seen of pane %s: %w", snap.Pane, err)
	}
	window, err := windowOf(snap.Window)
	if err != nil {
		return nil, fmt.Errorf("window of pane %s: %w", snap.Pane, err)
	}
	return &vadav1.Pane{
		Id:                  snap.Pane,
		VadaId:              snap.ID,
		Host:                r.cfg.Host,
		Session:             snap.Session,
		Window:              window,
		Cwd:                 snap.Fields.Dir,
		State:               snap.Fields.State,
		Changed:             changed,
		Seen:                seen,
		Question:            snap.Fields.Question,
		Summary:             snap.Fields.Summary,
		Label:               snap.Fields.Label,
		Context:             snap.Fields.Context,
		Tool:                snap.Fields.Tool,
		ClaudeSession:       snap.Fields.ClaudeSession,
		ConversationSummary: snap.Fields.ConversationSummary,
	}, nil
}

// hostPane returns the HostPane of pane, which snap describes, with the tmux server and transcript that snap carries.
func hostPane(pane *vadav1.Pane, snap node.PaneSnapshot) *fleetv1.HostPane {
	return &fleetv1.HostPane{Pane: pane, Server: snap.Server, Transcript: snap.Fields.Transcript}
}

// unixOf returns the unix seconds of a stamp as the store keeps it: "" is zero, and any other stamp is a decimal count.
func unixOf(stamp string) (int64, error) {
	if stamp == "" {
		return 0, nil
	}
	unix, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse stamp %q: %w", stamp, err)
	}
	return unix, nil
}

// windowOf returns the window index of a pane as the Pane message carries it, which is an int32. It fails when the index
// does not fit in one.
func windowOf(window int) (int32, error) {
	if window < math.MinInt32 || window > math.MaxInt32 {
		return 0, fmt.Errorf("window %d does not fit in an int32", window)
	}
	return int32(window), nil
}

// transitionOf returns the fleet PaneTransition of one transition the pane watch delivered.
func transitionOf(change *node.PaneTransition) *fleetv1.PaneTransition {
	return &fleetv1.PaneTransition{
		FromState:   paneStateOf(change.From),
		ToState:     paneStateOf(change.To),
		Cwd:         change.Cwd,
		BaseUrl:     change.BaseURL,
		Transcript:  change.Transcript,
		LastMessage: change.LastMessage,
		Failed:      change.Failed,
		ApiError:    change.APIError,
		Viewed:      change.Viewed,
		ViewError:   change.ViewError,
	}
}

// paneStateOf returns the PaneState of state, or PANE_STATE_UNSPECIFIED when state is none of the three pane states.
func paneStateOf(state protocol.State) fleetv1.PaneState {
	switch state {
	case protocol.StateWorking:
		return fleetv1.PaneState_PANE_STATE_WORKING
	case protocol.StateWaiting:
		return fleetv1.PaneState_PANE_STATE_WAITING
	case protocol.StateDone:
		return fleetv1.PaneState_PANE_STATE_DONE
	default:
		return fleetv1.PaneState_PANE_STATE_UNSPECIFIED
	}
}

func (r *reporter) projectRoot(dir string) string {
	if r.cfg.ProjectRoot != nil {
		return r.cfg.ProjectRoot(dir)
	}
	return workspace.ProjectRoot(dir)
}
