package grants

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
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
	prior := make([]*fleetv1.FleetFeedback, 0, len(w.req.Prior))
	for _, pair := range w.req.Prior {
		prior = append(prior, proto.CloneOf(pair))
	}
	return &fleetv1.FleetRequest{
		Prior:      prior,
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

// RemoteSignals binds only controller-provided, authenticated observation
// routes. None are implied by a request, a class listing or a machine name.
type RemoteSignals struct {
	Destinations map[string]fleet.Authority
	Source       fleet.SampleSource
	Normalize    fleet.Normalizer
	Sink         fleet.SampleSink
}

func (r RemoteSignals) enabled(host string) bool {
	a, ok := r.Destinations[host]
	return ok && a.Worker && !a.Controller && a.Name == host && a.Machine.GetMachineId() != "" &&
		a.Machine.GetIncarnation() != "" &&
		r.Source != nil &&
		r.Normalize != nil &&
		r.Sink != nil
}

func (b *Broker) readDestination(ctx context.Context, host string, previous *fleetv1.FleetSample) (HostState, error) {
	remote := b.remote
	if !remote.enabled(host) {
		return b.sampleHost(ctx, host)
	}
	authority := remote.Destinations[host]
	raw, err := remote.Source.ReadSample(ctx, authority)
	if err != nil {
		return HostState{}, fmt.Errorf("remote observation: %w", err)
	}
	if !proto.Equal(raw.Machine, authority.Machine) || raw.Source != "ssh" {
		return HostState{}, errors.New("remote observation identity mismatch")
	}
	if raw.Received.IsZero() {
		raw.Received = b.now()
	}
	sample, err := remote.Normalize.Normalize(raw, previous)
	if err != nil {
		return HostState{}, fmt.Errorf("normalize remote observation: %w", err)
	}
	if !proto.Equal(sample.GetMachine(), authority.Machine) || sample.Source != raw.Source {
		return HostState{}, errors.New("normalized observation identity mismatch")
	}
	if err = remote.Sink.SaveSample(ctx, sample, nil); err != nil {
		return HostState{}, fmt.Errorf("store remote observation: %w", err)
	}
	return HostState{Sample: sample}, nil
}

func sameCounters(s, prev *fleetv1.FleetSample) bool {
	return s.GetBootId() != "" && s.BootId == prev.GetBootId() && s.Source == prev.Source &&
		proto.Equal(s.Machine, prev.Machine) &&
		s.Observed.IsValid() &&
		prev.Observed.IsValid()
}

func (b *Broker) lastSampleLocked(host string) hostSample {
	if extra, ok := b.telemetry[host]; ok {
		return extra
	}
	return b.samples[host]
}

// legacyGateReport recognizes both an absent sample and the clock-only
// placeholder HealthSample makes for a timed report without one.
func legacyGateReport(s *fleetv1.FleetSample) bool {
	return s == nil || (s.Source == "node" && s.Machine == nil && s.BootId == "" && s.SampleId == "" &&
		s.Missing["sample"] != "")
}

// HealthSample detaches a reading from the inbox. For legacy timed reports,
// expose the two clocks and absence, not presence inferred from scalar defaults.
func HealthSample(h *fleetv1.Health, received time.Time) *fleetv1.FleetSample {
	sample := proto.CloneOf(h.GetReadings().GetSample())
	if sample == nil && h.GetTime().IsValid() {
		sample = &fleetv1.FleetSample{
			Source:   "node",
			Observed: proto.CloneOf(h.Time),
			Missing:  map[string]string{"sample": "agent supplied no destination sample"},
		}
	}
	if sample != nil && sample.Received == nil {
		sample.Received = timestamppb.New(received)
	}
	return sample
}
