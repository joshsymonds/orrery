package fleetinstall

import (
	"bytes"
	"context"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	ft "github.com/joshsymonds/orrery/internal/fleettransport"
)

// ReviewedSelection is one locally authorized reviewed occurrence: the approved
// command, the real reviewed binding selected under it, and the canonical
// TransferOccurrence transcript that selection was made under. The producer and
// the independent verifier both build the ReviewedScope projection from it, so
// neither copies a digest from the other.
type ReviewedSelection struct {
	Command  CommandProjection
	Binding  *ft.ReviewedBinding
	Transfer []byte
}

// ReviewedSelector is the destination's own source of the selection for one
// attempt. It never receives approval bytes.
type ReviewedSelector func(context.Context, ft.Key) (ReviewedSelection, error)

// ReviewedDerived adapts a local selector to ReviewedScopeVerifier.Derived. The
// projection it returns is computed only from the destination's own selection.
func ReviewedDerived(selector ReviewedSelector) func(context.Context, ft.Key) ([]byte, error) {
	return func(ctx context.Context, key ft.Key) ([]byte, error) {
		if selector == nil {
			return nil, ErrApprovalAbsent
		}
		selection, err := selector(ctx, key)
		if err != nil {
			return nil, err
		}
		return selection.Projection()
	}
}

// Projection returns the canonical ReviewedScope of the selection. Source and
// recipe digests and the transfer commitment come from the binding's own
// exchange, the mapping from its outputs and the occurrence from the transcript
// bytes. The binding must name exactly the command's request, attempt, candidate,
// tool and approved outputs, and the transcript must be for the same command.
func (s ReviewedSelection) Projection() ([]byte, error) {
	if s.Binding == nil {
		return nil, ErrApprovalAbsent
	}
	exchange, _, err := s.Binding.Encoded()
	if err != nil {
		return nil, fmt.Errorf("reviewed binding: %w", err)
	}
	cmd := s.Command
	command, err := cmd.Canonical()
	if err != nil {
		return nil, err
	}
	occ, err := decodeCanonical[TransferOccurrence](s.Transfer)
	if err != nil {
		return nil, err
	}
	transcriptCommand, err := occ.Command.Canonical()
	if err != nil || !bytes.Equal(command, transcriptCommand) {
		return nil, ErrApprovalStale
	}
	b := s.Binding
	if b.Request.RequestID != cmd.Fence.GetRequestId() || b.Request.AttemptID != cmd.Fence.GetAttemptId() ||
		b.Tool.Entry != cmd.Pins.GetToolEntry() || b.Tool.LockSHA256 != cmd.Pins.GetLockSha256() {
		return nil, ErrApprovalStale
	}
	request, err := RequestSHA256(b.Request.Message)
	if err != nil || request != cmd.RequestSHA256 {
		return nil, ErrApprovalStale
	}
	mapping, err := ft.ReviewedOutputsDigest(b.Outputs)
	if err != nil {
		return nil, fmt.Errorf("reviewed outputs: %w", err)
	}
	paths := make([]string, 0, len(b.Outputs))
	for _, out := range b.Outputs {
		paths = append(paths, out.Path)
	}
	scope := ReviewedScope{
		Protocol:   ReviewedScopeProtocol,
		Command:    cmd,
		Reviewed:   b.Source.Revision,
		Candidate:  b.Candidate,
		Source:     exchange.GetSource().GetSha256(),
		Recipe:     exchange.GetRequest().GetSha256(),
		Request:    request,
		Reporter:   b.Reporter,
		Selection:  b.Selection,
		Mapping:    mapping,
		Transfer:   exchange.GetTransferSha256(),
		Occurrence: sum(s.Transfer),
		Outputs:    paths,
		Closure:    b.Tool.ClosureSHA256,
		Proof:      b.Proof,
		Deployment: b.Deployment,
	}
	return scope.Canonical()
}

// cloneBinding copies an authorized binding so the Access it is carried by never
// aliases the approval's files, outputs, recipe or request.
func cloneBinding(b *ft.ReviewedBinding) *ft.ReviewedBinding {
	c := *b
	c.Source.Files = slices.Clone(b.Source.Files)
	c.Outputs = slices.Clone(b.Outputs)
	c.Request.Recipe = slices.Clone(b.Request.Recipe)
	c.Request.Message = proto.CloneOf(b.Request.Message)
	return &c
}
