package enginehost

import (
	"bytes"
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

type accessReader struct {
	ids []string
}

func (reader *accessReader) Latest(context.Context) (fleetproof.Receipt, error) {
	return fleetproof.Receipt{}, errors.New("unexpected latest")
}

func (reader *accessReader) ByID(_ context.Context, id string) (fleetproof.Receipt, error) {
	reader.ids = append(reader.ids, id)
	switch id {
	case "missing":
		return fleetproof.Receipt{}, fleetproof.ErrAbsent
	case "broken":
		return fleetproof.Receipt{}, errors.New("private /controller/path")
	case "mismatch":
		return fleetproof.Receipt{Ref: &v1.FleetReceiptRef{ReceiptId: "other"}, Bytes: []byte("denied")}, nil
	default:
		return fleetproof.Receipt{
			Ref:   &v1.FleetReceiptRef{ReceiptId: id},
			Bytes: bytes.Repeat([]byte("a"), fleetproof.ReceiptPageBytes+1),
		}, nil
	}
}

func TestFleetR12_ReceiptAccess(t *testing.T) {
	t.Parallel()
	type authenticated struct{}
	ctx := t.Context()
	allowed := context.WithValue(ctx, authenticated{}, "session")
	reader := &accessReader{}
	service := FleetReceiptService{Reader: reader}
	call := func(caller context.Context, id string, offset uint64, want connect.Code) *v1.GetFleetReceiptResponse {
		t.Helper()
		req := connect.NewRequest(
			&v1.GetFleetReceiptRequest{ReceiptId: id, OffsetBytes: offset, LimitBytes: math.MaxUint32},
		)
		req.Header().Set(protocol.HeaderSession, "session")
		resp, err := service.GetFleetReceipt(caller, req)
		if want == 0 {
			if err != nil {
				t.Fatal(err)
			}
			return resp.Msg
		}
		if connect.CodeOf(err) != want || strings.Contains(err.Error(), "/controller") || resp != nil {
			t.Fatalf("%q: got %v %v, want %s", id, resp, err, want)
		}
		return nil
	}
	call(allowed, "a", 0, connect.CodePermissionDenied)
	service.Authorize = func(ctx context.Context, id string) bool {
		return ctx.Value(authenticated{}) == "session" && id != "other"
	}
	call(ctx, "a", 0, connect.CodePermissionDenied)
	call(allowed, "other", 0, connect.CodePermissionDenied)
	call(allowed, "../outside", 0, connect.CodeInvalidArgument)
	if len(reader.ids) != 0 {
		t.Fatalf("read before authorization: %v", reader.ids)
	}
	first := call(allowed, "a", 0, 0)
	if first.Receipt.ReceiptId != "a" || len(first.Page) != fleetproof.ReceiptPageBytes ||
		first.GetNextOffsetBytes() != fleetproof.ReceiptPageBytes {
		t.Fatal("wrong identity or unbounded page")
	}
	call(ctx, "a", first.GetNextOffsetBytes(), connect.CodePermissionDenied)
	if len(reader.ids) != 1 || reader.ids[0] != "a" {
		t.Fatalf("unapproved continuation: %v", reader.ids)
	}
	call(allowed, "a", math.MaxUint64, connect.CodeOutOfRange)
	call(allowed, "missing", 0, connect.CodeNotFound)
	call(allowed, "broken", 0, connect.CodeDataLoss)
	call(allowed, "mismatch", 0, connect.CodeDataLoss)
}
