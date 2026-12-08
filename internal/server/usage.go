package server

import (
	"context"
	"errors"
	"net/http"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

// usageUnavailable is the fixed message for a usage read when serve has no ledger reader.
const usageUnavailable = "usage ledger unavailable"

// usageServer answers orrery.v1.Usage from the ledger reader. A nil ledger answers each read unavailable.
type usageServer struct {
	orreryv1connect.UnimplementedUsageHandler
	ledger   *ledger.Reader
	sessions *store.Reader
}

// usageOwners reads from the store the accounts a request can name, as accountOwners does, and answers the error a
// usage read returns when that read fails: unavailable when the store is, and internal otherwise.
func usageOwners(ctx context.Context, sessions *store.Reader) (ledger.AccountMap, error) {
	owners, err := accountOwners(ctx, sessions)
	if errors.Is(err, store.ErrUnavailable) {
		return ledger.AccountMap{}, listError(connect.CodeUnavailable, "store unavailable")
	}
	if err != nil {
		return ledger.AccountMap{}, listError(connect.CodeInternal, "read accounts")
	}
	return owners, nil
}

// FieldTotals answers unimplemented until magnum-server fills it in. usageServer embeds the generated unimplemented
// handler, so this answer replaces only FieldTotals'.
func (usageServer) FieldTotals(
	_ context.Context,
	_ *connect.Request[orreryv1.UsageFieldTotalsRequest],
) (*connect.Response[orreryv1.UsageFieldTotalsResponse], error) {
	return nil, magnumUnfilled("Usage.FieldTotals", magnumServerEpic)
}

// newUsageHandler returns the path and handler of the Usage service, reading the ledger from ledger and the sessions
// from sessions, as usageServer does. Each request reads at most maxControlBody bytes.
func newUsageHandler(
	ledger *ledger.Reader,
	sessions *store.Reader,
	opts ...connect.HandlerOption,
) (string, http.Handler) {
	options := append([]connect.HandlerOption{connect.WithReadMaxBytes(maxControlBody)}, opts...)
	return orreryv1connect.NewUsageHandler(usageServer{ledger: ledger, sessions: sessions}, options...)
}
