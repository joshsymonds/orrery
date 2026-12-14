package enginehost

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// FleetReceiptService is a read-only session handler. Authorize checks the
// authenticated controller context and exact ID on every page. Neither a
// client-supplied identity header nor knowledge of an ID grants access.
type FleetReceiptService struct {
	Reader    fleetproof.Reader
	Authorize func(context.Context, string) bool
}

// GetFleetReceipt returns bytes from one verified immutable publication.
func (service FleetReceiptService) GetFleetReceipt(
	ctx context.Context,
	req *connect.Request[v1.GetFleetReceiptRequest],
) (*connect.Response[v1.GetFleetReceiptResponse], error) {
	id := req.Msg.GetReceiptId()
	if !fleetproof.ValidReceiptID(id) || len(req.Msg.ProtoReflect().GetUnknown()) != 0 {
		return nil, evidenceServiceRefuse(connect.CodeInvalidArgument, "invalid fleet receipt request")
	}
	if service.Authorize == nil || !service.Authorize(ctx, id) {
		return nil, evidenceServiceRefuse(connect.CodePermissionDenied, "fleet receipt access denied")
	}
	if service.Reader == nil {
		return nil, evidenceServiceRefuse(connect.CodeUnavailable, "fleet receipt reader unavailable")
	}
	receipt, err := service.Reader.ByID(ctx, id)
	if errors.Is(err, fleetproof.ErrAbsent) {
		return nil, evidenceServiceRefuse(connect.CodeNotFound, fleetproof.ErrAbsent.Error())
	}
	if err != nil || receipt.Ref.GetReceiptId() != id {
		return nil, evidenceServiceRefuse(connect.CodeDataLoss, "could not verify fleet receipt")
	}
	offset, limit := req.Msg.OffsetBytes, req.Msg.LimitBytes
	total := uint64(len(receipt.Bytes))
	if offset >= total {
		return nil, evidenceServiceRefuse(connect.CodeOutOfRange, "offset outside fleet receipt")
	}
	if limit == 0 || limit > fleetproof.ReceiptPageBytes {
		limit = fleetproof.ReceiptPageBytes
	}
	end := min(total, offset+uint64(limit))
	page := &v1.GetFleetReceiptResponse{
		Receipt: receipt.Ref, OffsetBytes: offset, Page: receipt.Bytes[offset:end], TotalBytes: total,
	}
	if end < total {
		page.NextOffsetBytes = &end
	}
	return connect.NewResponse(page), nil
}
