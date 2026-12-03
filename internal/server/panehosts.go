package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// panesRouter answers orrery.v1.Panes by the host that each call names. A call that names the controller's own host
// is served by local. A unary call that names a hosts.toml host is one work item of that host: it runs through the
// Hosts service, fleet, and is answered with the host's Result. A WatchConversation that names a hosts.toml host is one
// Hosts.Watch of that host, and the deltas the host streams are relayed to the client. A call that names no host is
// served by local while no other host is configured, and is invalid_argument once one is. A call that names any other
// host is not_found. List names no host and is served by local.
type panesRouter struct {
	local    panesServer
	hostName string
	// hosts holds the name of each hosts.toml host.
	hosts map[string]bool
	// fleet is orreryd's Hosts client, which the calls of a hosts.toml host go through, or nil, which answers them
	// unavailable.
	fleet fleetv1connect.HostsClient
}

// newPanesRouter returns the path and handler that serve orrery.v1.Panes by host, as panesRouter describes, with local
// serving the controller's own host and each of the hosts.toml hosts named by hosts serving its own. fleet is the Hosts
// client the calls of a hosts.toml host go through. The handler runs under withResponseWriter, so a stream reaches its
// connection.
func newPanesRouter(
	local panesServer, hostName string, hosts []string, fleet fleetv1connect.HostsClient,
	opts ...connect.HandlerOption,
) (string, http.Handler) {
	names := make(map[string]bool, len(hosts))
	for _, host := range hosts {
		names[host] = true
	}
	router := panesRouter{local: local, hostName: hostName, hosts: names, fleet: fleet}
	path, handler := orreryv1connect.NewPanesHandler(router, opts...)
	return path, withResponseWriter(handler)
}

// forwards reports whether a call naming host goes to that host through fleet rather than to local. It fails with
// invalid_argument for a call that names no host while other hosts are configured, and with not_found for a host that
// is not configured.
func (r panesRouter) forwards(host string) (bool, error) {
	switch {
	case host == r.hostName, host == "" && len(r.hosts) == 0:
		return false, nil
	case host == "":
		return false, connectError(routeError{status: http.StatusBadRequest, message: "pane call names no host"})
	case !r.hosts[host]:
		return false, connectError(routeError{status: http.StatusNotFound, message: "no agent for host " + host})
	}
	return true, nil
}

// runOnHost runs work on host through the Hosts service, and returns the Result the host gave it. A refusal of the
// service is returned as it came, and a nil fleet refuses the call as unavailable.
func (r panesRouter) runOnHost(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error) {
	if r.fleet == nil {
		return nil, noFleetError(host)
	}
	resp, err := r.fleet.Call(ctx, connect.NewRequest(&fleetv1.HostsCallRequest{Host: host, Work: work}))
	if err != nil {
		return nil, fmt.Errorf("call on %s: %w", host, err)
	}
	return resp.Msg.GetResult(), nil
}

// queueOnHost queues work in the inbox of host through the Hosts service, and returns the answer of the Send. A refusal
// of the service is returned as it came, and a nil fleet refuses the call as unavailable.
func (r panesRouter) queueOnHost(
	ctx context.Context,
	host string,
	work *fleetv1.Work,
) (*fleetv1.HostsSendResponse, error) {
	if r.fleet == nil {
		return nil, noFleetError(host)
	}
	resp, err := r.fleet.Send(ctx, connect.NewRequest(&fleetv1.HostsSendRequest{Host: host, Work: work}))
	if err != nil {
		return nil, fmt.Errorf("send to %s: %w", host, err)
	}
	return resp.Msg, nil
}

// noFleetError is the error a unary call of host answers with when the controller has no Hosts client to run it through.
func noFleetError(host string) error {
	return errors.Join(connect.NewError(
		connect.CodeUnavailable, errors.New("host "+host+" is unavailable: no fleet client to call it through"),
	))
}

// answerOf returns the answer of a call that ran on a host, from the Result the host gave it: the message that answer
// takes out of the Result when the Result is ok, or else the Connect error that the Result's code and detail name.
func answerOf[Resp any](result *fleetv1.Result, answer func(*fleetv1.Result) *Resp) (*connect.Response[Resp], error) {
	if !result.GetOk() {
		return nil, resultError(result)
	}
	return connect.NewResponse(answer(result)), nil
}

// queuedAnswer returns the answer of a send to a host, from its HostsSendResponse. When the host answered the Work, the
// answer is the Result's, as answerOf gives it. Otherwise it is queued, the empty response with queued true, since the
// Work waits in the host's inbox to land.
func queuedAnswer[Resp any](
	send *fleetv1.HostsSendResponse, answer func(*fleetv1.Result) *Resp, queued *Resp,
) (*connect.Response[Resp], error) {
	if send.GetResult() == nil {
		return connect.NewResponse(queued), nil
	}
	return answerOf(send.GetResult(), answer)
}

// resultError returns the Connect error that a failed Result answers with: the Connect code its result_code names, and its
// detail as the message.
func resultError(result *fleetv1.Result) error {
	return errors.Join(connect.NewError(connectCodeOf(result.GetResultCode()), errors.New(result.GetDetail())))
}

// connectCodeOf returns the Connect code that a failed Result's result_code names. Each Connect code has the result_code
// of the same name, and an interrupted Result is aborted. A result_code that names no Connect code is unknown.
func connectCodeOf(code fleetv1.ResultCode) connect.Code {
	for _, pair := range resultConnectCodePairs() {
		if pair.code == code {
			return pair.want
		}
	}
	return connect.CodeUnknown
}

// resultConnectCodePair pairs a result_code with the Connect code it names.
type resultConnectCodePair struct {
	code fleetv1.ResultCode
	want connect.Code
}

// resultConnectCodePairs returns the pair of each result_code with the Connect code it names, which connectCodeOf looks up.
// An interrupted Result is aborted, as the Connect code aborted names it.
func resultConnectCodePairs() []resultConnectCodePair {
	return []resultConnectCodePair{
		{fleetv1.ResultCode_RESULT_CODE_CANCELED, connect.CodeCanceled},
		{fleetv1.ResultCode_RESULT_CODE_INVALID_ARGUMENT, connect.CodeInvalidArgument},
		{fleetv1.ResultCode_RESULT_CODE_DEADLINE_EXCEEDED, connect.CodeDeadlineExceeded},
		{fleetv1.ResultCode_RESULT_CODE_NOT_FOUND, connect.CodeNotFound},
		{fleetv1.ResultCode_RESULT_CODE_UNIMPLEMENTED, connect.CodeUnimplemented},
		{fleetv1.ResultCode_RESULT_CODE_UNAVAILABLE, connect.CodeUnavailable},
		{fleetv1.ResultCode_RESULT_CODE_ALREADY_EXISTS, connect.CodeAlreadyExists},
		{fleetv1.ResultCode_RESULT_CODE_PERMISSION_DENIED, connect.CodePermissionDenied},
		{fleetv1.ResultCode_RESULT_CODE_RESOURCE_EXHAUSTED, connect.CodeResourceExhausted},
		{fleetv1.ResultCode_RESULT_CODE_FAILED_PRECONDITION, connect.CodeFailedPrecondition},
		{fleetv1.ResultCode_RESULT_CODE_ABORTED, connect.CodeAborted},
		{fleetv1.ResultCode_RESULT_CODE_INTERRUPTED, connect.CodeAborted},
		{fleetv1.ResultCode_RESULT_CODE_OUT_OF_RANGE, connect.CodeOutOfRange},
		{fleetv1.ResultCode_RESULT_CODE_INTERNAL, connect.CodeInternal},
		{fleetv1.ResultCode_RESULT_CODE_DATA_LOSS, connect.CodeDataLoss},
		{fleetv1.ResultCode_RESULT_CODE_UNAUTHENTICATED, connect.CodeUnauthenticated},
	}
}

// List answers Panes.List with the local panes, which name the controller's host.
func (r panesRouter) List(
	ctx context.Context,
	req *connect.Request[v1.PanesListRequest],
) (*connect.Response[v1.PanesListResponse], error) {
	return r.local.List(ctx, req)
}

// Screen answers Panes.Screen, as the router serves the host the request names. A call to a host is one Call of the
// host's inbox.
func (r panesRouter) Screen(
	ctx context.Context,
	req *connect.Request[v1.ScreenRequest],
) (*connect.Response[v1.ScreenResponse], error) {
	forwarded, err := r.forwards(req.Msg.GetHost())
	if err != nil {
		return nil, err
	}
	if !forwarded {
		return r.local.Screen(ctx, req)
	}
	result, err := r.runOnHost(ctx, req.Msg.GetHost(), &fleetv1.Work{Kind: &fleetv1.Work_Screen{Screen: req.Msg}})
	if err != nil {
		return nil, err
	}
	return answerOf(result, (*fleetv1.Result).GetScreen)
}

// Conversation answers Panes.Conversation, as the router serves the host the request names. A call to a host is one
// Call of the host's inbox.
func (r panesRouter) Conversation(
	ctx context.Context,
	req *connect.Request[v1.ConversationRequest],
) (*connect.Response[v1.ConversationResponse], error) {
	forwarded, err := r.forwards(req.Msg.GetHost())
	if err != nil {
		return nil, err
	}
	if !forwarded {
		return r.local.Conversation(ctx, req)
	}
	result, err := r.runOnHost(
		ctx,
		req.Msg.GetHost(),
		&fleetv1.Work{Kind: &fleetv1.Work_Conversation{Conversation: req.Msg}},
	)
	if err != nil {
		return nil, err
	}
	return answerOf(result, (*fleetv1.Result).GetConversation)
}

// SendText answers Panes.SendText, as the router serves the host the request names. A send to a host is one Send of the
// host's inbox, and records no send on this controller.
func (r panesRouter) SendText(
	ctx context.Context,
	req *connect.Request[v1.SendTextRequest],
) (*connect.Response[v1.SendTextResponse], error) {
	forwarded, err := r.forwards(req.Msg.GetHost())
	if err != nil {
		return nil, err
	}
	if !forwarded {
		return r.local.SendText(ctx, req)
	}
	send, err := r.queueOnHost(ctx, req.Msg.GetHost(), &fleetv1.Work{Kind: &fleetv1.Work_SendText{SendText: req.Msg}})
	if err != nil {
		return nil, err
	}
	return queuedAnswer(send, (*fleetv1.Result).GetSendText, &v1.SendTextResponse{Queued: true})
}

// SendKeys answers Panes.SendKeys, as the router serves the host the request names. A send to a host is one Send of the
// host's inbox.
func (r panesRouter) SendKeys(
	ctx context.Context,
	req *connect.Request[v1.SendKeysRequest],
) (*connect.Response[v1.SendKeysResponse], error) {
	forwarded, err := r.forwards(req.Msg.GetHost())
	if err != nil {
		return nil, err
	}
	if !forwarded {
		return r.local.SendKeys(ctx, req)
	}
	send, err := r.queueOnHost(ctx, req.Msg.GetHost(), &fleetv1.Work{Kind: &fleetv1.Work_SendKeys{SendKeys: req.Msg}})
	if err != nil {
		return nil, err
	}
	return queuedAnswer(send, (*fleetv1.Result).GetSendKeys, &v1.SendKeysResponse{Queued: true})
}

// MarkSeen answers Panes.MarkSeen, as the router serves the host the request names. A send to a host is one Send of the
// host's inbox, and marks no seen time on this controller.
func (r panesRouter) MarkSeen(
	ctx context.Context,
	req *connect.Request[v1.MarkSeenRequest],
) (*connect.Response[v1.MarkSeenResponse], error) {
	forwarded, err := r.forwards(req.Msg.GetHost())
	if err != nil {
		return nil, err
	}
	if !forwarded {
		return r.local.MarkSeen(ctx, req)
	}
	send, err := r.queueOnHost(ctx, req.Msg.GetHost(), &fleetv1.Work{Kind: &fleetv1.Work_MarkSeen{MarkSeen: req.Msg}})
	if err != nil {
		return nil, err
	}
	return queuedAnswer(send, (*fleetv1.Result).GetMarkSeen, &v1.MarkSeenResponse{Queued: true})
}

// PullQueued answers Panes.PullQueued, as the router serves the host the request names. A call to a host is one Call of
// the host's inbox.
func (r panesRouter) PullQueued(
	ctx context.Context,
	req *connect.Request[v1.PullQueuedRequest],
) (*connect.Response[v1.PullQueuedResponse], error) {
	forwarded, err := r.forwards(req.Msg.GetHost())
	if err != nil {
		return nil, err
	}
	if !forwarded {
		return r.local.PullQueued(ctx, req)
	}
	result, err := r.runOnHost(
		ctx,
		req.Msg.GetHost(),
		&fleetv1.Work{Kind: &fleetv1.Work_PullQueued{PullQueued: req.Msg}},
	)
	if err != nil {
		return nil, err
	}
	return answerOf(result, (*fleetv1.Result).GetPullQueued)
}

// Rename answers Panes.Rename, as the router serves the host the request names. A send to a host is one Send of the
// host's inbox.
func (r panesRouter) Rename(
	ctx context.Context,
	req *connect.Request[v1.PanesRenameRequest],
) (*connect.Response[v1.PanesRenameResponse], error) {
	forwarded, err := r.forwards(req.Msg.GetHost())
	if err != nil {
		return nil, err
	}
	if !forwarded {
		return r.local.Rename(ctx, req)
	}
	send, err := r.queueOnHost(ctx, req.Msg.GetHost(), &fleetv1.Work{Kind: &fleetv1.Work_Rename{Rename: req.Msg}})
	if err != nil {
		return nil, err
	}
	return queuedAnswer(send, (*fleetv1.Result).GetRename, &v1.PanesRenameResponse{Queued: true})
}

// Older answers Panes.Older, as the router serves the host the request names. A call to a host is one Call of the
// host's inbox.
func (r panesRouter) Older(
	ctx context.Context,
	req *connect.Request[v1.OlderRequest],
) (*connect.Response[v1.OlderResponse], error) {
	forwarded, err := r.forwards(req.Msg.GetHost())
	if err != nil {
		return nil, err
	}
	if !forwarded {
		return r.local.older(ctx, req)
	}
	result, err := r.runOnHost(
		ctx,
		req.Msg.GetHost(),
		&fleetv1.Work{Kind: &fleetv1.Work_Older{Older: req.Msg}},
	)
	if err != nil {
		return nil, err
	}
	return answerOf(result, (*fleetv1.Result).GetOlder)
}

// WatchConversation answers Panes.WatchConversation, as the router serves the host the request names. A watch of a
// hosts.toml host is one Hosts.Watch on fleet, and each delta the host streams is relayed to the client as relayDeltas
// sends it. The relay ends with the host's stream, with a send that fails, or with serve's shutdown. Then the
// Hosts.Watch call is cancelled, so the host's next push is refused and its watch ends. A refusal of Hosts.Watch is
// answered as it came, and a nil fleet answers unavailable.
func (r panesRouter) WatchConversation(
	ctx context.Context,
	req *connect.Request[v1.WatchConversationRequest],
	stream *connect.ServerStream[v1.WatchConversationResponse],
) error {
	forwarded, err := r.forwards(req.Msg.GetHost())
	if err != nil {
		return err
	}
	if !forwarded {
		return r.local.WatchConversation(ctx, req, stream)
	}
	host := req.Msg.GetHost()
	if r.fleet == nil {
		return noFleetError(host)
	}
	upstreamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	upstream, err := r.fleet.Watch(upstreamCtx, connect.NewRequest(&fleetv1.HostsWatchRequest{
		Host: host, Request: req.Msg,
	}))
	if err != nil {
		return errors.Join(err)
	}
	go func() {
		select {
		case <-r.local.shutdown:
			cancel()
		case <-upstreamCtx.Done():
		}
	}()
	relayed := r.relayDeltas(ctx, host, upstream, stream)
	if stopping(r.local.shutdown) {
		relayed = shutdownError()
	}
	return endWithin(ctx, errors.Join(relayed, upstream.Close()), r.local.sendTimeout, r.local.shutdown)
}

// relayDeltas sends each delta of upstream on stream, bounded as the local stream's sends are. A delta whose state
// carries the pane gets the pane's host, named host as Panes.List names it, and its put_off from this controller's
// store, which the host does not hold. It returns the error that ended the send or the upstream, and nil when upstream
// ended without one.
func (r panesRouter) relayDeltas(
	ctx context.Context,
	host string,
	upstream *connect.ServerStreamForClient[fleetv1.HostsWatchResponse],
	stream *connect.ServerStream[v1.WatchConversationResponse],
) error {
	for upstream.Receive() {
		msg := upstream.Msg().GetDelta()
		if pane := msg.GetState().GetPane(); pane != nil {
			pane.Host = host
			if err := markPanePutOff(ctx, r.local.reader, []*v1.Pane{pane}); err != nil {
				return fmt.Errorf("relay conversation delta: %w", err)
			}
		}
		if err := sendWithin(ctx, r.local.sendTimeout, r.local.shutdown, stream, msg); err != nil {
			return fmt.Errorf("relay conversation delta: %w", err)
		}
	}
	return errors.Join(upstream.Err())
}
