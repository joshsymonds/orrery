package suite

import (
	"context"
	"errors"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// The events the inspection hook emits and inspectionChecks reads. The hook runs inside a live verifier turn of the
// delivery, whose prompt pins a proof snapshot. It holds inspectionCount concurrent proof_get comparisons reads of
// that snapshot at the Git boundary, has the registered owner device read the delivery and the controller dispatch
// unrelated work while they are held, then releases them. The controller's proof context reader has one connection,
// so the gate holds a second inspection only when the store released the reader of the first before its Git call.
//
//   - inspectionExpected end: Command from "observer", recorded before the gate exists. Data is inspectionFacts as
//     JSON: the snapshot and receiver candidate the prompt pins, and the tree real git resolves for that candidate.
//   - inspectionAsk start: Tool from the verifier's peer (Role verifier and its Attempt), one per inspection, before
//     the reads begin. Data is the inspection's ordinal.
//   - inspectionGate hold, release and leave: Barrier events the gitgate.Gate records itself, Source and Name both
//     inspectionGate.
//   - inspectionHeld met: Barrier from "owner" once the gate holds every inspection. Data is the count held.
//     inspectionHeld unmet: the same when the barrier was not met, Data the count that was held. The hook then tries
//     no independent work, abandons the held inspections and fails, so the verdict names the barrier.
//   - inspectionDeviceRead start and end: Protocol from "owner", the registered device's Delivery.Get of the
//     delivery's design. End's Cause is its start, Outcome ok or failed and Data the design of the record read.
//   - inspectionDispatch start and end: Protocol from "owner", work dispatched through the controller's Hosts route
//     to inspectionHost. End's Cause is its start, Outcome ok or failed and Host the host that answered.
//   - inspectionAsk end: Tool from the verifier's peer. Cause is its start, Outcome ok or failed and Data the
//     proof_get result, a ProofsGetResponse in protojson.
const (
	inspectionExpected   = "inspection-expected"
	inspectionAsk        = "proof-inspection"
	inspectionGate       = "gitgate"
	inspectionHeld       = "inspection-held"
	inspectionDeviceRead = "inspection-device-read"
	inspectionDispatch   = "inspection-dispatch"
	// inspectionHost is the controller's own node, which the unrelated dispatch reaches.
	inspectionHost = "controller"
	// inspectionCount is how many concurrent inspections the gate holds. It exceeds the one connection of the
	// controller's proof context reader.
	inspectionCount = 2
)

// inspectionFacts is what the hook establishes about the verifier's turn before any inspection runs, independently of
// the inspections' answers.
type inspectionFacts struct {
	Snapshot  string `json:"snapshot"`
	Candidate string `json:"candidate"`
	Tree      string `json:"tree"`
}

// errInspectionUnbuilt is the stub hook's failure.
var errInspectionUnbuilt = errors.New("inspection: hook not built")

// inspect holds real concurrent proof inspections of t, a live verifier turn with a pinned snapshot, at the Git
// boundary of rt's world and records on rec what happens while they are held, as the events above describe. It
// serves gitgate.Serve at gitgate.Socket and links /work/bin/git to the journey binary only while it runs. Each
// inspection is the session's own /bin/orrery tool proof_get, a comparisons read at the pinned snapshot. No store is
// read or written directly.
func inspect(_ context.Context, _ *runtime, _ journeys.Recorder, _ *turn) error {
	return errInspectionUnbuilt
}

// inspectionRequired names the checks inspectionChecks reports, each exactly once.
func inspectionRequired() []string { return nil }

// inspectionChecks judges the inspection events among a delivery's events.
func inspectionChecks(_ []journeys.Event) []journeys.Check { return nil }
