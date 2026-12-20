package stepmcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"testing"

	"connectrpc.com/connect"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/rpcretry"
)

type captureProofs struct {
	orreryv1connect.ProofsClient
	data []byte
}

func (p captureProofs) Get(
	_ context.Context,
	req *connect.Request[v1.ProofsGetRequest],
) (*connect.Response[v1.ProofsGetResponse], error) {
	a := req.Msg.GetArtifact()
	if req.Msg.GetChange() != "web" || a.GetObservationId() != "obs" || a.GetOutput().GetRun() != "run" ||
		a.Output.Kind != "artifact" ||
		a.Output.Name != "claims/0/card.png" {
		return nil, fmt.Errorf("unexpected selector %v", req.Msg)
	}
	return connect.NewResponse(&v1.ProofsGetResponse{Version: 1, Artifact: p.data}), nil
}

func TestCaptureImageTools(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	proof, err := proofTool(captureProofs{data: data})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeEvidence{
		getReply: &enginev1.GetEvidenceArtifactResponse{Data: data, Hash: fmt.Sprintf("%x", sha256.Sum256(data))},
	}
	for _, tc := range []struct {
		handler ToolHandler
		args    string
	}{
		{proof.Handler, `{"change":"web","observationId":"obs","run":"run","kind":"artifact","name":"claims/0/card.png"}`},
		{evidenceGetHandler(fake, rpcretry.SystemClock{}), `{"run":"run","name":"card.png"}`},
	} {
		result, callErr := tc.handler(t.Context(), Call{Arguments: []byte(tc.args)})
		if callErr != nil || result.IsError {
			t.Fatalf("%s: %v %v", tc.args, result, callErr)
		}
		wire, marshalErr := json.Marshal(toCallToolResult(result))
		var response struct {
			Content []struct {
				Type, MimeType, Text string
				Data                 []byte
			}
		}
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if err = json.Unmarshal(wire, &response); err != nil {
			t.Fatal(err)
		}
		if len(response.Content) != 1 || response.Content[0].Type != "image" ||
			response.Content[0].MimeType != "image/png" ||
			response.Content[0].Text != "" ||
			!bytes.Equal(response.Content[0].Data, data) {
			t.Errorf("%s: expected original PNG as native MCP content, got %s", tc.args, wire)
		}
	}
	fake.getReply.Hash = "wrong"
	got, err := evidenceGetHandler(
		fake,
		rpcretry.SystemClock{},
	)(
		t.Context(),
		Call{Arguments: []byte(`{"run":"run","name":"card.png"}`)},
	)
	if err == nil && !got.IsError {
		t.Fatal("showed an image with a mismatched digest")
	}
}
