package enginehost

import (
	"context"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The only network operation provided is observation. The exit was already
// sealed before subscription; pause after settlement but before disposal.
type reconcilePeer struct {
	fleettransport.Controller
	port     fleettransport.Completion
	key      fleettransport.Key
	report   fleettransport.Report
	pair     fleettransport.Committed
	sequence int64
	settled  chan error
	clean    chan struct{}
}

func (p *reconcilePeer) BindCompletion(port fleettransport.Completion) error {
	if port == nil {
		return fleet.ErrRulingsUnavailable
	}
	p.port = port
	return nil
}
func (p *reconcilePeer) Pending(context.Context) ([]fleettransport.Key, error) {
	return []fleettransport.Key{p.key}, nil
}
func (p *reconcilePeer) ReadReceipt(_ context.Context, k fleettransport.Key) (fleettransport.Report, error) {
	if k != p.key {
		return fleettransport.Report{}, fleet.ErrStaleRuling
	}
	return p.report, nil
}

func (p *reconcilePeer) Reconcile(
	ctx context.Context,
	k fleettransport.Key,
	_ fleettransport.Observer,
) (fleettransport.Report, error) {
	report, err := p.ReadReceipt(ctx, k)
	if err == nil && report.ResultID == "" {
		err = p.port.PublishFleet(ctx, report, p.pair, p.sequence)
	}
	p.settled <- err
	select {
	case <-ctx.Done():
		return report, ctx.Err()
	case <-p.clean:
	}
	report.Released, report.Residue, report.ResultID = true, false, p.pair.Result.RecordId
	report.Collection = &wire.CollectionAck{
		ReceiptSha256: strings.TrimPrefix(report.ResultID, "result-"),
		Disposition:   &wire.CollectionAck_CommittedResultId{CommittedResultId: report.ResultID},
	}
	report.Status = &wire.Status{Phase: wire.Phase_PHASE_CLEANED}
	report.Cleanup = &wire.CleanupReceipt{
		CleanupId:        "disposed",
		Completed:        p.pair.Result.Recorded,
		ScopeEmpty:       true,
		BusyReleased:     true,
		SpoolRemoved:     true,
		WorkspaceRemoved: true,
		Collection:       report.Collection,
	}
	return report, err
}

func terminalPeer(t *testing.T, h fleet.History, owner fleet.AttemptFence) *reconcilePeer {
	t.Helper()
	f := &wire.Fence{
		RequestId:       owner.RequestID,
		AttemptId:       owner.AttemptID,
		LeaseId:         owner.LeaseID,
		GrantId:         owner.GrantID,
		HolderId:        owner.HolderID,
		Machine:         owner.Machine,
		BoardId:         h.Records[0].RecordId,
		BoardGeneration: proto.Uint64(h.Records[0].GetBoard().Generation),
		RulingId:        h.Records[1].RecordId,
		ManifestSha256:  strings.Repeat("a", 64),
	}
	r := &wire.Receipt{
		Readings: &fv.FleetReadings{AttemptId: owner.AttemptID, Machine: owner.Machine},
		Result: &fv.FleetResult{
			AttemptId: owner.AttemptID,
			Machine:   owner.Machine,
			LeaseId:   owner.LeaseID,
			Outcome:   fv.FleetOutcome_FLEET_OUTCOME_INTERRUPTED,
		},
	}
	digest, err := fleettransport.ReceiptSHA256(f, r)
	if err != nil {
		t.Fatal(err)
	}
	at := timestamppb.New(commandTestTime())
	return &reconcilePeer{
		key:      fleettransport.Key{RequestID: owner.RequestID, AttemptID: owner.AttemptID},
		sequence: int64(len(h.Records)),
		settled:  make(chan error, 1),
		clean:    make(chan struct{}),
		report:   fleettransport.Report{Fence: f, Residue: true},
		pair: fleettransport.Committed{
			Fence:   f,
			Receipt: r,
			Result: &fv.FleetRecord{
				RequestId: owner.RequestID,
				Recorded:  at,
				RecordId:  "result-" + digest,
				Body:      &fv.FleetRecord_Result{Result: r.Result},
			},
			Readings: &fv.FleetRecord{
				RequestId: owner.RequestID,
				Recorded:  at,
				RecordId:  "readings-" + digest,
				Body:      &fv.FleetRecord_Readings{Readings: r.Readings},
			},
		},
	}
}

func recoveryBroker(t *testing.T, l *controllerLab) (*grants.Broker, *fleetRecovery) {
	t.Helper()
	ctx := t.Context()
	cfg := l.cfg.Broker
	cfg.Rulings = &grants.RulingConfig{
		Journal:   cfg.Store,
		Inventory: l.cfg.Inventory,
		Binder:    labBinder{},
		PreStart:  l.cfg.PreStart,
	}
	cfg.Now, cfg.AfterFunc = l.clk.Now, l.clk.AfterFunc
	b := grants.NewBroker(cfg)
	t.Cleanup(b.Close)
	port, err := FleetCompletionFactory()(ctx, FleetAdapters{FleetInstallation: FleetInstallation{Store: cfg.Store}}, b)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	r, ok := port.(*fleetRecovery)
	if !ok {
		t.Fatal("wrong recovery port")
	}
	t.Cleanup(r.CloseRecovery)
	return b, r
}

func recoveryOffer(t *testing.T, b *grants.Broker, req grants.Request) (fleet.BoardPage, func() fleet.AttemptFence) {
	t.Helper()
	ctx := t.Context()
	events := make(chan grants.Event, 2)
	done := make(chan error, 1)
	go func() { done <- b.Acquire(ctx, req, func(e grants.Event) error { events <- e; return nil }) }()
	select {
	case err := <-done:
		t.Fatal(err)
	case e := <-events:
		if e.Position < 1 {
			t.Fatal("not waiting")
		}
	}
	page, err := b.Snapshot(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	return page, func() fleet.AttemptFence {
		choice := (labTurn{BoardPage: page}).admit(t, req.Fleet.Binding.RequestID)
		if _, err := b.Apply(ctx, fleet.Batch{Snapshot: page.Snapshot, Actions: []fleet.Action{choice}}); err != nil {
			t.Fatal(err)
		}
		g := (<-events).Grant
		if err := g.Fleet.BeforeStart(ctx); err != nil {
			t.Fatal(err)
		}
		return g.Fleet.Use.Attempt
	}
}

func TestFleetR9_ReconcileAndReoffer(t *testing.T) {
	ctx := t.Context()
	l := newControllerLab(t)
	db, err := store.Open(ctx, l.path, storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	l.cfg.Broker.Store = db
	b, _ := recoveryBroker(t, l)
	req := labRequest("paper", "retry", 10)
	first, start := recoveryOffer(t, b, req)
	owner := start()
	peer := terminalPeer(t, l.state().Histories[0], owner)
	b.Close()
	b, r := recoveryBroker(t, l)
	if err = r.Restore(ctx, peer); err != nil {
		t.Fatal(err)
	}
	if err = <-peer.settled; err != nil {
		t.Fatal(err)
	}
	retry := FleetRetry{RequestID: owner.RequestID, GrantID: owner.GrantID}
	if _, err = r.Reoffer(ctx, retry); err == nil || l.state().Queue[0].State != store.FleetCleaning {
		t.Fatal("replayed before cleanup")
	}
	r.CloseRecovery()
	b.Close()
	peer.report.Released, peer.report.ResultID = true, peer.pair.Result.RecordId
	b, r = recoveryBroker(t, l)
	if err = r.Restore(ctx, peer); err != nil {
		t.Fatal(err)
	}
	if err = <-peer.settled; err != nil {
		t.Fatal(err)
	}
	close(peer.clean)
	r.watchers.Wait()
	l.clk.advance(time.Minute)
	wrong := retry
	wrong.GrantID = "unrelated"
	if _, err = r.Reoffer(ctx, wrong); err == nil {
		t.Fatal("old grant accepted")
	}
	prev, err := r.Reoffer(ctx, retry)
	if err != nil || !sameFence(prev, owner) {
		t.Fatal("no safe predecessor", err)
	}
	req.Fleet.Previous = &prev
	page, admit := recoveryOffer(t, b, req)
	waiting := page.Waiting[0]
	if waiting.PriorAttemptID != owner.AttemptID || waiting.Age != time.Minute ||
		!proto.Equal(waiting.Keys[0], first.Waiting[0].Keys[0]) ||
		len(l.state().Grants) != 0 ||
		l.starts.Load() != 1 {
		t.Fatal("unruled retry or lost age/keys")
	}
	if _, err = r.Reoffer(ctx, retry); err == nil {
		t.Fatal("offered twice")
	}
	next := admit()
	if next.GrantID == owner.GrantID || next.AttemptID == owner.AttemptID || l.starts.Load() != 2 ||
		len(l.state().Reoffers) != 1 {
		t.Fatal("not a fresh decision")
	}
	t.Log(
		"terminal before subscription; restart released-but-not-cleaned; no relaunch; safe-predecessor interruption only after disposal, original age and keys, one fresh Warden admission",
	)
}
