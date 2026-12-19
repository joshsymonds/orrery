package enginehost

import (
	"context"
	"errors"
	"net/http"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// ProofReads keeps inspection and the alternate run-based byte route on the same index.
type ProofReads interface {
	proof.Reader
	proof.ArtifactGuard
}

type proofService struct {
	store       *store.Store
	reads       ProofReads
	hosts       hostexec.Hosts
	assessments DirectorAssessments
}

func newProofService(cfg ServeConfig) *proofService {
	service := &proofService{store: cfg.Delivery, reads: cfg.Proofs, hosts: cfg.Hosts, assessments: cfg.Assessments}
	// Serve can also be used with just the evidence runner, without Delivery mounted.
	if runner, ok := cfg.Evidence.(*Evidence); ok && service.store == nil && runner != nil {
		if backing, found := runner.store.(*store.Store); found {
			service.store = backing
		}
	}
	if service.reads == nil && service.store != nil {
		service.reads = service.store
	}
	return service
}

func (s *proofService) Get(
	ctx context.Context, req *connect.Request[v1.ProofsGetRequest],
) (*connect.Response[v1.ProofsGetResponse], error) {
	if s.reads == nil || s.store == nil {
		return nil, proofError(proof.ErrUnavailable)
	}
	access, err := s.access(ctx, req.Header())
	if err != nil {
		return nil, proofError(err)
	}
	if err = checkProofQuery(req.Msg); err != nil {
		return nil, proofError(err)
	}
	if req.Msg.GetContext().GetSection() == AssessmentSection {
		page, assessErr := s.assessmentPage(ctx, access, req.Msg)
		if assessErr != nil {
			return nil, proofError(assessErr)
		}
		return connect.NewResponse(page), nil
	}
	// Only the reader can resolve a selector, reauthorize both ends of a link, bind continuation to the
	// principal and query, or verify the exact observation/output. Never turn a failed read into a fresh page.
	page, err := s.reads.ReadProofs(ctx, access, req.Msg)
	if err != nil {
		return nil, proofError(err)
	}
	if page == nil || !proof.ContextAnswered(req.Msg, page) {
		return nil, proofError(proof.ErrUnavailable)
	}
	if err = proof.CheckVersion(page.GetVersion()); err != nil {
		return nil, proofError(err)
	}
	if page.Artifact != nil && req.Msg.GetArtifact() == nil {
		return nil, proofError(proof.ErrIntegrity)
	}
	return connect.NewResponse(page), nil
}

func checkProofQuery(msg *v1.ProofsGetRequest) error {
	if err := proof.CheckVersion(msg.GetVersion()); err != nil {
		return proof.ErrUnsupportedVersion
	}
	if msg.GetDesign() == "" && msg.GetContract().GetContract() == "" && msg.GetChange() == "" {
		return proof.ErrInvalid
	}
	if msg.GetContinuation() != "" && msg.GetSnapshot() == "" {
		return proof.ErrStale
	}
	return checkProofSelector(msg)
}

func checkProofSelector(msg *v1.ProofsGetRequest) error {
	switch msg.GetSelector().(type) {
	case *v1.ProofsGetRequest_Context:
		if msg.GetContext().GetSection() == "" {
			return proof.ErrInvalid
		}
	case *v1.ProofsGetRequest_RecordId:
		if msg.GetRecordId() == "" {
			return proof.ErrInvalid
		}
	case *v1.ProofsGetRequest_LinkId:
		if msg.GetLinkId() == "" {
			return proof.ErrInvalid
		}
	case *v1.ProofsGetRequest_Links:
		if msg.GetLinks().GetRecordId() == "" {
			return proof.ErrInvalid
		}
	case *v1.ProofsGetRequest_Artifact:
		return checkProofOutput(msg.GetArtifact())
	}
	return nil
}

func checkProofOutput(selector *v1.ProofsGetRequest_ArtifactSelector) error {
	output := selector.GetOutput()
	if selector.GetObservationId() == "" || output.GetRun() == "" {
		return proof.ErrInvalid
	}
	switch output.GetKind() {
	case "artifact":
		if output.GetName() != "" {
			return nil
		}
	case "log", commandStderr:
		if output.GetName() == "" {
			return nil
		}
	}
	return proof.ErrInvalid
}

// access resolves the actual principal anew on every call. The controller and relay stamp the pane's host.
func (s *proofService) access(ctx context.Context, header http.Header) (proof.Access, error) {
	for _, key := range []string{protocol.HeaderSession, protocol.HeaderTmux, protocol.HeaderTmuxPane,
		protocol.HeaderOwnerLogin, clientinbox.HeaderDevice} {
		if len(header.Values(key)) > 1 {
			return proof.Access{}, proof.ErrForbidden
		}
	}
	if ctx.Value(publicPeerKey{}) == true || header.Values(protocol.HeaderOwnerLogin) != nil ||
		header.Values(clientinbox.HeaderDevice) != nil {
		if err := (&deliveryService{store: s.store}).verifyOwner(ctx, header); err != nil {
			return proof.Access{}, proof.ErrForbidden
		}
		return proof.Access{
			Principal: proof.Principal{
				Kind: store.MakerOwner,
				ID:   header.Get(protocol.HeaderOwnerLogin),
			},
			Authorizer: s,
		}, nil
	}
	caller, named := epicCallerOf(header)
	if !named || (header.Values(protocol.HeaderSession) != nil &&
		(header.Values(protocol.HeaderTmux) != nil || header.Values(protocol.HeaderTmuxPane) != nil)) {
		return proof.Access{}, proof.ErrForbidden
	}
	session, found, err := s.store.CallerSession(ctx, caller)
	if err != nil {
		return proof.Access{}, proof.ErrUnavailable
	}
	if !found {
		return proof.Access{}, proof.ErrForbidden
	}
	return proof.Access{Principal: proof.Principal{Kind: "session", ID: session}, Authorizer: s}, nil
}

var _ proof.ScopeAuthorizer = (*proofService)(nil)

// AuthorizeProof checks the resolved execution, not a project prefix or an id from the request. The reader and
// artifact guard match output to the observation; the same scope permission applies to metadata and bytes.
func (s *proofService) AuthorizeProof(
	ctx context.Context, principal proof.Principal, scope *v1.ProofRecord_Scope, _ *v1.ProofRecord_Output,
) error {
	return s.AuthorizeProofScope(ctx, principal, scope)
}

// AuthorizeProofScope is AuthorizeProof for the scope alone. Its answer ignores the output, so a write can ask it
// once for an observation's scope.
func (s *proofService) AuthorizeProofScope(
	ctx context.Context, principal proof.Principal, scope *v1.ProofRecord_Scope,
) error {
	if principal.ID == "" || scope.GetChange() == "" {
		return proof.ErrForbidden
	}
	design, err := s.store.ProofChangeDesign(ctx, scope)
	if errors.Is(err, proof.ErrForbidden) || errors.Is(err, store.ErrNoContract) {
		return proof.ErrForbidden
	}
	if err != nil {
		return proof.ErrUnavailable
	}
	switch principal.Kind {
	case store.MakerOwner:
		return nil
	case "session":
		return s.authorizeSession(ctx, principal.ID, design, scope.GetChange())
	default:
		return proof.ErrForbidden
	}
}

func (s *proofService) authorizeSession(ctx context.Context, session, design, change string) error {
	maker, err := s.store.CallerMaker(ctx, store.EpicCaller{Session: session})
	if err != nil {
		return proof.ErrUnavailable
	}
	switch maker.By {
	case store.MakerConversation:
		if design == "" {
			return proof.ErrForbidden
		}
		working, readErr := s.store.DesignConversation(ctx, design)
		if readErr == nil && working == session {
			return nil
		}
	case store.MakerOrreryd:
		step, readErr := s.store.Step(ctx, session)
		// A caller can label StartStep with an arbitrary epic, but only the controller assigns a role.
		if readErr == nil && step.Role != "" && step.End == "" && step.Epic == change {
			return nil
		}
	}
	return proof.ErrForbidden
}

func (s *proofService) authorizeRun(ctx context.Context, header http.Header, run, name string, stderr bool) error {
	if s.reads == nil {
		// A standalone EvidenceCommands without a proof store has only ordinary runs.
		return nil
	}
	if s.store == nil {
		return proofError(proof.ErrUnavailable)
	}
	if s.reads == s.store {
		empty, err := s.store.PreGraphRun(ctx, run)
		if err != nil {
			return proofError(proof.ErrUnavailable)
		}
		if empty {
			return nil
		}
	}
	output := &v1.ProofRecord_Output{Run: run, Name: name, Kind: "artifact"}
	if stderr {
		output.Kind = commandStderr
	} else if name == "" {
		output.Kind = "log"
	}
	access, err := s.access(ctx, header)
	if err != nil {
		// Callerless tools may still read verified unlinked runs. No anonymous principal can pass AuthorizeProof.
		access = proof.Access{Authorizer: s}
	}
	if err = s.reads.AuthorizeProofArtifact(ctx, access, output); err != nil {
		return proofError(err)
	}
	return nil
}

// Return only protocol categories, never wrapped storage errors or output contents.
func proofError(err error) error {
	var category proof.ProtocolError
	if !errors.As(err, &category) {
		return refuseEpic(connect.CodeInternal, "proof read failed")
	}
	codes := map[proof.ProtocolError]connect.Code{
		proof.ErrUnsupportedVersion: connect.CodeUnimplemented,
		proof.ErrInvalid:            connect.CodeInvalidArgument,
		proof.ErrNotFound:           connect.CodeNotFound,
		proof.ErrForbidden:          connect.CodePermissionDenied,
		proof.ErrStale:              connect.CodeAborted,
		proof.ErrConflict:           connect.CodeAlreadyExists,
		proof.ErrUnavailable:        connect.CodeUnavailable,
		proof.ErrCheckRunning:       connect.CodeUnavailable,
		proof.ErrOutstanding:        connect.CodeFailedPrecondition,
		proof.ErrMissingProgress:    connect.CodeFailedPrecondition,
		proof.ErrIntegrity:          connect.CodeDataLoss,
	}
	if code, ok := codes[category]; ok {
		return refuseEpic(code, category.Error())
	}
	return refuseEpic(connect.CodeInternal, "proof read failed")
}
