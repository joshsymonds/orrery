package fleetctl

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Report records one report of host, the host the relay named, and answers it. A heartbeat is stored as the host's latest, heard
// at the controller's clock, and its listing syncs the host's pane rows. A pane report replaces that pane in the host's stored
// heartbeat, renews its heard time, stores its row, and goes to Config.Transitions when it carries a transition. A health
// is stored as the host's newest health message, received at the controller's clock, and renews its heard time as a
// heartbeat does, but it leaves the stored heartbeat and the pane rows as they are; a health with no time is refused,
// since its host time would be unknown. The Result of one Work is stored as the settlement of that item of the host's
// inbox before Report returns, and it goes to the caller that waits on the item, when one does; otherwise it is passed to
// Config.Owned for an owned item. A delta of an open watch is buffered for the caller that watches it, and Report returns
// at once; a delta that names no open watch is refused with ErrNoWatch. An Output is one push of the stdout of a follow, and
// its answer is what push gives: the need of a push at a gap, or a hold when no feed takes the follow. Any other report is
// answered with an empty ReportResponse.
func (k *Keeper) Report(ctx context.Context, host string, req *fleetv1.ReportRequest) (*fleetv1.ReportResponse, error) {
	if out, ok := req.GetBody().(*fleetv1.ReportRequest_Output); ok {
		return k.push(host, out.Output), nil
	}
	if err := k.record(ctx, host, req); err != nil {
		return nil, err
	}
	return &fleetv1.ReportResponse{}, nil
}

// record stores one report of host other than an Output, as Report describes it.
func (k *Keeper) record(ctx context.Context, host string, req *fleetv1.ReportRequest) error {
	switch body := req.GetBody().(type) {
	case *fleetv1.ReportRequest_Heartbeat:
		return k.heartbeat(ctx, host, body.Heartbeat)
	case *fleetv1.ReportRequest_Pane:
		return k.paneReport(ctx, host, body.Pane)
	case *fleetv1.ReportRequest_Result:
		return k.settle(ctx, host, body.Result)
	case *fleetv1.ReportRequest_PaneDelta:
		return k.paneDelta(host, body.PaneDelta)
	case *fleetv1.ReportRequest_Health:
		return k.health(ctx, host, body.Health)
	default:
		return fmt.Errorf("report of %s: the report carries no body", host)
	}
}

// health stores h as host's newest health message, received now, and renews host's reach as a heartbeat does. It leaves
// host's stored heartbeat and pane rows alone. A health with no time is refused, naming host.
func (k *Keeper) health(ctx context.Context, host string, health *fleetv1.Health) error {
	if health.GetTime() == nil {
		return fmt.Errorf("report of %s: the health has no time", host)
	}
	now := k.cfg.Now()
	data, err := proto.Marshal(health)
	if err != nil {
		return fmt.Errorf("marshal the health of %s: %w", host, err)
	}
	if err = k.cfg.Store.SaveHostHealth(ctx, host, health.GetTime().AsTime(), now, data); err != nil {
		return fmt.Errorf("store the health of %s: %w", host, err)
	}
	k.noteHeard(host, now)
	return nil
}

// paneDelta buffers one delta of an open watch of host for the caller that watches it, and returns at once. The caller passes
// the buffered deltas on in the order they were reported, at its own pace, so the host's report never waits on the caller. A
// delta that names no open watch of host is refused with ErrNoWatch, and so is one whose watch has ended.
func (k *Keeper) paneDelta(host string, delta *fleetv1.PaneDelta) error {
	id, ok := workID(delta.GetWatch())
	if !ok {
		return fmt.Errorf("report of %s: watch %q: %w", host, delta.GetWatch(), ErrNoWatch)
	}
	if !k.bufferDelta(host, id, delta) {
		return fmt.Errorf("report of %s: watch %d: %w", host, id, ErrNoWatch)
	}
	return nil
}

// heartbeat stores hb as host's last heartbeat, heard now, and syncs the pane rows of its listing.
func (k *Keeper) heartbeat(ctx context.Context, host string, hb *fleetv1.Heartbeat) error {
	now := k.cfg.Now()
	data, err := proto.Marshal(hb)
	if err != nil {
		return fmt.Errorf("marshal the heartbeat of %s: %w", host, err)
	}
	k.reports.Lock()
	defer k.reports.Unlock()
	if err = k.cfg.Store.SaveHostReport(ctx, host, now, data); err != nil {
		return fmt.Errorf("store the heartbeat of %s: %w", host, err)
	}
	k.noteHeard(host, now)
	if k.noteProtocol(host, hb.GetProtocol()) {
		k.callReady(host)
	}
	return k.syncListing(ctx, host, hb.GetPanes(), now)
}

// paneReport records one pane of host after a change. The pane is stored in the host's heartbeat and as its pane row.
// Its transition, when it has one, goes to Config.Transitions whether or not the row was stored, since a node does not
// retry a failed report and the transition would otherwise be lost; the next heartbeat rewrites the row. A store error
// is returned after that. A pane with no orrery id is refused, since its row would have no key.
func (k *Keeper) paneReport(ctx context.Context, host string, report *fleetv1.PaneReport) error {
	snapshot := snapshotOf(report.GetPane())
	if snapshot.ID == "" {
		return fmt.Errorf("report of %s: pane %s has no orrery id", host, snapshot.Pane)
	}
	storeErr := k.storePane(ctx, host, report.GetPane(), snapshot, k.cfg.Now())
	if transition := report.GetTransition(); transition != nil && k.cfg.Transitions != nil {
		k.cfg.Transitions(host, node.PaneEvent{Pane: &snapshot, Transition: transitionOf(transition)})
	}
	return storeErr
}

// storePane stores pane, of host, in the host's stored heartbeat, heard now, and then as the pane's row. In the listing
// the pane replaces the entries it supersedes (see replacePane), or is added when it supersedes none. A host that has never
// reported starts a heartbeat whose listing is the pane alone. Such a listing carries no protocol that a heartbeat of the
// host reported, so it holds the protocol at ProtocolVersion: a pane report never makes a host behind, and the host's first
// heartbeat sets its real protocol.
func (k *Keeper) storePane(
	ctx context.Context, host string, pane *fleetv1.HostPane, snapshot node.PaneSnapshot, now time.Time,
) error {
	k.reports.Lock()
	defer k.reports.Unlock()
	hb, heard, err := k.storedHeartbeat(ctx, host)
	if err != nil {
		return err
	}
	if heard.IsZero() {
		hb.Protocol = ProtocolVersion
	}
	hb.Panes = replacePane(hb.Panes, snapshot.ID, pane)
	data, err := proto.Marshal(hb)
	if err != nil {
		return fmt.Errorf("marshal the heartbeat of %s: %w", host, err)
	}
	if err = k.cfg.Store.SaveHostReport(ctx, host, now, data); err != nil {
		return fmt.Errorf("store the heartbeat of %s: %w", host, err)
	}
	k.noteHeard(host, now)
	if k.noteProtocol(host, hb.GetProtocol()) {
		k.callReady(host)
	}
	if err = k.cfg.Store.SyncPane(ctx, snapshot.Server, paneOf(host, snapshot), now); err != nil {
		return fmt.Errorf("store pane %s of %s: %w", snapshot.Pane, host, err)
	}
	return nil
}

// storedHeartbeat returns the heartbeat host last reported and the time it was heard. It returns an empty heartbeat and
// the zero time when host has reported none.
func (k *Keeper) storedHeartbeat(ctx context.Context, host string) (*fleetv1.Heartbeat, time.Time, error) {
	stored, ok, err := k.cfg.Store.HostReport(ctx, host)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read the heartbeat of %s: %w", host, err)
	}
	hb := &fleetv1.Heartbeat{}
	var heard time.Time
	if ok {
		if err = proto.Unmarshal(stored.Heartbeat, hb); err != nil {
			return nil, time.Time{}, fmt.Errorf("decode the heartbeat of %s: %w", host, err)
		}
		heard = stored.Heard
	}
	return hb, heard, nil
}

// PaneSnapshot returns the newest snapshot of the pane of host whose tmux pane id is pane: its entry in host's stored
// heartbeat listing, which storePane keeps current as each report arrives, summaries the host wrote after a turn
// included. It reports false when the listing holds no such pane.
func (k *Keeper) PaneSnapshot(ctx context.Context, host, pane string) (node.PaneSnapshot, bool, error) {
	hb, _, err := k.storedHeartbeat(ctx, host)
	if err != nil {
		return node.PaneSnapshot{}, false, err
	}
	for _, entry := range hb.GetPanes() {
		if snapshot := snapshotOf(entry); snapshot.Pane == pane {
			return snapshot, true, nil
		}
	}
	return node.PaneSnapshot{}, false, nil
}

// storedBehind reports whether host is behind: its stored heartbeat reports a fleet protocol other than ProtocolVersion. It
// returns that protocol too. A host with no stored heartbeat is not behind. It returns the error that reading or decoding the
// heartbeat failed with. The read ignores ctx's cancellation: whether the host is behind is the host's state, and a caller
// whose ctx has ended still gets the answer its call or take asks for, as unavailable does.
func (k *Keeper) storedBehind(ctx context.Context, host string) (uint32, bool, error) {
	stored, ok, err := k.cfg.Store.HostReport(context.WithoutCancel(ctx), host)
	if err != nil {
		return 0, false, fmt.Errorf("read the heartbeat of %s: %w", host, err)
	}
	if !ok {
		return 0, false, nil
	}
	hb := &fleetv1.Heartbeat{}
	if err = proto.Unmarshal(stored.Heartbeat, hb); err != nil {
		return 0, false, fmt.Errorf("decode the heartbeat of %s: %w", host, err)
	}
	return hb.GetProtocol(), hb.GetProtocol() != ProtocolVersion, nil
}

// replacePane returns panes with pane in place of every entry it supersedes: each entry whose orrery id is id, and each
// entry with no orrery id whose tmux pane id is pane's. A heartbeat lists every pane of the host's tmux server, so it
// can list a pane before the node has minted the pane's orrery id, with no id and no server; the pane's first update
// mints the id, and its report then names that same pane. pane takes the place of the first entry it supersedes, and
// is added at the end when it supersedes none.
func replacePane(panes []*fleetv1.HostPane, id string, pane *fleetv1.HostPane) []*fleetv1.HostPane {
	out := make([]*fleetv1.HostPane, 0, len(panes)+1)
	placed := false
	for _, entry := range panes {
		entryID := entry.GetPane().GetOrreryId()
		if entryID != id && (entryID != "" || entry.GetPane().GetId() != pane.GetPane().GetId()) {
			out = append(out, entry)
			continue
		}
		if !placed {
			out = append(out, pane)
			placed = true
		}
	}
	if !placed {
		out = append(out, pane)
	}
	return out
}

// syncListing syncs the pane rows of host to listing. Each server the listing names is synced with its panes, and then
// each server stored under host that the listing does not name is synced empty, so the rows of the panes that are gone
// are removed. Rows of other hosts, and of other servers, are left alone. A pane with no orrery id is logged and left
// out. A failed sync does not stop the others, and the failures are returned together.
func (k *Keeper) syncListing(ctx context.Context, host string, listing []*fleetv1.HostPane, now time.Time) error {
	named := make(map[string]bool)
	panes := make(map[string][]store.Pane)
	for _, entry := range listing {
		snapshot := snapshotOf(entry)
		named[snapshot.Server] = true
		if snapshot.ID == "" {
			k.cfg.Logger.WarnContext(ctx, "fleetctl: pane has no id", "host", host, "server", snapshot.Server,
				"pane", snapshot.Pane)
			continue
		}
		panes[snapshot.Server] = append(panes[snapshot.Server], paneOf(host, snapshot))
	}
	errs := make([]error, 0, len(named))
	for _, server := range slices.Sorted(maps.Keys(named)) {
		errs = append(errs, k.syncServer(ctx, host, server, panes[server], now))
	}
	stored, err := k.cfg.Store.HostServers(ctx, host)
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("list the servers of %s: %w", host, err))...)
	}
	for _, server := range stored {
		if !named[server] {
			errs = append(errs, k.syncServer(ctx, host, server, nil, now))
		}
	}
	return errors.Join(errs...)
}

// syncServer syncs the rows of host on server to panes.
func (k *Keeper) syncServer(ctx context.Context, host, server string, panes []store.Pane, now time.Time) error {
	if err := k.cfg.Store.SyncServer(ctx, host, server, panes, now); err != nil {
		return fmt.Errorf("sync the panes of %s on %q: %w", host, server, err)
	}
	return nil
}

// snapshotOf returns the node.PaneSnapshot of one HostPane: its tmux server and pane id, its orrery id, its session and
// window, and the options the store mirrors, its working directory among them. A stamp of zero is the empty string, as an
// unset option is.
func snapshotOf(entry *fleetv1.HostPane) node.PaneSnapshot {
	pane := entry.GetPane()
	return node.PaneSnapshot{
		Server:  entry.GetServer(),
		Pane:    pane.GetId(),
		ID:      pane.GetOrreryId(),
		Session: pane.GetSession(),
		Window:  int(pane.GetWindow()),
		Fields: store.Fields{
			Dir:                 pane.GetCwd(),
			State:               pane.GetState(),
			Changed:             stampOf(pane.GetChanged()),
			Seen:                stampOf(pane.GetSeen()),
			Question:            pane.GetQuestion(),
			Summary:             pane.GetSummary(),
			Label:               pane.GetLabel(),
			Context:             pane.GetContext(),
			Tool:                pane.GetTool(),
			ClaudeSession:       pane.GetClaudeSession(),
			Transcript:          entry.GetTranscript(),
			ConversationSummary: pane.GetConversationSummary(),
		},
	}
}

// stampOf returns the unix seconds of a stamp as the store keeps it, which is "" for zero.
func stampOf(unix int64) string {
	if unix == 0 {
		return ""
	}
	return strconv.FormatInt(unix, 10)
}

// paneOf returns the store's Pane of snapshot under host.
func paneOf(host string, snapshot node.PaneSnapshot) store.Pane {
	return store.Pane{Host: host, ID: snapshot.ID, Pane: snapshot.Pane, Fields: snapshot.Fields}
}

// transitionOf returns the node.PaneTransition of one reported transition.
func transitionOf(change *fleetv1.PaneTransition) *node.PaneTransition {
	return &node.PaneTransition{
		From:        paneStateName(change.GetFromState()),
		To:          paneStateName(change.GetToState()),
		Cwd:         change.GetCwd(),
		BaseURL:     change.GetBaseUrl(),
		Transcript:  change.GetTranscript(),
		LastMessage: change.GetLastMessage(),
		Failed:      change.GetFailed(),
		APIError:    change.GetApiError(),
		Viewed:      change.GetViewed(),
		ViewError:   change.GetViewError(),
	}
}

// paneStateName returns the protocol.State of state, or "" when state is PANE_STATE_UNSPECIFIED or names none of the three
// pane states.
func paneStateName(state fleetv1.PaneState) protocol.State {
	switch state {
	case fleetv1.PaneState_PANE_STATE_WORKING:
		return protocol.StateWorking
	case fleetv1.PaneState_PANE_STATE_WAITING:
		return protocol.StateWaiting
	case fleetv1.PaneState_PANE_STATE_DONE:
		return protocol.StateDone
	default:
		return ""
	}
}
