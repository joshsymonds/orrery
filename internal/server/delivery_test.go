package server_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/server"
)

type deliveryDaemon struct{}

func (deliveryDaemon) Get(
	_ context.Context, req *connect.Request[v1.DeliveryGetRequest],
) (*connect.Response[v1.DeliveryGetResponse], error) {
	if req.Header().Get(protocol.HeaderSession) != "" || req.Msg.GetDesign() != "search" {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("unexpected read or caller"))
	}
	return connect.NewResponse(&v1.DeliveryGetResponse{Record: &v1.DeliveryRecord{
		Design: "search", Contract: "index", Version: 4, Plan: &v1.DeliveryPlan{Revision: 7},
	}}), nil
}

func (deliveryDaemon) Decide(
	_ context.Context, req *connect.Request[v1.DeliveryDecideRequest],
) (*connect.Response[v1.DeliveryDecideResponse], error) {
	msg := req.Msg
	if msg.GetContract() != "index" || msg.GetVersion() != 4 || msg.GetPlan() != 7 || msg.GetReason() == "" ||
		req.Header().
			Get(protocol.HeaderOwnerLogin) !=
			allowedLogin || req.Header().Get(clientinbox.HeaderDevice) != "desk" ||
		req.Header().Get(protocol.HeaderSession) != "" || req.Header().Get(protocol.HeaderTmux) != "" {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("wrong proposal or spoofed caller"))
	}
	if msg.GetAction() != "begin" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("no decision pending"))
	}
	return connect.NewResponse(&v1.DeliveryDecideResponse{Record: &v1.DeliveryRecord{
		Contract: "index", State: "active", Plan: &v1.DeliveryPlan{Revision: 7, Changes: []*v1.DeliveryChange{
			{
				Id:    "reader",
				After: []*v1.DeliveryDependency{{Change: "interfaces", Reason: "Consumes the shared interface"}},
			},
			{Id: "interfaces"},
			{
				Id:    "writer",
				After: []*v1.DeliveryDependency{{Change: "interfaces", Reason: "Consumes the shared interface"}},
			},
		}},
	}}), nil
}

func TestDeliveryPublicForwardsOwnerAndBeginsOnlyDisplayedPlan(t *testing.T) {
	ctx := t.Context()
	handler, err := server.New(server.Config{
		Logins: []string{
			allowedLogin,
		},
		Tmux:             newTmuxClient(t),
		Push:             newPushStore(t),
		DeliveryCommands: deliveryDaemon{},
		Devices: fakeDevices{
			"desk":  {ID: "desk", User: allowedLogin},
			"other": {ID: "other", User: "another"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client := orreryv1connect.NewDeliveryClient(magnumHTTPClient(), srv.URL)
	read := connect.NewRequest(&v1.DeliveryGetRequest{Design: "search"})
	read.Header().Set(clientinbox.HeaderDevice, "desk")
	read.Header().Set(protocol.HeaderSession, "foreign")
	got, err := client.Get(ctx, read)
	if err != nil || got.Msg.GetRecord().GetContract() != "index" {
		t.Fatalf("get: %v, %v", got, err)
	}
	decision := connect.NewRequest(&v1.DeliveryDecideRequest{
		Contract: "index", Version: 4, Plan: 7, Action: "reject", Reason: "Keep the original target.",
	})
	decision.Header().Set(clientinbox.HeaderDevice, "other")
	if _, err = client.Decide(ctx, decision); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("another login's device: %v", err)
	}
	decision.Header().Set(protocol.HeaderOwnerLogin, "forged")
	decision.Header().Set(clientinbox.HeaderDevice, "desk")
	decision.Header().Set(protocol.HeaderSession, "foreign")
	decision.Header().Set(protocol.HeaderTmux, "foreign")
	if _, err = client.Decide(ctx, decision); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("decision: %v, want daemon's precondition", err)
	}
	designs := orreryv1connect.NewDesignsClient(magnumHTTPClient(), srv.URL)
	for _, stale := range []*v1.DesignsBeginRequest{
		{Id: "search"}, {Id: "search", Version: 3, Plan: 7}, {Id: "search", Version: 4, Plan: 6},
	} {
		req := connect.NewRequest(stale)
		req.Header().Set(clientinbox.HeaderDevice, "desk")
		if _, err = designs.Begin(ctx, req); connect.CodeOf(err) != connect.CodeAborted {
			t.Fatalf("begin %v: %v, want moved proposal", stale, err)
		}
	}
	begin := connect.NewRequest(&v1.DesignsBeginRequest{Id: "search", Version: 4, Plan: 7})
	begin.Header().Set(protocol.HeaderOwnerLogin, "forged")
	begin.Header().Set(clientinbox.HeaderDevice, "desk")
	begin.Header().Set(protocol.HeaderSession, "foreign")
	started, err := designs.Begin(ctx, begin)
	if err != nil || !slices.Equal(started.Msg.GetEpics(), []string{"interfaces", "reader", "writer"}) {
		t.Fatalf("begin: %v, %v", started, err)
	}
}
