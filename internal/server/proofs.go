package server

import (
	"context"
	"net/http"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/protocol"
)

type proofsServer struct {
	client  orreryv1connect.ProofsClient
	timeout time.Duration
}

func mountProofs(mux *http.ServeMux, cfg Config) string {
	service := proofsServer{client: cfg.Proofs, timeout: cfg.ControlTimeout}
	if service.timeout == 0 {
		service.timeout = defaultControlTimeout
	}
	opts := append([]connect.HandlerOption{connect.WithReadMaxBytes(maxControlBody)}, cfg.HandlerOptions...)
	path, handler := orreryv1connect.NewProofsHandler(service, opts...)
	mux.Handle(path, handler)
	return path
}

// forwardProofCaller starts from a fresh request on both byte paths. Only the login and device checked by the
// public guard travel to the daemon, which independently verifies the serve peer and current device ownership.
func forwardProofCaller(dst, guard http.Header) {
	dst.Set(protocol.HeaderOwnerLogin, guard.Get(HeaderLogin))
	dst.Set(clientinbox.HeaderDevice, guard.Get(clientinbox.HeaderDevice))
}

func (s proofsServer) Get(
	ctx context.Context, req *connect.Request[v1.ProofsGetRequest],
) (*connect.Response[v1.ProofsGetResponse], error) {
	if s.client == nil {
		return nil, listError(connect.CodeUnavailable, proof.ErrUnavailable.Error())
	}
	if err := proof.CheckVersion(req.Msg.GetVersion()); err != nil {
		return nil, listError(connect.CodeUnimplemented, proof.ErrUnsupportedVersion.Error())
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	forward := connect.NewRequest(req.Msg)
	forwardProofCaller(forward.Header(), req.Header())
	reply, err := s.client.Get(ctx, forward)
	if err != nil {
		switch code := connect.CodeOf(err); code {
		case connect.CodeUnimplemented:
			return nil, listError(code, "controller does not support Proofs.Get v1")
		case connect.CodeDeadlineExceeded, connect.CodeUnavailable, connect.CodeInternal, connect.CodeUnknown:
			return nil, translateError(err)
		default:
			return nil, listError(code, "proof read refused")
		}
	}
	if reply == nil || reply.Msg == nil || !proof.ContextAnswered(req.Msg, reply.Msg) {
		return nil, listError(connect.CodeUnavailable, proof.ErrUnavailable.Error())
	}
	if err = proof.CheckVersion(reply.Msg.GetVersion()); err != nil {
		return nil, listError(connect.CodeUnimplemented, proof.ErrUnsupportedVersion.Error())
	}
	if reply.Msg.Artifact != nil && req.Msg.GetArtifact() == nil {
		return nil, listError(connect.CodeDataLoss, proof.ErrIntegrity.Error())
	}
	return connect.NewResponse(reply.Msg), nil
}
