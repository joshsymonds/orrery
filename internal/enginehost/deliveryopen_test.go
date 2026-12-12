package enginehost

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestDeliverySnapshotNeverReadsLiveStageItems(t *testing.T) {
	t.Parallel()
	cfg := &Contracts{AcceptOpenItems: func(context.Context, string) ([]store.ContractLeft, error) {
		return nil, errors.New("looked up live stage items for a frozen snapshot")
	}}
	service := &deliveryService{contracts: &contractService{contracts: cfg}}
	key := &v1.DeliveryGetRequest{Contract: epicServiceID, Snapshot: "judgment-fingerprint"}
	record := &v1.DeliveryRecord{Contract: epicServiceID}
	if err := service.attachOpenItems(t.Context(), key, record); err != nil || len(record.GetOpenItems()) != 0 {
		t.Fatalf("snapshot: %v, %v", record.GetOpenItems(), err)
	}
}

func TestDeliveryGetShowsStageExceptionsOnlyForCurrentUnstartedWork(t *testing.T) {
	fx := newDeliveryFixture(t, false)
	ctx := t.Context()
	cfg := contractTestContracts(fx.store)
	cfg.AcceptOpenItems = func(_ context.Context, id string) ([]store.ContractLeft, error) {
		if id != epicServiceID {
			return nil, errors.New("wrong agreement for stage lookup")
		}
		return []store.ContractLeft{{Kind: "item", Ref: "S1", Text: "An interrupted transfer can lose data."}}, nil
	}
	server := httptest.NewServer(NewHandler(ServeConfig{Delivery: fx.store, Contracts: cfg}))
	t.Cleanup(server.Close)
	client := orreryv1connect.NewDeliveryClient(server.Client(), server.URL)
	get := func(key *v1.DeliveryGetRequest) []*v1.ContractLeft {
		t.Helper()
		reply, err := client.Get(ctx, connect.NewRequest(key))
		if err != nil {
			t.Fatal(err)
		}
		return reply.Msg.GetRecord().GetOpenItems()
	}
	want := &v1.ContractLeft{Kind: "item", Ref: "S1", Text: "An interrupted transfer can lose data."}
	if got := get(&v1.DeliveryGetRequest{Design: deliveryDesign}); len(got) != 1 || !proto.Equal(got[0], want) {
		t.Fatalf("before Plan: %v", got)
	}
	begin := fx.plan(t)
	if got := get(
		&v1.DeliveryGetRequest{Change: fx.proposal.Proposed.Changes[0].Id},
	); len(got) != 1 ||
		!proto.Equal(got[0], want) {
		t.Fatalf("proposed Plan: %v", got)
	}
	for _, key := range []*v1.DeliveryGetRequest{{Contract: epicServiceID, Plan: 1}, {Contract: epicServiceID, Version: 1}} {
		if got := get(key); len(got) != 0 {
			t.Fatalf("pinned snapshot %v borrowed live exceptions: %v", key, got)
		}
	}
	if _, err := fx.owner.Decide(ctx, connect.NewRequest(begin)); err != nil {
		t.Fatal(err)
	}
	if got := get(&v1.DeliveryGetRequest{Contract: epicServiceID}); len(got) != 0 {
		t.Fatalf("running Plan still shows initial approval items: %v", got)
	}
}
