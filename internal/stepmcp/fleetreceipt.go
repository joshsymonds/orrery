package stepmcp

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// WithFleetReceipts binds only the read service, never the exercise client.
func WithFleetReceipts(client enginev1connect.FleetReceiptsClient) Option {
	return func(set *serverOptions) { set.receipts = client }
}

type fleetReceiptArgs struct {
	ReceiptID   string `json:"receiptId"             jsonschema:"immutable receipt ID, not a path"`
	OffsetBytes uint64 `json:"offsetBytes,omitempty" jsonschema:"start at zero or use nextOffsetBytes"`
	LimitBytes  uint32 `json:"limitBytes,omitempty"  jsonschema:"bytes per page, default and maximum 4096"`
}

func fleetReceiptTool(client enginev1connect.FleetReceiptsClient) (Tool, error) {
	input, schemaErr := argumentSchema[fleetReceiptArgs](nil)
	if schemaErr != nil {
		return Tool{}, schemaErr
	}
	return Tool{
		Name:        "fleet_receipt_get",
		Step:        true,
		InputSchema: input,
		Description: "Read one authorized redacted fleet receipt by ID. Decode each base64 page separately and concatenate in offset order. Continue at nextOffsetBytes until absent. Compare receipt.sha256 with the capture and the SHA-256 of the joined bytes.",
		Handler: func(ctx context.Context, call Call) (ToolResult, error) {
			var req v1.GetFleetReceiptRequest
			if decodeProto(call.Arguments, &req) != nil || !fleetproof.ValidReceiptID(req.ReceiptId) {
				return ToolResult{}, errors.New("expected a fleet receiptId and optional byte offset and limit")
			}
			if client == nil {
				return ToolResult{}, errors.New("fleet receipt reader unavailable")
			}
			response, err := client.GetFleetReceipt(ctx, connect.NewRequest(&req))
			if err != nil {
				return toolFailure(errors.New("fleet receipt read failed: " + connect.CodeOf(err).String())), nil
			}
			page := response.Msg
			if page.GetReceipt().GetReceiptId() != req.ReceiptId || page.GetOffsetBytes() != req.OffsetBytes ||
				len(page.GetPage()) == 0 || len(page.GetPage()) > fleetproof.ReceiptPageBytes {
				return ToolResult{}, errors.New("invalid fleet receipt page")
			}
			return protoResult(page)
		},
	}, nil
}
