package enginehost

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// readCheckReply calls ReadStepCheck with req and returns its reply, failing t when the call fails.
func readCheckReply(
	t *testing.T,
	client enginev1connect.StepsClient,
	req *v1.ReadStepCheckRequest,
) *v1.ReadStepCheckResponse {
	t.Helper()
	resp, err := client.ReadStepCheck(context.Background(), connect.NewRequest(req))
	if err != nil {
		t.Fatalf("ReadStepCheck(%v): %v", req, err)
	}
	return resp.Msg
}

func TestStepByPartCheck(t *testing.T) {
	steps := resultRowsSteps{rows: map[string]store.StepRow{
		"s1": {ID: "s1", Checks: []store.StepCheck{
			{Round: 1, Name: "schema", OK: true},
			{Round: 1, Name: "clean", OK: false, Detail: "dirty paths: a.go"},
			{Round: 2, Name: "clean", OK: false, Detail: "dirty paths: b.go"},
			{Round: 2, Name: "owned", OK: false, Detail: strings.Repeat("d", 4500)},
		}},
	}}
	path, stop := startServerWithSteps(t, nil, steps)
	client := newStepClient(t, path)

	t.Run("the last round by default", func(t *testing.T) {
		got := readCheckReply(t, client, &v1.ReadStepCheckRequest{Id: "s1", Check: "clean"})
		want := &v1.ReadStepCheckResponse{Round: 2, Name: "clean", Detail: "dirty paths: b.go"}
		if !proto.Equal(got, want) {
			t.Fatalf("clean = %v, want %v", got, want)
		}
	})

	t.Run("a passing check says so", func(t *testing.T) {
		got := readCheckReply(t, client, &v1.ReadStepCheckRequest{Id: "s1", Check: "schema"})
		want := &v1.ReadStepCheckResponse{Round: 1, Name: "schema", Ok: true}
		if !proto.Equal(got, want) {
			t.Fatalf("schema = %v, want %v", got, want)
		}
	})

	t.Run("an earlier round reads that round's check, and an unrun round is refused", func(t *testing.T) {
		got := readCheckReply(t, client, &v1.ReadStepCheckRequest{Id: "s1", Check: "clean", Round: 1})
		want := &v1.ReadStepCheckResponse{Round: 1, Name: "clean", Detail: "dirty paths: a.go"}
		if !proto.Equal(got, want) {
			t.Fatalf("round 1 = %v, want %v", got, want)
		}
		err := stepCheckError(client, &v1.ReadStepCheckRequest{Id: "s1", Check: "schema", Round: 2})
		requireInvalidArgument(t, err, "did not run in round 2", "rounds 1")
	})

	t.Run("a long detail is cut", func(t *testing.T) {
		got := readCheckReply(t, client, &v1.ReadStepCheckRequest{Id: "s1", Check: "owned"})
		want := &v1.ReadStepCheckResponse{Round: 2, Name: "owned", Detail: strings.Repeat("d", 3999) + "…"}
		if !proto.Equal(got, want) {
			t.Fatalf("owned = %v, want %v", got, want)
		}
	})

	t.Run("an unknown check is an error naming the checks", func(t *testing.T) {
		err := stepCheckError(client, &v1.ReadStepCheckRequest{Id: "s1", Check: "nope"})
		requireInvalidArgument(t, err, `no check "nope"`, "schema, clean, owned")
		empty := stepCheckError(client, &v1.ReadStepCheckRequest{Id: "s1"})
		requireInvalidArgument(t, empty, "schema, clean, owned")
	})

	t.Run("an unknown id is not_found", func(t *testing.T) {
		err := stepCheckError(client, &v1.ReadStepCheckRequest{Id: "missing", Check: "clean"})
		if got := connect.CodeOf(err); got != connect.CodeNotFound {
			t.Fatalf("code = %v, want %v (error %v)", got, connect.CodeNotFound, err)
		}
	})

	if err := stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}
}

// stepCheckError calls ReadStepCheck with req and returns the error the call fails with, or nil when it succeeds.
func stepCheckError(client enginev1connect.StepsClient, req *v1.ReadStepCheckRequest) error {
	_, err := client.ReadStepCheck(context.Background(), connect.NewRequest(req))
	return err
}
