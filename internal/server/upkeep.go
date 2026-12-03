package server

import (
	"context"
	"net/http"
	"time"

	"connectrpc.com/connect"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// upkeepUnavailable is the fixed message for an upkeep call when serve has no upkeep client.
const upkeepUnavailable = "upkeep service unavailable"

// upkeepServer answers orrery.v1.Upkeep by forwarding each call to orreryd's engine Upkeep service. The forwarded calls
// carry no caller headers, since serve's calls come from the owner, so orreryd takes each grant and revoke as the
// owner's. A nil engine answers every call unavailable.
type upkeepServer struct {
	engine  enginev1connect.UpkeepClient
	timeout time.Duration
}

// newUpkeepHandler returns the path and handler that serve Upkeep over engine. A zero timeout is defaultControlTimeout.
func newUpkeepHandler(
	engine enginev1connect.UpkeepClient,
	timeout time.Duration,
	opts ...connect.HandlerOption,
) (string, http.Handler) {
	if timeout == 0 {
		timeout = defaultControlTimeout
	}
	return orreryv1connect.NewUpkeepHandler(upkeepServer{engine: engine, timeout: timeout}, opts...)
}

// Grant forwards a grant of the repository's upkeep and the words the owner wrote to the engine, and answers with the
// authorization it stored and the reply the owner reads.
func (u upkeepServer) Grant(
	ctx context.Context,
	req *connect.Request[orreryv1.UpkeepGrantRequest],
) (*connect.Response[orreryv1.UpkeepGrantResponse], error) {
	var reply *enginev1.GrantUpkeepResponse
	err := u.forward(ctx, func(ctx context.Context, engine enginev1connect.UpkeepClient) error {
		resp, err := engine.GrantUpkeep(ctx, connect.NewRequest(&enginev1.GrantUpkeepRequest{
			Repository: req.Msg.GetRepository(), Words: req.Msg.GetWords(),
		}))
		if err != nil {
			return wrapEngine("upkeep grant", err)
		}
		reply = resp.Msg
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.UpkeepGrantResponse{
		Authorization: upkeepAuthorizationMessage(reply.GetAuthorization()),
		Reply:         reply.GetReply(),
	}), nil
}

// Revoke forwards a revoke of the repository's upkeep and the words the owner wrote to the engine, and answers with the
// authorization it stored, the upkeep epics still live and the reply the owner reads.
func (u upkeepServer) Revoke(
	ctx context.Context,
	req *connect.Request[orreryv1.UpkeepRevokeRequest],
) (*connect.Response[orreryv1.UpkeepRevokeResponse], error) {
	var reply *enginev1.RevokeUpkeepResponse
	err := u.forward(ctx, func(ctx context.Context, engine enginev1connect.UpkeepClient) error {
		resp, err := engine.RevokeUpkeep(ctx, connect.NewRequest(&enginev1.RevokeUpkeepRequest{
			Repository: req.Msg.GetRepository(), Words: req.Msg.GetWords(),
		}))
		if err != nil {
			return wrapEngine("upkeep revoke", err)
		}
		reply = resp.Msg
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.UpkeepRevokeResponse{
		Authorization: upkeepAuthorizationMessage(reply.GetAuthorization()),
		LiveEpics:     reply.GetLiveEpics(),
		Reply:         reply.GetReply(),
	}), nil
}

// List forwards a list of the upkeep authorizations to the engine, and answers with each authorization and its epics.
func (u upkeepServer) List(
	ctx context.Context,
	_ *connect.Request[orreryv1.UpkeepListRequest],
) (*connect.Response[orreryv1.UpkeepListResponse], error) {
	var reply *enginev1.ListUpkeepResponse
	err := u.forward(ctx, func(ctx context.Context, engine enginev1connect.UpkeepClient) error {
		resp, err := engine.ListUpkeep(ctx, connect.NewRequest(&enginev1.ListUpkeepRequest{}))
		if err != nil {
			return wrapEngine("upkeep list", err)
		}
		reply = resp.Msg
		return nil
	})
	if err != nil {
		return nil, err
	}
	authorizations := make([]*orreryv1.UpkeepAuthorization, 0, len(reply.GetAuthorizations()))
	for _, authorization := range reply.GetAuthorizations() {
		authorizations = append(authorizations, upkeepAuthorizationMessage(authorization))
	}
	return connect.NewResponse(&orreryv1.UpkeepListResponse{Authorizations: authorizations}), nil
}

// forward runs call against the engine under the control timeout. A nil engine answers unavailable. An engine refusal
// answers with its code and message, as translateError passes them on.
func (u upkeepServer) forward(
	ctx context.Context,
	call func(context.Context, enginev1connect.UpkeepClient) error,
) error {
	if u.engine == nil {
		return listError(connect.CodeUnavailable, upkeepUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, u.timeout)
	defer cancel()
	if err := call(ctx, u.engine); err != nil {
		return translateError(err)
	}
	return nil
}

// upkeepAuthorizationMessage returns the phone answer for one authorization, each field carried across, with each of
// its upkeep epics as upkeepEpicMessage maps them.
func upkeepAuthorizationMessage(authorization *enginev1.UpkeepAuthorization) *orreryv1.UpkeepAuthorization {
	epics := make([]*orreryv1.UpkeepEpic, 0, len(authorization.GetEpics()))
	for _, epic := range authorization.GetEpics() {
		epics = append(epics, upkeepEpicMessage(epic))
	}
	return &orreryv1.UpkeepAuthorization{
		Id:          authorization.GetId(),
		Repository:  authorization.GetRepository(),
		Words:       authorization.GetWords(),
		Granted:     authorization.GetGranted(),
		Revoked:     authorization.GetRevoked(),
		RevokeWords: authorization.GetRevokeWords(),
		Epics:       epics,
	}
}

// upkeepEpicMessage returns the phone answer for one upkeep epic, each field carried across.
func upkeepEpicMessage(epic *enginev1.UpkeepEpic) *orreryv1.UpkeepEpic {
	return &orreryv1.UpkeepEpic{
		Epic:         epic.GetEpic(),
		Phase:        epic.GetPhase(),
		Items:        epic.GetItems(),
		Created:      epic.GetCreated(),
		Settled:      epic.GetSettled(),
		SettledPhase: epic.GetSettledPhase(),
	}
}
