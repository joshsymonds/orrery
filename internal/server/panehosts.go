package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/clientsend"
	"github.com/joshsymonds/vada/internal/fleetctl"
	enginev1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	enginev1connect "github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	fleetv1connect "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1/fleetv1connect"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	vadav1connect "github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/store"
)

// panesRouter answers vada.v1.Panes by the host that each call names. Every call goes to its host through the Hosts
// service, fleet: a unary call is one Call of the host's inbox, a send is one Send, and a WatchConversation is one
// Hosts.Watch whose deltas are relayed to the client. The controller's own panes are a host's too, under its one name,
// so no call is served here. A call that names no host is invalid_argument, and one that names a host no one lists is
// not_found. List names no host: it lists each host's panes from the report that the host last stored. SendText and
// SendKeys are refused: a send goes through Inbox.Send, and each host's node types the send's Work from its own inbox.
type panesRouter struct {
	threads enginev1connect.ServiceThreadsClient
	// reader holds the stored reports that List lists the hosts' panes from, and the put offs of the panes.
	reader *store.Reader
	now    func() time.Time
	// listed holds the Vada name of each host that List lists, the controller's first, then each hosts.toml host in
	// file order.
	listed []string
	// names holds the name of each host that a call may name: the controller's, and each hosts.toml host.
	names map[string]bool
	// fleet is vadad's Hosts client, which every call goes through, or nil, which answers them unavailable.
	fleet fleetv1connect.HostsClient
	// sendTimeout bounds each relayed send of a WatchConversation stream, and shutdown ends the streams when it closes.
	sendTimeout time.Duration
	shutdown    <-chan struct{}
}

// newPanesRouter returns the path and handler that serve vada.v1.Panes by host, as panesRouter describes, for the
// controller named hostName and the hosts.toml hosts named by hosts. reader and now serve List, and fleet carries each
// call. A relayed send is bounded by sendTimeout, and the streams end when shutdown closes. The handler runs under
// withResponseWriter, so a stream reaches its connection.
func newPanesRouter(
	reader *store.Reader,
	threads enginev1connect.ServiceThreadsClient,
	now func() time.Time,
	hostName string,
	hosts []string,
	fleet fleetv1connect.HostsClient,
	sendTimeout time.Duration,
	shutdown <-chan struct{},
	opts ...connect.HandlerOption,
) (string, http.Handler) {
	names := make(map[string]bool, len(hosts)+1)
	names[hostName] = true
	for _, host := range hosts {
		names[host] = true
	}
	listed := append([]string{hostName}, hosts...)
	router := panesRouter{
		reader: reader, threads: threads, now: now, listed: listed, names: names, fleet: fleet,
		sendTimeout: sendTimeout, shutdown: shutdown,
	}
	path, handler := vadav1connect.NewPanesHandler(router, opts...)
	return path, withResponseWriter(handler)
}

// checkHost returns the error of a call that names host: invalid_argument when it names no host, and not_found when no
// host of the controller's is named host.
func (r panesRouter) checkHost(host string) error {
	switch {
	case host == "":
		return connectError(routeError{status: http.StatusBadRequest, message: "pane call names no host"})
	case !r.names[host]:
		return connectError(routeError{status: http.StatusNotFound, message: "no agent for host " + host})
	}
	return nil
}

// runOnHost runs work on host through the Hosts service, fleet, and returns the Result the host gave it. A refusal of the
// service is returned as it came, and a nil fleet refuses the call as unavailable.
func runOnHost(
	ctx context.Context,
	fleet fleetv1connect.HostsClient,
	host string,
	work *fleetv1.Work,
) (*fleetv1.Result, error) {
	if fleet == nil {
		return nil, noFleetError(host)
	}
	resp, err := fleet.Call(ctx, connect.NewRequest(&fleetv1.HostsCallRequest{Host: host, Work: work}))
	if err != nil {
		return nil, fmt.Errorf("call on %s: %w", host, err)
	}
	return resp.Msg.GetResult(), nil
}

// queueOnHost queues work in the inbox of host through the Hosts service, fleet, and returns the answer of the Send. A
// refusal of the service is returned as it came, and a nil fleet refuses the call as unavailable.
func queueOnHost(
	ctx context.Context,
	fleet fleetv1connect.HostsClient,
	host string,
	work *fleetv1.Work,
) (*fleetv1.HostsSendResponse, error) {
	if fleet == nil {
		return nil, noFleetError(host)
	}
	resp, err := fleet.Send(ctx, connect.NewRequest(&fleetv1.HostsSendRequest{Host: host, Work: work}))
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

// resultError returns the Connect error that a failed Result answers with, as clientsend.ResultError gives it.
func resultError(result *fleetv1.Result) error {
	return errors.Join(clientsend.ResultError(result))
}

// List answers Panes.List with the panes each host reported, the controller's first under its one name and then each
// hosts.toml host's, as reportedPanes gives them. Each pane's put_off is read from this controller's store. No host is
// asked, and serve lists no tmux of its own.
func (r panesRouter) List(
	ctx context.Context,
	_ *connect.Request[v1.PanesListRequest],
) (*connect.Response[v1.PanesListResponse], error) {
	panes, err := reportedPanes(ctx, r.reader, r.now(), r.listed)
	if err != nil {
		return nil, connectError(err)
	}
	if markErr := markPanePutOff(ctx, r.reader, panes); markErr != nil {
		return nil, markErr
	}
	var keys map[string]string
	if r.threads != nil && len(panes) > 0 {
		projection, readErr := r.threads.Project(ctx, connect.NewRequest(&enginev1.ProjectRequest{PanesOnly: true}))
		if readErr == nil {
			keys = projection.Msg.PaneRepositories
		}
	}
	for _, pane := range panes {
		pane.RepositoryId = keys[pane.Host+"\x00"+pane.Cwd]
	}
	return connect.NewResponse(&v1.PanesListResponse{Panes: panes}), nil
}

// reportedPanes returns the panes of each of hosts, in order, from the heartbeat each host last stored. A host with no
// stored report lists none. Each pane names its host. A host heard within fleetctl.OfflineAfter of now lists its panes as
// it reported them. An offline host lists each of them unreachable, with every other field kept. No host is asked.
func reportedPanes(ctx context.Context, reader *store.Reader, now time.Time, hosts []string) ([]*v1.Pane, error) {
	reports, err := hostReports(ctx, reader)
	if err != nil {
		return nil, err
	}
	panes := make([]*v1.Pane, 0, len(hosts))
	for _, host := range hosts {
		report, ok := reports[host]
		if !ok {
			continue
		}
		online := fleetctl.Online(report.heard, now)
		for _, entry := range report.heartbeat.GetPanes() {
			pane := entry.GetPane()
			if pane == nil {
				continue
			}
			pane.Host = host
			pane.Unreachable = !online
			panes = append(panes, pane)
		}
	}
	return panes, nil
}

// Screen answers Panes.Screen, as the router serves the host the request names. A call to a host is one Call of the
// host's inbox.
func (r panesRouter) Screen(
	ctx context.Context,
	req *connect.Request[v1.ScreenRequest],
) (*connect.Response[v1.ScreenResponse], error) {
	if err := r.checkHost(req.Msg.GetHost()); err != nil {
		return nil, err
	}
	result, err := runOnHost(
		ctx,
		r.fleet,
		req.Msg.GetHost(),
		&fleetv1.Work{Kind: &fleetv1.Work_Screen{Screen: req.Msg}},
	)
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
	if err := r.checkHost(req.Msg.GetHost()); err != nil {
		return nil, err
	}
	result, err := runOnHost(
		ctx,
		r.fleet,
		req.Msg.GetHost(),
		&fleetv1.Work{Kind: &fleetv1.Work_Conversation{Conversation: req.Msg}},
	)
	if err != nil {
		return nil, err
	}
	return answerOf(result, (*fleetv1.Result).GetConversation)
}

// SendText answers Panes.SendText with unimplemented, since serve forwards no send: a send goes through Inbox.Send. Each
// host's node still types the send_text Work that Inbox.Send queues for it.
func (r panesRouter) SendText(
	_ context.Context,
	_ *connect.Request[v1.SendTextRequest],
) (*connect.Response[v1.SendTextResponse], error) {
	return nil, sendRefusal("Panes.SendText")
}

// SendKeys answers Panes.SendKeys with unimplemented, since serve forwards no send: a send goes through Inbox.Send. Each
// host's node still types the send_keys Work that Inbox.Send queues for it.
func (r panesRouter) SendKeys(
	_ context.Context,
	_ *connect.Request[v1.SendKeysRequest],
) (*connect.Response[v1.SendKeysResponse], error) {
	return nil, sendRefusal("Panes.SendKeys")
}

// sendRefusal returns the error that a refused send answers with: unimplemented, and a message that names Inbox.Send as
// the way to send, for the call that serve refuses.
func sendRefusal(call string) *connect.Error {
	return connect.NewError(connect.CodeUnimplemented, errors.New(call+" is not served; send through Inbox.Send"))
}

// MarkSeen answers Panes.MarkSeen, as the router serves the host the request names. A send to a host is one Send of the
// host's inbox, and marks no seen time on this controller.
func (r panesRouter) MarkSeen(
	ctx context.Context,
	req *connect.Request[v1.MarkSeenRequest],
) (*connect.Response[v1.MarkSeenResponse], error) {
	if err := r.checkHost(req.Msg.GetHost()); err != nil {
		return nil, err
	}
	if req.Msg.Live != nil {
		if err := validateLiveRead(req.Msg); err != nil {
			return nil, err
		}
	}
	send, err := queueOnHost(
		ctx,
		r.fleet,
		req.Msg.GetHost(),
		&fleetv1.Work{Kind: &fleetv1.Work_MarkSeen{MarkSeen: req.Msg}},
	)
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
	if err := r.checkHost(req.Msg.GetHost()); err != nil {
		return nil, err
	}
	result, err := runOnHost(
		ctx,
		r.fleet,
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
	if err := r.checkHost(req.Msg.GetHost()); err != nil {
		return nil, err
	}
	send, err := queueOnHost(
		ctx,
		r.fleet,
		req.Msg.GetHost(),
		&fleetv1.Work{Kind: &fleetv1.Work_Rename{Rename: req.Msg}},
	)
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
	if err := r.checkHost(req.Msg.GetHost()); err != nil {
		return nil, err
	}
	result, err := runOnHost(
		ctx,
		r.fleet,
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
	if err := r.checkHost(req.Msg.GetHost()); err != nil {
		return err
	}
	host := req.Msg.GetHost()
	if r.fleet == nil {
		return noFleetError(host)
	}
	upstreamCtx, cancel := relayContext(ctx, r.shutdown)
	defer cancel()
	upstream, err := r.fleet.Watch(upstreamCtx, connect.NewRequest(&fleetv1.HostsWatchRequest{
		Host: host, Request: req.Msg,
	}))
	if err != nil {
		return endRelay(ctx, err, r.sendTimeout, r.shutdown)
	}
	relayed := r.relayDeltas(upstreamCtx, host, upstream, stream)
	cancel()
	return endRelay(ctx, errors.Join(relayed, upstream.Close()), r.sendTimeout, r.shutdown)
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
			if err := markPanePutOff(ctx, r.reader, []*v1.Pane{pane}); err != nil {
				return fmt.Errorf("relay conversation delta: %w", err)
			}
		}
		if err := sendWithin(ctx, r.sendTimeout, r.shutdown, stream.Send, msg); err != nil {
			return fmt.Errorf("relay conversation delta: %w", err)
		}
	}
	return errors.Join(upstream.Err())
}
