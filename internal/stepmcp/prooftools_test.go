package stepmcp

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

func TestProofGetTool(t *testing.T) {
	t.Parallel()
	if mutatingTool("proof_get") {
		t.Fatal("proof_get must remain read-only")
	}
	for _, tc := range []struct{ name, args, wire, reply string }{
		{"page", `{"contract":"a","version":2,"plan":3,"requirement":"R1","snapshot":"s","continuation":"cursor","pageSize":4}`,
			`{"version":1,"contract":{"contract":"a","version":2,"plan":3},"requirement":"R1","snapshot":"s","continuation":"cursor","pageSize":4}`,
			`{"version":1,"snapshot":"s","continuation":"more","records":[{"id":"o","summary":{"kind":"observation"}}]}`},
		{"detail", `{"design":"d","recordId":"o","snapshot":"s"}`, `{"version":1,"design":"d","recordId":"o","snapshot":"s"}`,
			`{"version":1,"snapshot":"s","records":[{"id":"o","observation":{"attemptId":"exact","exitCode":0},"supersedesIds":["earlier"]}]}`},
		{"edge", `{"change":"web","linkId":"l"}`, `{"version":1,"change":"web","linkId":"l"}`, `{"version":1,"records":[{"id":"l","link":{}}]}`},
		{"artifact", `{"change":"web","observationId":"o","run":"r","kind":"artifact","name":"results"}`,
			`{"version":1,"change":"web","artifact":{"observationId":"o","output":{"run":"r","kind":"artifact","name":"results"}}}`, `{"version":1,"artifact":""}`},
		{"denied", `{"change":"web","links":"o","reverse":true}`, `{"version":1,"change":"web","links":{"recordId":"o","reverse":true}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want := new(v1.ProofsGetRequest)
			if err := protojson.Unmarshal([]byte(tc.wire), want); err != nil {
				t.Fatal(err)
			}
			reply := new(v1.ProofsGetResponse)
			if tc.reply != "" {
				if err := protojson.Unmarshal([]byte(tc.reply), reply); err != nil {
					t.Fatal(err)
				}
			}
			server := httptest.NewServer(
				connect.NewUnaryHandler(
					orreryv1connect.ProofsGetProcedure,
					func(_ context.Context, req *connect.Request[v1.ProofsGetRequest]) (*connect.Response[v1.ProofsGetResponse], error) {
						if !proto.Equal(req.Msg, want) {
							t.Errorf("got %v, want %v", req.Msg, want)
						}
						if tc.reply == "" {
							return nil, connect.NewError(connect.CodePermissionDenied, errors.New("private links"))
						}
						return connect.NewResponse(reply), nil
					},
				),
			)
			defer server.Close()
			client := orreryv1connect.NewProofsClient(server.Client(), server.URL)
			table, err := NewTable(nil, nil, nil, nil, WithProofs(client))
			if err != nil {
				t.Fatal(err)
			}
			text := callPlan(t, table, "proof_get", tc.args, tc.reply == "")
			if tc.reply == "" {
				if !strings.Contains(text, "permission_denied: private links") {
					t.Fatal(text)
				}
				return
			}
			got := new(v1.ProofsGetResponse)
			if err := protojson.Unmarshal([]byte(text), got); err != nil || !proto.Equal(got, reply) {
				t.Fatalf("got %s (%v), want %v", text, err, reply)
			}
		})
	}
}

func TestProofGetRejectsAmbiguousOrSpoofedQueries(t *testing.T) {
	t.Parallel()
	table := stepServerTable(t)
	for _, tc := range []struct{ args, reason string }{
		{`{"design":"d","change":"web"}`, "exactly one"},
		{`{"change":"web","version":3}`, "require contract"},
		{`{"change":"web","recordId":"a","linkId":"b"}`, "one proof selector"},
		{`{"change":"web","reverse":true}`, "requires links"},
		{`{"change":"web","run":"r","kind":"log"}`, "require observationId"},
		{`{"change":"web","observationId":"o","run":"r","kind":"artifact"}`, "name"},
		{`{"change":"web","actor":"owner"}`, "unknown field"},
	} {
		if text := callPlan(t, table, "proof_get", tc.args, true); !strings.Contains(text, tc.reason) {
			t.Errorf("%s: got %s, want %s", tc.args, text, tc.reason)
		}
	}
}
