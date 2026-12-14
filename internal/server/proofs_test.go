package server_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/server"
)

type proofController struct {
	artifactFake
	t *testing.T
}

func (c *proofController) checkCaller(header http.Header) {
	c.t.Helper()
	if header.Get(protocol.HeaderOwnerLogin) != allowedLogin ||
		header.Get(clientinbox.HeaderDevice) != guardRegisteredDevice {
		c.t.Errorf("forward missing guarded identity: %v", header)
	}
	for _, key := range []string{protocol.HeaderSession, protocol.HeaderHost, protocol.HeaderTmux, protocol.HeaderTmuxPane, server.HeaderLogin} {
		if header.Values(key) != nil {
			c.t.Errorf("forward copied %s", key)
		}
	}
}

func publicProofQuery() *v1.ProofsGetRequest {
	return &v1.ProofsGetRequest{
		Version: proof.Version, Root: &v1.ProofsGetRequest_Change{Change: "project/one"},
		Requirement: "R1", Snapshot: "pinned", Continuation: "opaque", PageSize: 3,
		Selector: &v1.ProofsGetRequest_Links{Links: &v1.ProofsGetRequest_Neighborhood{RecordId: "obs", Reverse: true}},
	}
}

func (c *proofController) Get(
	_ context.Context, req *connect.Request[v1.ProofsGetRequest],
) (*connect.Response[v1.ProofsGetResponse], error) {
	c.checkCaller(req.Header())
	switch req.Msg.GetContinuation() {
	case "unsupported":
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("missing method"))
	case "mismatch":
		return connect.NewResponse(&v1.ProofsGetResponse{Version: proof.Version + 1}), nil
	case "stale":
		return nil, connect.NewError(connect.CodeAborted, errors.New("protected cursor"))
	}
	page := &v1.ProofsGetResponse{Version: proof.Version, Snapshot: "pinned", Continuation: "next"}
	if output := req.Msg.GetArtifact().GetOutput(); output != nil {
		if output.GetRun() != "allowed" {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("protected bytes"))
		}
		page.Artifact = []byte{}
	} else if !proto.Equal(req.Msg, publicProofQuery()) {
		c.t.Errorf("changed reverse query: %v", req.Msg)
	}
	return connect.NewResponse(page), nil
}

func (c *proofController) GetEvidenceArtifact(
	_ context.Context, req *connect.Request[enginev1.GetEvidenceArtifactRequest],
) (*connect.Response[enginev1.GetEvidenceArtifactResponse], error) {
	c.checkCaller(req.Header())
	if req.Msg.GetRun() != "allowed" || req.Msg.GetStderr() || req.Msg.GetName() != "file" {
		return nil, connect.NewError(connect.CodePermissionDenied, proof.ErrForbidden)
	}
	return connect.NewResponse(&enginev1.GetEvidenceArtifactResponse{Data: []byte("bytes")}), nil
}

func publicProofServer(t *testing.T, enabled bool) string {
	t.Helper()
	cfg := server.Config{
		Logins: []string{allowedLogin}, Tmux: newTmuxClient(t), Push: newPushStore(t),
		Devices: fakeDevices{
			guardRegisteredDevice: {ID: guardRegisteredDevice, User: allowedLogin},
			guardOtherDevice:      {ID: guardOtherDevice, User: otherLogin},
		},
	}
	if enabled {
		controller := &proofController{t: t}
		cfg.Proofs, cfg.Evidence = controller, controller
	}
	handler, err := server.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv.URL
}

func forgeProofIdentity(header http.Header) {
	header.Set(protocol.HeaderOwnerLogin, otherLogin)
	header.Set(protocol.HeaderSession, "director")
	header.Set(protocol.HeaderHost, "other-host")
	header.Set(protocol.HeaderTmux, "socket")
	header.Set(protocol.HeaderTmuxPane, "%9")
}

func TestProofPublicRead(t *testing.T) {
	url := publicProofServer(t, true)
	httpClient := &http.Client{Transport: deviceGuardTransport{base: http.DefaultTransport, login: allowedLogin}}
	client := orreryv1connect.NewProofsClient(httpClient, url)
	t.Run("authorized_page", func(t *testing.T) {
		req := withDevice(publicProofQuery(), guardRegisteredDevice)
		page, err := client.Get(t.Context(), req)
		if err != nil || page.Msg.Snapshot != "pinned" || page.Msg.Continuation != "next" || page.Msg.Artifact != nil {
			t.Fatalf("page: %v %v", page, err)
		}
		req.Msg.Continuation = "stale"
		_, err = client.Get(t.Context(), req)
		requireEvidenceError(t, err, connect.CodeAborted, "proof read refused")
	})
	t.Run("forged_identity", func(t *testing.T) {
		req := withDevice(publicProofQuery(), guardOtherDevice)
		forgeProofIdentity(req.Header())
		if _, err := client.Get(t.Context(), req); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("foreign device: %v", err)
		}
		req.Header().Set(clientinbox.HeaderDevice, guardRegisteredDevice)
		if _, err := client.Get(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("foreign_artifact", func(t *testing.T) {
		req := withDevice(publicProofQuery(), guardRegisteredDevice)
		output := &v1.ProofRecord_Output{Run: "foreign", Kind: "log"}
		req.Msg.Continuation = ""
		req.Msg.Selector = &v1.ProofsGetRequest_Artifact{Artifact: &v1.ProofsGetRequest_ArtifactSelector{
			ObservationId: "obs", Output: output,
		}}
		_, err := client.Get(t.Context(), req)
		requireEvidenceError(t, err, connect.CodePermissionDenied, "proof read refused")
		output.Run = "allowed"
		page, readErr := client.Get(t.Context(), req)
		if readErr != nil || page.Msg.Artifact == nil || len(page.Msg.Artifact) != 0 {
			t.Fatalf("present empty output: %v %v", page, readErr)
		}
	})
	t.Run("legacy_route", func(t *testing.T) {
		testPublicEvidenceGuard(t, orreryv1connect.NewEvidenceClient(httpClient, url))
	})
	t.Run("unavailable", func(t *testing.T) {
		req := withDevice(publicProofQuery(), guardRegisteredDevice)
		offline := orreryv1connect.NewProofsClient(httpClient, publicProofServer(t, false))
		_, err := offline.Get(t.Context(), req)
		requireEvidenceError(t, err, connect.CodeUnavailable, proof.ErrUnavailable.Error())
		for _, cursor := range []string{"unsupported", "mismatch"} {
			req.Msg.Continuation = cursor
			if _, err = client.Get(t.Context(), req); connect.CodeOf(err) != connect.CodeUnimplemented {
				t.Fatalf("mixed controller %s: %v", cursor, err)
			}
		}
	})
}

func testPublicEvidenceGuard(t *testing.T, evidence orreryv1connect.EvidenceClient) {
	t.Helper()
	for _, msg := range []*v1.EvidenceArtifactRequest{
		{Run: "foreign", Name: "file"}, {Run: "allowed"}, {Run: "allowed", Stderr: true},
	} {
		req := withDevice(msg, guardRegisteredDevice)
		forgeProofIdentity(req.Header())
		_, err := evidence.Artifact(t.Context(), req)
		requireEvidenceError(t, err, connect.CodePermissionDenied, proof.ErrForbidden.Error())
	}
	req := withDevice(&v1.EvidenceArtifactRequest{Run: "allowed", Name: "file"}, guardRegisteredDevice)
	page, err := evidence.Artifact(t.Context(), req)
	if err != nil || string(page.Msg.Data) != "bytes" {
		t.Fatalf("permitted evidence: %v %v", page, err)
	}
}
