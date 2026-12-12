package main

import (
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

func TestDeliveryGetAndBeginUseTheSameStage(t *testing.T) {
	t.Parallel()
	st, getenv := openCallerWiringStore(t)
	proposeWiringContract(t, st)
	host := new(sessionHost)
	service := host.wireStage(st, nil, nil, getenv, nil, "controller", nil)
	contracts := contractsOf(st, nil, "controller", service)
	server := httptest.NewServer(enginehost.NewHandler(enginehost.ServeConfig{
		Contracts: contracts, Delivery: st, Stage: host.stage,
	}))
	t.Cleanup(server.Close)
	client := orreryv1connect.NewDeliveryClient(server.Client(), server.URL)
	reply, err := client.Get(t.Context(), connect.NewRequest(&v1.DeliveryGetRequest{Contract: contractWiringID}))
	if err != nil {
		t.Fatal(err)
	}
	items := reply.Msg.GetRecord().GetOpenItems()
	if len(items) != 1 || items[0].GetKind() != "discovery" || items[0].GetRef() != "discovery" ||
		items[0].GetText() == "" {
		t.Fatalf("stage exceptions: %v", items)
	}
	open, err := contracts.AcceptCheck(t.Context(), contractWiringID, []string{items[0].GetRef()})
	if err != nil || !open.Discovery || open.Design != contractWiringID {
		t.Fatalf("accept listed exception: %+v, %v", open, err)
	}
}
