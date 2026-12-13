package fleet

import (
	"context"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// History is the lossless unit of restart. The generated request and oneof
// record bodies are also the durable format. Entries are in sequence order
// starting at one, not ordered by peer clocks or collapsed to the last result.
type History struct {
	Request *fleetv1.FleetRequest
	Records []*fleetv1.FleetRecord
}

// Append names the head observed by the writer (zero for an empty history).
// The adapter must verify the sequence, links and ownership in one transaction.
type Append struct {
	RequestID        string
	ExpectedSequence int64
	Records          []*fleetv1.FleetRecord
}

// Journal is implemented outside fleet. SaveFleetRequest creates immutable
// work-key bindings atomically. AppendFleetRecords never replaces history.
// ReclaimFleet reads histories in arrival order; it does not reissue a grant,
// release a hold, infer success or replay an uncertain attempt.
type Journal interface {
	SaveFleetRequest(context.Context, *fleetv1.FleetRequest) error
	AppendFleetRecords(context.Context, Append) error
	ReadFleetHistory(context.Context, string) (History, error)
	ReadFleetPins(context.Context, *fleetv1.FleetWorkKey) (*fleetv1.FleetPins, error)
	ReclaimFleet(context.Context) ([]History, error)
}

// BodyTag is the field number on the wire, or zero for a missing or unknown body.
func BodyTag(record *fleetv1.FleetRecord) int64 {
	if record == nil {
		return 0
	}
	m := record.ProtoReflect()
	field := m.WhichOneof(m.Descriptor().Oneofs().ByName("body"))
	if field == nil || !m.Get(field).Message().IsValid() {
		return 0
	}
	return int64(field.Number())
}

// ValidateLinks checks a history in append order. Only earlier, unsuperseded
// records in this request can supply links. A changed lease fences even a
// reused machine and holder; a result closes its attempt, not its successors.
func (h History) ValidateLinks() error {
	index := recordIndex{live: make(map[string]*fleetv1.FleetRecord)}
	for _, record := range h.Records {
		if record.GetRequestId() != h.Request.GetRequestId() || record.GetRecordId() == "" || BodyTag(record) == 0 {
			return fmt.Errorf("invalid record %q for request %q", record.GetRecordId(), h.Request.GetRequestId())
		}
		if prev := record.SupersedesRecordId; prev != "" && BodyTag(index.live[prev]) != BodyTag(record) {
			return fmt.Errorf("record %q cannot supersede %q", record.RecordId, prev)
		}
		if err := index.check(record); err != nil {
			return fmt.Errorf("fleet record %q: %w", record.RecordId, err)
		}
		delete(index.live, record.SupersedesRecordId)
		index.live[record.RecordId] = record
	}
	return nil
}

type recordIndex struct {
	live                                  map[string]*fleetv1.FleetRecord
	board, ruling, lease, attempt, result *fleetv1.FleetRecord
}

func (i *recordIndex) check(record *fleetv1.FleetRecord) error {
	switch body := record.Body.(type) {
	case *fleetv1.FleetRecord_Board:
		if !slices.Contains(body.Board.RequestIds, record.RequestId) ||
			(i.board != nil && body.Board.Generation <= i.board.GetBoard().Generation) {
			return fmt.Errorf("unrelated or stale board generation %d", body.Board.Generation)
		}
		i.board, i.ruling = record, nil
	case *fleetv1.FleetRecord_Ruling:
		ruling := body.Ruling
		if i.board == nil || ruling.BoardId != i.board.RecordId ||
			ruling.BoardGeneration != i.board.GetBoard().Generation ||
			(ruling.WakeId != "" && i.live[ruling.WakeId].GetWake() == nil) {
			return fmt.Errorf("invalid board or wake for ruling on %q", ruling.BoardId)
		}
		i.ruling = record
	case *fleetv1.FleetRecord_Lease:
		return i.checkLease(record)
	case *fleetv1.FleetRecord_Attempt:
		return i.checkAttempt(record)
	case *fleetv1.FleetRecord_Result:
		return i.checkResult(record)
	default:
		return i.checkObservation(record)
	}
	return nil
}

func (i *recordIndex) checkWait(record *fleetv1.FleetRecord) error {
	switch body := record.Body.(type) {
	case *fleetv1.FleetRecord_NextLook:
		if i.ruling == nil || body.NextLook.RulingId != i.ruling.RecordId || !body.NextLook.Due.IsValid() {
			return fmt.Errorf("missing due time or stale next look ruling")
		}
	case *fleetv1.FleetRecord_Hold:
		hold := body.Hold
		look := i.live[hold.NextLookId].GetNextLook()
		if i.ruling == nil || hold.RulingId != i.ruling.RecordId || look.GetRulingId() != hold.RulingId ||
			i.ruling.GetRuling().Decision != fleetv1.FleetDecision_FLEET_DECISION_HOLD {
			return fmt.Errorf("hold does not match ruling and next look")
		}
	case *fleetv1.FleetRecord_Wake:
		wake := body.Wake
		if (wake.NextLookId != "" && i.live[wake.NextLookId].GetNextLook() == nil) ||
			(wake.PulseId != "" && i.live[wake.PulseId].GetPulse() == nil) {
			return fmt.Errorf("invalid wake source")
		}
	default:
		return fmt.Errorf("unknown fleet body")
	}
	return nil
}

func (i *recordIndex) checkLease(record *fleetv1.FleetRecord) error {
	lease := record.GetLease()
	if lease.GrantId == "" || lease.HolderId == "" || lease.Machine.GetMachineId() == "" ||
		lease.Machine.GetIncarnation() == "" || i.ruling == nil || lease.RulingId != i.ruling.RecordId {
		return fmt.Errorf("missing lease identity or stale ruling %q", lease.RulingId)
	}
	if record.SupersedesRecordId != i.lease.GetRecordId() {
		return fmt.Errorf("duplicate lease: must supersede %q", i.lease.GetRecordId())
	}
	decision := i.ruling.GetRuling().Decision
	if lease.Released {
		if !i.canRelease(lease) || decision != fleetv1.FleetDecision_FLEET_DECISION_RELEASE {
			return fmt.Errorf("release does not match current ownership")
		}
	} else if decision != fleetv1.FleetDecision_FLEET_DECISION_GRANT {
		return fmt.Errorf("lease needs a current grant ruling")
	}
	i.lease = record
	return nil
}

func (i *recordIndex) canRelease(lease *fleetv1.FleetLease) bool {
	prior := i.lease.GetLease()
	return prior != nil && !prior.Released && prior.GrantId == lease.GrantId && prior.HolderId == lease.HolderId &&
		proto.Equal(prior.Machine, lease.Machine)
}

func (i *recordIndex) checkAttempt(record *fleetv1.FleetRecord) error {
	a, lease := record.GetAttempt(), i.lease.GetLease()
	if lease == nil || lease.Released || a.LeaseId != i.lease.RecordId || a.GrantId != lease.GrantId ||
		a.HolderId != lease.HolderId || !proto.Equal(a.Machine, lease.Machine) {
		return fmt.Errorf("attempt does not own lease %q", a.LeaseId)
	}
	if i.attempt.GetAttempt().GetLeaseId() == a.LeaseId && record.SupersedesRecordId != i.attempt.RecordId {
		return fmt.Errorf("attempt must supersede %q", i.attempt.RecordId)
	}
	i.attempt, i.result = record, nil
	return nil
}

func (i *recordIndex) checkResult(record *fleetv1.FleetRecord) error {
	result := record.GetResult()
	if !i.owns(result.AttemptId) || result.LeaseId != i.lease.RecordId || i.result != nil ||
		!proto.Equal(result.Machine, i.lease.GetLease().Machine) || record.SupersedesRecordId != "" {
		return fmt.Errorf("duplicate or stale result for attempt %q lease %q", result.AttemptId, result.LeaseId)
	}
	i.result = record
	return nil
}

func (i *recordIndex) checkObservation(record *fleetv1.FleetRecord) error {
	switch body := record.Body.(type) {
	case *fleetv1.FleetRecord_Readings:
		sample := body.Readings
		if !i.owns(sample.AttemptId) || !proto.Equal(sample.Machine, i.lease.GetLease().Machine) {
			return fmt.Errorf("readings do not match active attempt %q", sample.AttemptId)
		}
	case *fleetv1.FleetRecord_Pulse:
		pulse := body.Pulse
		if !i.owns(pulse.AttemptId) || !i.matchesSample(pulse.AttemptId, pulse.ReadingsId) {
			return fmt.Errorf("pulse does not match active attempt %q", pulse.AttemptId)
		}
	case *fleetv1.FleetRecord_Feedback:
		feedback := body.Feedback
		if i.live[feedback.AttemptId].GetAttempt() == nil ||
			!i.matchesSample(feedback.AttemptId, feedback.ReadingsId) ||
			i.live[feedback.ResultId].GetResult().GetAttemptId() != feedback.AttemptId {
			return fmt.Errorf("feedback crosses attempts or lacks result")
		}
	default:
		return i.checkWait(record)
	}
	return nil
}

func (i *recordIndex) owns(attempt string) bool {
	return i.attempt != nil && i.attempt.RecordId == attempt && i.attempt.GetAttempt().LeaseId == i.lease.RecordId
}

func (i *recordIndex) matchesSample(attempt, sample string) bool {
	return sample == "" || i.live[sample].GetReadings().GetAttemptId() == attempt
}
