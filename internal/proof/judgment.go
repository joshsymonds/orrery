package proof

import (
	"context"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// ContextAnswered detects v1 peers that silently ignore an unknown selector.
func ContextAnswered(req *v1.ProofsGetRequest, page *v1.ProofsGetResponse) bool {
	_, requested := req.GetSelector().(*v1.ProofsGetRequest_Context)
	return !requested || (page.GetVersion() == Version && page.GetContext() != nil)
}

// RoleContext is a compact projection. Query pins subsequent Reader calls.
// Access stays with the caller and is never part of the model input.
type RoleContext struct {
	Role       string
	Priorities string
	Query      *v1.ProofsGetRequest
	Index      *v1.ProofsGetResponse
	read       func(context.Context, string, string, string) (*v1.ProofsGetResponse, error)
}

// ContextBuilder projects a scoped read for the named role.
type ContextBuilder func(context.Context, Reader, Access, string, *v1.ProofsGetRequest) (*RoleContext, error)

// RecordedObservation joins an immutable observation to its attempt and
// manifest (including requested and actual overlays) by record ID.
type RecordedObservation struct {
	Observation   *Record
	Attempt       *Record
	Manifest      *Record
	Applicability *Record
}

// PriorOffers keeps the reason no evidence could be offered distinct
// from gaps in the inputs of a new measurement.
type PriorOffers struct {
	ByObligation map[string][]RecordedObservation
	Unavailable  string
}

// SelectionInput binds a selection request to its alternatives and prior evidence.
type SelectionInput struct {
	Context     *RoleContext
	Request     *Record
	Obligations []*Record
	Manifests   []*Record
	Evidence    []RecordedObservation
}

// SelectionReturn proposes dispositions, execution groups and recovery requests.
type SelectionReturn struct {
	Decision *v1.ProofRecord_SelectionDecision
	Batches  []*v1.ProofRecord_Execution
	Recovery []*v1.ProofRecord_Recovery
}

// Assertion identifies one expectation for one receiver, including its slot.
// Preservation and already-satisfied claims still need their own evidence.
type Assertion struct {
	Receiver         *v1.ProofRecord_Consumer
	ExpectationID    string
	Expectation      *v1.ProofRecord_Expectation
	Preservation     bool
	AlreadySatisfied bool
	Observations     []RecordedObservation
}

// ReviewInput groups the assertions of a pinned review request.
type ReviewInput struct {
	// CheckTestOnly requires a judgment on the isolated pre-fix overlay.
	CheckTestOnly bool
	// CommandExit is the authenticated inner exit for task command reviews only.
	CommandExit *int32
	Witness     *WitnessContext
	Context     *RoleContext
	Request     *Record
	Assertions  []Assertion
}

// ReviewReturn keeps independent verdict pairs and requests for more evidence.
type ReviewReturn struct {
	Finding  *Finding
	Verdicts []*v1.ProofRecord_Verdicts
	Recovery []*v1.ProofRecord_Recovery
}

// Selector and WitnessReviewer can be supplied independently by model adapters
// or controlled callers. Returns are proposals until validated and appended.
type Selector interface {
	Select(context.Context, SelectionInput) (*SelectionReturn, error)
}

// WitnessReviewer judges each assertion against its own observations.
type WitnessReviewer interface {
	Review(context.Context, ReviewInput) (*ReviewReturn, error)
}

// Unavailable supplies no proposal, evidence or credit.
type Unavailable struct{}

// Select declines selection without proposing any batches.
func (Unavailable) Select(context.Context, SelectionInput) (*SelectionReturn, error) {
	return nil, ErrUnavailable
}

// Review declines review without assigning verdicts.
func (Unavailable) Review(context.Context, ReviewInput) (*ReviewReturn, error) {
	return nil, ErrUnavailable
}

// ReadProofs reports an unavailable reader even for an index request.
func (Unavailable) ReadProofs(context.Context, Access, *v1.ProofsGetRequest) (*v1.ProofsGetResponse, error) {
	return nil, ErrUnavailable
}

// Basis describes what the authorized claim requires of its baseline.
type Basis string

// Authorized witness bases.
const (
	Defect           Basis = "defect"
	Preservation     Basis = "preservation"
	AlreadySatisfied Basis = "already satisfied"
	Direct           Basis = "direct"
	Absence          Basis = "explicit absence"
)

// WitnessContext gives the judge the literal evidence and the prior finding for comparison.
type WitnessContext struct {
	Claim             *ClaimExpectation
	Path              string
	Basis             Basis
	Expected          string
	OverlayDiff       string
	Current, Complete bool
	Output            *v1.ProofRecord_Output
	Report            string
	Baseline          *Record
	Previous          *Record
	Instructions      string
}

// Finding makes semantic checks explicit. A free-text assertion needs a linked
// quote. For a pinned measurement the engine reads the entire report and checks
// any additional quote the reviewer supplies.
type Finding struct {
	Observed                       string
	Relevant, TestOnly, Unweakened bool
	Resolved                       bool
}
