package stepmcp

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type contextClient struct {
	request *v1.ProofsGetRequest
	page    *v1.ProofsGetResponse
}

func (c *contextClient) Get(
	_ context.Context,
	req *connect.Request[v1.ProofsGetRequest],
) (*connect.Response[v1.ProofsGetResponse], error) {
	c.request = req.Msg
	return connect.NewResponse(c.page), nil
}

func TestProofContextQuery(t *testing.T) {
	t.Parallel()
	client := &contextClient{
		page: &v1.ProofsGetResponse{
			Version:  1,
			Snapshot: "s",
			Context: &v1.ProofsGetResponse_ContextPage{
				Availability: v1.ProofRecord_OUTCOME_UNKNOWN,
				Reason:       "unresolved",
			},
		},
	}
	table, err := NewTable(nil, nil, nil, nil, WithProofs(client))
	if err != nil {
		t.Fatal(err)
	}
	const args = `{"change":"c","context":"claims","focus":"opaque","snapshot":"s","continuation":"next","pageSize":2}`
	text := callPlan(t, table, "proof_get", args, false)
	got := new(v1.ProofsGetResponse)
	if err = protojson.Unmarshal([]byte(text), got); err != nil || !proto.Equal(got, client.page) {
		t.Fatalf("reply %s (%v)", text, err)
	}
	want := new(v1.ProofsGetRequest)
	if err = protojson.Unmarshal([]byte(`{"change":"c","version":1,"context":{"section":"claims","focus":"opaque"},
 "snapshot":"s","continuation":"next","pageSize":2}`), want); err != nil || !proto.Equal(client.request, want) {
		t.Fatalf("request %v (%v)", client.request, err)
	}
	client.page = &v1.ProofsGetResponse{Version: 1, Records: []*v1.ProofRecord{{Id: "index"}}}
	if text = callPlan(t, table, "proof_get", args, true); !strings.Contains(text, proof.ErrUnavailable.Error()) {
		t.Fatal(text)
	}
	client.request = nil
	for _, mixed := range []string{
		`{"change":"c","context":"claims","recordId":"id"}`,
		`{"change":"c","context":"claims","links":"id"}`,
		`{"change":"c","context":"claims","linkId":"id"}`,
		`{"change":"c","context":"claims","observationId":"o","run":"r","kind":"log"}`,
		`{"change":"c","focus":"id"}`,
	} {
		callPlan(t, table, "proof_get", mixed, true)
		if client.request != nil {
			t.Fatalf("sent mixed query %s", mixed)
		}
	}
}
