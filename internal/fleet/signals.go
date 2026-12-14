package fleet

import (
	"context"
	"errors"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// ErrSignalsUnavailable means no observation, write or comparison took place.
var ErrSignalsUnavailable = errors.New("fleet signals unavailable")

// ValidEstimate accepts partial submissions, including explicit zero. A nil message is omission.
func ValidEstimate(d *fleetv1.FleetDimensions) bool {
	return d == nil ||
		(Dimensions{CPUCores: d.CpuCores, RAMBytes: d.RamBytes, GPUCount: d.GpuCount, VRAMBytes: d.VramBytes}).valid()
}

// RawSample is untrusted data from a controller-selected probe. No fragment is executable.
// Files keys identify independent counters; failure of one must not zero the rest.
type RawSample struct {
	Machine                  *fleetv1.FleetMachine
	Source, BootID, SampleID string
	Observed, Received       time.Time
	Files                    map[string][]byte
	Missing                  map[string]string
	Health                   *fleetv1.Health
}

// SampleSource reads only an already authorized destination.
type SampleSource interface {
	ReadSample(context.Context, Authority) (RawSample, error)
}

// Normalizer checks identity and counter continuity against a possibly absent predecessor.
type Normalizer interface {
	Normalize(RawSample, *fleetv1.FleetSample) (*fleetv1.FleetSample, error)
}

// SampleSink indexes the existing health row when HealthID is known.
type SampleSink interface {
	SaveSample(ctx context.Context, sample *fleetv1.FleetSample, healthID *int64) error
}

// SamplingDemand is the complete current demand for a machine, not just its running grants.
type SamplingDemand struct {
	Destination                    Authority
	Grants, Settling, Waits, Holds []string
}

// Sampling supplies replaceable inputs to a lifecycle sampler. The sampler stops on cancellation.
type Sampling struct {
	Clock     clock.Clock
	Source    SampleSource
	Normalize Normalizer
	Sink      SampleSink
	Demand    <-chan []SamplingDemand
}

// LifecycleSampler tracks waits, grants, settling and holds against the supplied clock.
type LifecycleSampler interface {
	SampleLifecycle(context.Context, Sampling) error
}

// AttemptKey is stable across readoption; retries have a new ID and ordinal.
// LeaseID is only set for an actual journal lease.
type AttemptKey struct {
	RequestID, AttemptID, GrantID, LeaseID string
	Ordinal                                int64
}

// AttemptSink persists legacy occurrences without constructing journal records.
// Journal-backed work uses Journal.AppendFleetRecords and its head fence instead.
type AttemptSink interface {
	Submit(context.Context, *fleetv1.FleetRequest) error
	Begin(context.Context, AttemptKey, time.Time) error
	Complete(context.Context, AttemptKey, *fleetv1.FleetFeedback) error
}

// Comparison is per attempt. Prior contains only authorized comparable history.
type Comparison struct {
	Key      AttemptKey
	Request  *fleetv1.FleetRequest
	Readings *fleetv1.FleetReadings
	Result   *fleetv1.FleetResult
	Prior    []*fleetv1.FleetFeedback
}

// Comparator compares like dimensions without treating absent operands as zero.
type Comparator interface {
	Compare(Comparison) (*fleetv1.FleetFeedback, error)
}

// ClosedSignals is the explicit unavailable adapter for independent consumers.
// In particular an absent sink never acknowledges persistence.
type ClosedSignals struct{}

// ReadSample refuses rather than supplying empty trusted data.
func (ClosedSignals) ReadSample(context.Context, Authority) (RawSample, error) {
	return RawSample{}, ErrSignalsUnavailable
}

// Normalize does not turn missing telemetry into zero.
func (ClosedSignals) Normalize(RawSample, *fleetv1.FleetSample) (*fleetv1.FleetSample, error) {
	return nil, ErrSignalsUnavailable
}

// SaveSample reports that the sample was not saved.
func (ClosedSignals) SaveSample(context.Context, *fleetv1.FleetSample, *int64) error {
	return ErrSignalsUnavailable
}

// SampleLifecycle starts no sampler.
func (ClosedSignals) SampleLifecycle(context.Context, Sampling) error { return ErrSignalsUnavailable }

// Submit records no request.
func (ClosedSignals) Submit(context.Context, *fleetv1.FleetRequest) error {
	return ErrSignalsUnavailable
}

// Begin opens no attempt.
func (ClosedSignals) Begin(context.Context, AttemptKey, time.Time) error {
	return ErrSignalsUnavailable
}

// Complete does not acknowledge a result.
func (ClosedSignals) Complete(context.Context, AttemptKey, *fleetv1.FleetFeedback) error {
	return ErrSignalsUnavailable
}

// Compare returns no inferred feedback.
func (ClosedSignals) Compare(Comparison) (*fleetv1.FleetFeedback, error) {
	return nil, ErrSignalsUnavailable
}
