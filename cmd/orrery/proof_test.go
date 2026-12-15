package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

func TestProofTraceCLI(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, flags, request, response string }{
		{"page", "--contract a --version 3 --plan 4 --requirement R2 --snapshot frozen --continuation opaque --page-size 7",
			`{"version":1,"contract":{"contract":"a","version":"3","plan":"4"},"requirement":"R2","snapshot":"frozen","continuation":"opaque","pageSize":7}`,
			`{"version":1,"snapshot":"frozen","continuation":"next","records":[{"id":"old","summary":{"kind":"obligation"}}]}`},
		{"detail", "--change web --snapshot frozen --record-id old", `{"version":1,"change":"web","snapshot":"frozen","recordId":"old"}`,
			`{"version":1,"snapshot":"frozen","records":[{"id":"old","obligation":{"claim":"exact claim"},"supersedesIds":["older"]}]}`},
		{"history", "--design d --links old --reverse", `{"version":1,"design":"d","links":{"recordId":"old","reverse":true}}`, `{"version":1,"snapshot":"s"}`},
		{"denied", "--change web --observation-id o --run r --kind artifact --name results.json",
			`{"version":1,"change":"web","artifact":{"observationId":"o","output":{"run":"r","kind":"artifact","name":"results.json"}}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want := new(v1.ProofsGetRequest)
			if err := protojson.Unmarshal([]byte(tc.request), want); err != nil {
				t.Fatal(err)
			}
			reply := new(v1.ProofsGetResponse)
			if tc.response != "" {
				if err := protojson.Unmarshal([]byte(tc.response), reply); err != nil {
					t.Fatal(err)
				}
			}
			socket := proofSocket(
				t,
				func(_ context.Context, req *connect.Request[v1.ProofsGetRequest]) (*connect.Response[v1.ProofsGetResponse], error) {
					if req.Header().Get(protocol.HeaderSession) != "reader" || !proto.Equal(req.Msg, want) {
						t.Errorf("got %v %v, want reader %v", req.Header(), req.Msg, want)
					}
					if tc.response == "" {
						return nil, connect.NewError(connect.CodePermissionDenied, errors.New("private output"))
					}
					return connect.NewResponse(reply), nil
				},
			)
			var out, stderr bytes.Buffer
			args := append([]string{"--socket", socket, "plan", "trace"}, strings.Fields(tc.flags)...)
			code := run(args, nil, &out, &stderr, envFrom(map[string]string{protocol.EnvSession: "reader"}))
			if tc.response == "" {
				if code != exitFailure || out.Len() != 0 ||
					!strings.Contains(stderr.String(), "permission_denied: private output") {
					t.Fatalf("exit %d: %s %s", code, &out, &stderr)
				}
				return
			}
			got := new(v1.ProofsGetResponse)
			if err := protojson.Unmarshal(out.Bytes(), got); err != nil || code != exitOK || !proto.Equal(got, reply) {
				t.Fatalf("exit %d: %s %s (%v), want %v", code, &out, &stderr, err, reply)
			}
		})
	}
}

func proofSocket(
	t *testing.T,
	get func(context.Context, *connect.Request[v1.ProofsGetRequest]) (*connect.Response[v1.ProofsGetResponse], error),
) string {
	t.Helper()
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	ln, err := enginehost.Listen(protocol.SessionSocketPath(daemon))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(orreryv1connect.ProofsGetProcedure, connect.NewUnaryHandler(orreryv1connect.ProofsGetProcedure, get))
	srv := &http.Server{Handler: mux}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	return daemon
}
