package grants

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// SignalSnapshot is one consistent, detached broker cut, not the truncated FleetBoard.First.
// Private: only scoped, redacted projections may cross the service boundary.
type SignalSnapshot struct {
	ID        string
	At        time.Time
	Status    Status
	Machines  []FleetBoardMachine
	Classes   []FleetBoardClass
	Waiting   []BoardWait
	Running   []BoardRun
	Settling  []Settling
	Requests  map[string]*fleetv1.FleetRequest
	Attempts  map[string]fleet.AttemptKey     // by grant
	Samples   map[string]*fleetv1.FleetSample // by machine
	Pending   []*fleetv1.FleetRecord          // wakes, holds, next looks and unresolved outcomes
	Providers []fleet.Provider
}

// SnapshotSource returns every row, never a best-effort concatenation of live reads.
type SnapshotSource interface {
	SignalSnapshot(context.Context) (SignalSnapshot, error)
}

// SignalSnapshot captures every broker-owned row under one lock. Encoding and all
// enrichment (store, holder, guidance) happen after the lock is released.
func (b *Broker) SignalSnapshot(ctx context.Context) (SignalSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return SignalSnapshot{}, fmt.Errorf("snapshot: %w", err)
	}
	b.mu.Lock()
	cut := b.signalCutLocked()
	b.mu.Unlock()
	data, err := json.Marshal(
		[]any{
			cut.Status,
			cut.Machines,
			cut.Classes,
			cut.Waiting,
			cut.Running,
			cut.Settling,
			cut.Requests,
			cut.Attempts,
			cut.Samples,
		},
	)
	if err != nil {
		return SignalSnapshot{}, fmt.Errorf("encode snapshot: %w", err)
	}
	cut.ID = fmt.Sprintf("%x", sha256.Sum256(data))
	return cut, nil
}

func (b *Broker) signalCutLocked() SignalSnapshot {
	cut := SignalSnapshot{
		At:       b.now(),
		Status:   b.statusLocked(),
		Machines: b.fleetMachinesLocked(),
		Classes:  b.fleetClassesLocked(),
		Settling: b.settlingLocked(),
		Requests: map[string]*fleetv1.FleetRequest{},
		Attempts: map[string]fleet.AttemptKey{},
		Samples:  map[string]*fleetv1.FleetSample{},
	}
	for i := range cut.Status.Classes {
		c := &cut.Status.Classes[i]
		c.Hosts = slices.Clone(c.Hosts)
		c.Reach = slices.Clone(c.Reach)
		c.Launch = slices.Clone(c.Launch)
		c.List = slices.Clone(c.List)
		c.Retire = slices.Clone(c.Retire)
	}
	for i := range cut.Status.Hosts {
		h := &cut.Status.Hosts[i]
		h.State.Scopes = maps.Clone(h.State.Scopes)
		h.State.Sample = proto.CloneOf(h.State.Sample)
		if h.Read && h.State.Sample != nil {
			cut.Samples[h.Host] = proto.CloneOf(h.State.Sample)
		}
	}
	for _, w := range b.waiting {
		req := w.signalRequest()
		wait := b.boardWaitLocked(w)
		wait.Request = req.RequestId
		wait.Project = cmp.Or(req.GetProvenance().GetProject(), wait.Project)
		cut.Waiting = append(cut.Waiting, wait)
		cut.Requests[req.RequestId] = req
	}
	live, granted := b.liveLocked(), b.countedLocked()
	for _, id := range slices.Sorted(maps.Keys(granted)) {
		w := granted[id]
		run := b.boardRunLocked(b.hostOr(w.req.Host), id, w)
		run.Machine = b.countedOnLocked(w, live)
		req := w.signalRequest()
		run.Project = cmp.Or(req.GetProvenance().GetProject(), run.Project)
		cut.Running = append(cut.Running, run)
		cut.Requests[req.RequestId] = req
		cut.Attempts[id] = fleet.AttemptKey{GrantID: id, RequestID: req.RequestId}
	}
	return cut
}

func (w *waiter) signalRequest() *fleetv1.FleetRequest {
	return &fleetv1.FleetRequest{
		RequestId:  cmp.Or(w.req.SignalID, w.id),
		Minimum:    signalMinimum(w.req.Starting),
		Arrived:    timestamppb.New(w.queuedAt),
		Argv:       slices.Clone(w.req.Command),
		Submitted:  proto.CloneOf(w.req.Submitted),
		Provenance: proto.CloneOf(w.req.Provenance),
	}
}

// The legacy request has no presence bit for an unspecified floor.
func signalMinimum(start Requirement) *fleetv1.FleetDimensions {
	if start.IsZero() {
		return nil
	}
	minimum := &fleetv1.FleetDimensions{}
	if start.Cores > 0 {
		minimum.CpuCores = proto.Float64(start.Cores)
	}
	if start.MemBytes > 0 {
		minimum.RamBytes = proto.Int64(start.MemBytes)
	}
	if start.VRAMBytes > 0 {
		minimum.VramBytes = proto.Int64(start.VRAMBytes)
	}
	if count := int64(start.GPU); count > 0 && float64(count) == start.GPU {
		minimum.GpuCount = proto.Int64(count)
	}
	return minimum
}
