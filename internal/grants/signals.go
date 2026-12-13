package grants

import (
	"context"
	"errors"
	"fmt"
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

// SignalSnapshot refuses until the broker can capture a complete cut.
func (*Broker) SignalSnapshot(context.Context) (SignalSnapshot, error) {
	return SignalSnapshot{}, fleet.ErrSignalsUnavailable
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
