package server

import (
	"context"
	"net/http"
	"path/filepath"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/accountroute"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/store"
)

// pinsReadMessage is the internal message of a pin listing the store fails to read.
const pinsReadMessage = "read pins"

// pinsServer answers orrery.v1.Pins. List reads the store reader, and counts each pin's conversations on host, the
// serving host, with accountroute.Resolve; a nil reader answers it unavailable. Put and Remove forward to commands
// with no caller headers, so orreryd records the owner as the one who made each change; a nil commands answers them
// unavailable. Each forwarded call runs under timeout and is retried only while rpcretry.NeverConnected accepts its
// error. Put answers the pin as orreryd stored it, with its conversations counted from the store after the write. The
// rpc Resolve is not served yet, so the embedded Unimplemented handler answers it CodeUnimplemented, naming the rpc.
type pinsServer struct {
	orreryv1connect.UnimplementedPinsHandler
	reader   *store.Reader
	host     string
	commands enginev1connect.AccountsClient
	timeout  time.Duration
	clock    rpcretry.Clock
}

// List answers every pin, ordered by directory, with the conversations each holds, and the conversations the default
// account holds.
func (p pinsServer) List(
	ctx context.Context,
	_ *connect.Request[orreryv1.PinsListRequest],
) (*connect.Response[orreryv1.PinsListResponse], error) {
	if p.reader == nil {
		return nil, listError(connect.CodeUnavailable, accountStoreUnavailable)
	}
	snap, err := p.reader.PinsSnapshot(ctx, p.host)
	if err != nil {
		return nil, accountReadError(err, pinsReadMessage)
	}
	counts := countConversations(snap)
	pins := make([]*orreryv1.Pin, 0, len(snap.Pins))
	for _, pin := range snap.Pins {
		pins = append(pins, pinOfCounted(pin, counts.byPin[pin.Dir]))
	}
	return connect.NewResponse(&orreryv1.PinsListResponse{
		Pins:                 pins,
		DefaultConversations: counts.defaults,
	}), nil
}

// Put forwards the pin to orreryd, and answers the pin as orreryd stored it, with the conversations the store holds
// for it now.
func (p pinsServer) Put(
	ctx context.Context,
	req *connect.Request[orreryv1.PinsPutRequest],
) (*connect.Response[orreryv1.PinsPutResponse], error) {
	reply, err := forwardAccount(
		ctx,
		p.commands,
		p.timeout,
		p.clock,
		"put pin",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.PutPinResponse], error) {
			return c.PutPin(ctx, connect.NewRequest(&enginev1.PutPinRequest{
				Dir:     req.Msg.GetDir(),
				Account: req.Msg.GetAccount(),
				From:    req.Msg.GetFrom(),
			}))
		},
	)
	if err != nil {
		return nil, err
	}
	stored := reply.Msg.GetPin()
	conversations, err := p.conversationsOf(ctx, stored.GetDir())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.PinsPutResponse{
		Pin: pinOfCounted(accountroute.Pin{
			Dir: stored.GetDir(), Account: stored.GetAccount(), Created: stored.GetCreated(),
		}, conversations),
	}), nil
}

// Remove forwards the removal of the pin on the directory to orreryd.
func (p pinsServer) Remove(
	ctx context.Context,
	req *connect.Request[orreryv1.PinsRemoveRequest],
) (*connect.Response[orreryv1.PinsRemoveResponse], error) {
	_, err := forwardAccount(
		ctx,
		p.commands,
		p.timeout,
		p.clock,
		"remove pin",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.RemovePinResponse], error) {
			return c.RemovePin(ctx, connect.NewRequest(&enginev1.RemovePinRequest{Dir: req.Msg.GetDir()}))
		},
	)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.PinsRemoveResponse{}), nil
}

// conversationsOf returns the conversations on the serving host that the store holds for the pin on dir, which is zero
// when no pin holds them now.
func (p pinsServer) conversationsOf(ctx context.Context, dir string) (int64, error) {
	if p.reader == nil {
		return 0, listError(connect.CodeUnavailable, accountStoreUnavailable)
	}
	snap, err := p.reader.PinsSnapshot(ctx, p.host)
	if err != nil {
		return 0, accountReadError(err, pinsReadMessage)
	}
	return countConversations(snap).byPin[dir], nil
}

// pinCounts is how many conversations each pin holds, keyed by the pin's directory, and how many the default account
// holds.
type pinCounts struct {
	byPin    map[string]int64
	defaults int64
}

// countConversations gives each conversation of the snapshot to the account accountroute.Resolve chooses for its
// directory, first cleaned with filepath.Clean, and counts it under the pin that holds it, or under the default when no
// pin holds it.
func countConversations(snap store.PinsSnapshot) pinCounts {
	counts := pinCounts{byPin: make(map[string]int64, len(snap.Pins))}
	for _, dir := range snap.ConversationDirs {
		held := accountroute.Resolve(snap.Pins, snap.Default, filepath.Clean(dir)).Pin
		if held == "" {
			counts.defaults++
			continue
		}
		counts.byPin[held]++
	}
	return counts
}

// pinOfCounted returns the protobuf form of pin, with its conversations.
func pinOfCounted(pin accountroute.Pin, conversations int64) *orreryv1.Pin {
	return &orreryv1.Pin{
		Dir:           pin.Dir,
		Account:       pin.Account,
		Created:       pin.Created,
		Conversations: conversations,
	}
}

// newPinsHandler returns the path and handler of the Pins service, reading pins from reader for the serving host
// named host and forwarding its commands to commands, as pinsServer does. A zero timeout is defaultControlTimeout.
// Each request reads at most maxControlBody bytes.
func newPinsHandler(
	reader *store.Reader,
	host string,
	commands enginev1connect.AccountsClient,
	timeout time.Duration,
	clock rpcretry.Clock,
	opts ...connect.HandlerOption,
) (string, http.Handler) {
	if timeout == 0 {
		timeout = defaultControlTimeout
	}
	options := append([]connect.HandlerOption{connect.WithReadMaxBytes(maxControlBody)}, opts...)
	return orreryv1connect.NewPinsHandler(
		pinsServer{reader: reader, host: host, commands: commands, timeout: timeout, clock: clock},
		options...,
	)
}
