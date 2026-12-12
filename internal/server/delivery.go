package server

import (
	"context"
	"net/http"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/rpcretry"
)

// deliveryServer forwards only the message and, for a decision, the public guard's login and device.
// A browser cannot forward a session, pane or host header to act as a model.
type deliveryServer struct {
	client  orreryv1connect.DeliveryClient
	timeout time.Duration
}

func (d deliveryServer) Get(
	ctx context.Context, req *connect.Request[v1.DeliveryGetRequest],
) (*connect.Response[v1.DeliveryGetResponse], error) {
	var reply *connect.Response[v1.DeliveryGetResponse]
	err := d.forward(ctx, func(ctx context.Context) error {
		var err error
		reply, err = d.client.Get(ctx, connect.NewRequest(req.Msg))
		return wrapEngine("get delivery", err)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(reply.Msg), nil
}

func (d deliveryServer) Decide(
	ctx context.Context, req *connect.Request[v1.DeliveryDecideRequest],
) (*connect.Response[v1.DeliveryDecideResponse], error) {
	return d.decide(ctx, req.Msg, req.Header())
}

func (d deliveryServer) decide(
	ctx context.Context,
	msg *v1.DeliveryDecideRequest,
	guard http.Header,
) (*connect.Response[v1.DeliveryDecideResponse], error) {
	var reply *connect.Response[v1.DeliveryDecideResponse]
	err := d.forward(ctx, func(ctx context.Context) error {
		forward := connect.NewRequest(msg)
		forward.Header().Set(protocol.HeaderOwnerLogin, guard.Get(HeaderLogin))
		forward.Header().Set(clientinbox.HeaderDevice, guard.Get(clientinbox.HeaderDevice))
		var err error
		reply, err = d.client.Decide(ctx, forward)
		return wrapEngine("decide delivery", err)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(reply.Msg), nil
}

func (d deliveryServer) forward(ctx context.Context, call func(context.Context) error) error {
	if d.client == nil {
		return listError(connect.CodeUnavailable, "delivery service unavailable")
	}
	if d.timeout == 0 {
		d.timeout = defaultControlTimeout
	}
	if err := retryUnder(ctx, rpcretry.SystemClock{}, d.timeout, rpcretry.NeverConnected, call); err != nil {
		return translateError(err)
	}
	return nil
}
