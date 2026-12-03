package server_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
)

// syntheticUpkeepRepository is the repository the upkeep tests grant, revoke and list.
const syntheticUpkeepRepository = "/synthetic/repository"

// syntheticUpkeepWords is the owner's words the upkeep tests grant and revoke with.
const syntheticUpkeepWords = "synthetic owner words"

// fakeUpkeepEngine is a recording orreryd Upkeep. Each call records its request, then answers with the reply set for
// it, or with grantErr for a grant when it is set.
type fakeUpkeepEngine struct {
	enginev1connect.UnimplementedUpkeepHandler
	mu       sync.Mutex
	grants   []*enginev1.GrantUpkeepRequest
	grant    *enginev1.GrantUpkeepResponse
	grantErr error
	revoke   *enginev1.RevokeUpkeepResponse
	list     *enginev1.ListUpkeepResponse
}

// recordedGrants returns the grant requests the fake has received, in order.
func (f *fakeUpkeepEngine) recordedGrants() []*enginev1.GrantUpkeepRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.grants)
}

func (f *fakeUpkeepEngine) GrantUpkeep(
	_ context.Context,
	req *connect.Request[enginev1.GrantUpkeepRequest],
) (*connect.Response[enginev1.GrantUpkeepResponse], error) {
	f.mu.Lock()
	f.grants = append(f.grants, req.Msg)
	f.mu.Unlock()
	if f.grantErr != nil {
		return nil, f.grantErr
	}
	return connect.NewResponse(f.grant), nil
}

func (f *fakeUpkeepEngine) RevokeUpkeep(
	_ context.Context,
	_ *connect.Request[enginev1.RevokeUpkeepRequest],
) (*connect.Response[enginev1.RevokeUpkeepResponse], error) {
	return connect.NewResponse(f.revoke), nil
}

func (f *fakeUpkeepEngine) ListUpkeep(
	_ context.Context,
	_ *connect.Request[enginev1.ListUpkeepRequest],
) (*connect.Response[enginev1.ListUpkeepResponse], error) {
	return connect.NewResponse(f.list), nil
}

// syntheticUpkeepEpic returns an engine upkeep epic with every field set, named by id.
func syntheticUpkeepEpic(id string) *enginev1.UpkeepEpic {
	return &enginev1.UpkeepEpic{
		Epic:         id,
		Phase:        "build",
		Items:        []int64{7, 9},
		Created:      1700000100,
		Settled:      1700000200,
		SettledPhase: "done",
	}
}

// wantUpkeepEpic is the phone answer to syntheticUpkeepEpic.
func wantUpkeepEpic(id string) *orreryv1.UpkeepEpic {
	return &orreryv1.UpkeepEpic{
		Epic:         id,
		Phase:        "build",
		Items:        []int64{7, 9},
		Created:      1700000100,
		Settled:      1700000200,
		SettledPhase: "done",
	}
}

// syntheticUpkeepAuthorization returns an engine authorization with every field set, holding epics.
func syntheticUpkeepAuthorization(revoked bool, epics ...*enginev1.UpkeepEpic) *enginev1.UpkeepAuthorization {
	authorization := &enginev1.UpkeepAuthorization{
		Id:         42,
		Repository: syntheticUpkeepRepository,
		Words:      syntheticUpkeepWords,
		Granted:    1700000000,
		Epics:      epics,
	}
	if revoked {
		authorization.Revoked = 1700000300
		authorization.RevokeWords = "synthetic revoke words"
	}
	return authorization
}

// wantUpkeepAuthorization is the phone answer to syntheticUpkeepAuthorization with the same revoked and epics.
func wantUpkeepAuthorization(revoked bool, epics ...*orreryv1.UpkeepEpic) *orreryv1.UpkeepAuthorization {
	authorization := &orreryv1.UpkeepAuthorization{
		Id:         42,
		Repository: syntheticUpkeepRepository,
		Words:      syntheticUpkeepWords,
		Granted:    1700000000,
		Epics:      epics,
	}
	if revoked {
		authorization.Revoked = 1700000300
		authorization.RevokeWords = "synthetic revoke words"
	}
	return authorization
}

// upkeepClient serves a fake engine Upkeep on a loopback test server and returns a guarded serve Upkeep client over it
// whose requests carry the allowed login and the client header.
func upkeepClient(t *testing.T, engine enginev1connect.UpkeepClient) orreryv1connect.UpkeepClient {
	t.Helper()
	handler, err := server.New(server.Config{
		Logins: []string{allowedLogin},
		Tmux:   newTmuxClient(t),
		Push:   newPushStore(t),
		Upkeep: engine,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	httpClient := &http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}}
	return orreryv1connect.NewUpkeepClient(httpClient, srv.URL)
}

// engineUpkeepClient serves fake on a loopback test server and returns a client for it, as serve's session client is.
func engineUpkeepClient(t *testing.T, fake *fakeUpkeepEngine) enginev1connect.UpkeepClient {
	t.Helper()
	_, handler := enginev1connect.NewUpkeepHandler(fake)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return enginev1connect.NewUpkeepClient(http.DefaultClient, srv.URL)
}

func TestUpkeepAuthorizationServe_GrantRevokeList(t *testing.T) {
	t.Parallel()

	t.Run("grant stores the repository and words and returns the reply", func(t *testing.T) {
		t.Parallel()
		fake := &fakeUpkeepEngine{grant: &enginev1.GrantUpkeepResponse{
			Authorization: syntheticUpkeepAuthorization(false),
			Reply:         "synthetic grant reply",
		}}
		client := upkeepClient(t, engineUpkeepClient(t, fake))

		resp, err := client.Grant(context.Background(), connect.NewRequest(&orreryv1.UpkeepGrantRequest{
			Repository: syntheticUpkeepRepository,
			Words:      syntheticUpkeepWords,
		}))
		if err != nil {
			t.Fatalf("Grant: %v", err)
		}
		grants := fake.recordedGrants()
		if len(grants) != 1 {
			t.Fatalf("engine grants = %d, want 1", len(grants))
		}
		if got := grants[0].GetRepository(); got != syntheticUpkeepRepository {
			t.Errorf("engine repository = %q, want %q", got, syntheticUpkeepRepository)
		}
		if got := grants[0].GetWords(); got != syntheticUpkeepWords {
			t.Errorf("engine words = %q, want %q", got, syntheticUpkeepWords)
		}
		want := &orreryv1.UpkeepGrantResponse{
			Authorization: wantUpkeepAuthorization(false),
			Reply:         "synthetic grant reply",
		}
		if !proto.Equal(resp.Msg, want) {
			t.Errorf("Grant = %v, want %v", resp.Msg, want)
		}
	})

	t.Run("revoke returns live_epics and the reply", func(t *testing.T) {
		t.Parallel()
		fake := &fakeUpkeepEngine{revoke: &enginev1.RevokeUpkeepResponse{
			Authorization: syntheticUpkeepAuthorization(true, syntheticUpkeepEpic("epic-live")),
			LiveEpics:     []string{"epic-live", "epic-other"},
			Reply:         "synthetic revoke reply",
		}}
		client := upkeepClient(t, engineUpkeepClient(t, fake))

		resp, err := client.Revoke(context.Background(), connect.NewRequest(&orreryv1.UpkeepRevokeRequest{
			Repository: syntheticUpkeepRepository,
			Words:      "synthetic revoke words",
		}))
		if err != nil {
			t.Fatalf("Revoke: %v", err)
		}
		want := &orreryv1.UpkeepRevokeResponse{
			Authorization: wantUpkeepAuthorization(true, wantUpkeepEpic("epic-live")),
			LiveEpics:     []string{"epic-live", "epic-other"},
			Reply:         "synthetic revoke reply",
		}
		if !proto.Equal(resp.Msg, want) {
			t.Errorf("Revoke = %v, want %v", resp.Msg, want)
		}
	})

	t.Run("list returns each authorization with its epics", func(t *testing.T) {
		t.Parallel()
		fake := &fakeUpkeepEngine{list: &enginev1.ListUpkeepResponse{Authorizations: []*enginev1.UpkeepAuthorization{
			syntheticUpkeepAuthorization(false, syntheticUpkeepEpic("epic-a"), syntheticUpkeepEpic("epic-b")),
			syntheticUpkeepAuthorization(true),
		}}}
		client := upkeepClient(t, engineUpkeepClient(t, fake))

		resp, err := client.List(context.Background(), connect.NewRequest(&orreryv1.UpkeepListRequest{}))
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		want := &orreryv1.UpkeepListResponse{Authorizations: []*orreryv1.UpkeepAuthorization{
			wantUpkeepAuthorization(false, wantUpkeepEpic("epic-a"), wantUpkeepEpic("epic-b")),
			wantUpkeepAuthorization(true),
		}}
		if !proto.Equal(resp.Msg, want) {
			t.Errorf("List = %v, want %v", resp.Msg, want)
		}
	})

	t.Run("engine refusal comes back with its code and message", func(t *testing.T) {
		t.Parallel()
		const refusal = "upkeep already granted for " + syntheticUpkeepRepository
		fake := &fakeUpkeepEngine{grantErr: connect.NewError(connect.CodeFailedPrecondition, errors.New(refusal))}
		client := upkeepClient(t, engineUpkeepClient(t, fake))

		_, err := client.Grant(context.Background(), connect.NewRequest(&orreryv1.UpkeepGrantRequest{
			Repository: syntheticUpkeepRepository,
			Words:      syntheticUpkeepWords,
		}))
		var connectErr *connect.Error
		if !errors.As(err, &connectErr) {
			t.Fatalf("Grant error = %v, want a connect error", err)
		}
		if got := connectErr.Code(); got != connect.CodeFailedPrecondition {
			t.Errorf("Grant code = %v, want %v", got, connect.CodeFailedPrecondition)
		}
		if got := connectErr.Message(); got != refusal {
			t.Errorf("Grant message = %q, want %q", got, refusal)
		}
	})

	t.Run("nil engine refuses every call as unavailable", func(t *testing.T) {
		t.Parallel()
		client := upkeepClient(t, nil)
		ctx := context.Background()

		calls := map[string]error{}
		_, calls["Grant"] = client.Grant(ctx, connect.NewRequest(&orreryv1.UpkeepGrantRequest{
			Repository: syntheticUpkeepRepository, Words: syntheticUpkeepWords,
		}))
		_, calls["Revoke"] = client.Revoke(ctx, connect.NewRequest(&orreryv1.UpkeepRevokeRequest{
			Repository: syntheticUpkeepRepository, Words: syntheticUpkeepWords,
		}))
		_, calls["List"] = client.List(ctx, connect.NewRequest(&orreryv1.UpkeepListRequest{}))
		for name, err := range calls {
			if got := connect.CodeOf(err); got != connect.CodeUnavailable {
				t.Errorf("%s code = %v, want %v (error %v)", name, got, connect.CodeUnavailable, err)
			}
		}
	})
}
