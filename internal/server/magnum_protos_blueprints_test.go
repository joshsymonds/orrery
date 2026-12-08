package server_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
)

// magnumServeURL serves the guarded handler of a server with no store, ledger or stage, on an httptest server that is
// closed at cleanup, and returns its URL. The server's clock is fixed, so no test here reads the system clock.
func magnumServeURL(t *testing.T) string {
	t.Helper()
	handler, err := server.New(server.Config{
		Logins: []string{allowedLogin},
		Tmux:   newTmuxClient(t),
		Push:   newPushStore(t),
		Now:    func() time.Time { return time.Unix(1_765_000_000, 0) },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv.URL
}

// magnumHTTPClient returns an HTTP client whose requests carry allowedLogin and the client header.
func magnumHTTPClient() *http.Client {
	return &http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}}
}

// requireMagnumUnfilled fails t unless err is a Connect error with code unimplemented whose message names the call and
// the stage 2 epic that fills it in.
func requireMagnumUnfilled(t *testing.T, call, epic string, err error) {
	t.Helper()
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) {
		t.Fatalf("%s: error %v is not a Connect error; want code %v naming %s",
			call, err, connect.CodeUnimplemented, epic)
	}
	if connectErr.Code() != connect.CodeUnimplemented {
		t.Errorf("%s: code %v, want %v", call, connectErr.Code(), connect.CodeUnimplemented)
	}
	if want := call + " is filled in by " + epic; connectErr.Message() != want {
		t.Errorf("%s: message %q, want %q", call, connectErr.Message(), want)
	}
	t.Logf("%s answered %s: %s", call, connectErr.Code(), connectErr.Message())
}

// requireMagnumUnavailable fails t unless err is a Connect error with code unavailable and the message want: the answer
// an existing call gives with no store, ledger or stage.
func requireMagnumUnavailable(t *testing.T, call string, err error, want string) {
	t.Helper()
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) {
		t.Fatalf("%s: error %v is not a Connect error; want code %v", call, err, connect.CodeUnavailable)
	}
	if connectErr.Code() != connect.CodeUnavailable {
		t.Errorf("%s: code %v, want %v", call, connectErr.Code(), connect.CodeUnavailable)
	}
	if connectErr.Message() != want {
		t.Errorf("%s: message %q, want %q", call, connectErr.Message(), want)
	}
	t.Logf("%s answered %s as before: %s", call, connectErr.Code(), connectErr.Message())
}

// TestMagnumProtosBlueprints checks that serve registers every call of Blueprints and answers each unimplemented,
// naming the stage 2 epic that fills it in: Get, Picture and ResolveStray by magnum-diff-judge, and Language, Comment
// and Offer by magnum-contract-stage.
func TestMagnumProtosBlueprints(t *testing.T) {
	ctx := t.Context()
	client := orreryv1connect.NewBlueprintsClient(magnumHTTPClient(), magnumServeURL(t))

	_, err := client.Get(ctx, connect.NewRequest(&orreryv1.BlueprintsGetRequest{Design: "synthetic-design"}))
	requireMagnumUnfilled(t, "Blueprints.Get", "magnum-diff-judge", err)

	_, err = client.Language(ctx, connect.NewRequest(&orreryv1.BlueprintsLanguageRequest{}))
	requireMagnumUnfilled(t, "Blueprints.Language", "magnum-contract-stage", err)

	_, err = client.Picture(ctx, connect.NewRequest(&orreryv1.BlueprintsPictureRequest{
		Design: "synthetic-design", Hash: "synthetic-picture-hash",
	}))
	requireMagnumUnfilled(t, "Blueprints.Picture", "magnum-diff-judge", err)

	_, err = client.Comment(ctx, connect.NewRequest(&orreryv1.BlueprintsCommentRequest{
		Design: "synthetic-design", Pin: 3, Words: "synthetic words on a pin",
	}))
	requireMagnumUnfilled(t, "Blueprints.Comment", "magnum-contract-stage", err)

	_, err = client.ResolveStray(ctx, connect.NewRequest(&orreryv1.BlueprintsResolveStrayRequest{
		Design: "synthetic-design", Epic: "synthetic-repo/stray", What: "synthetic changed region",
		Choice: orreryv1.StrayChoice_STRAY_CHOICE_HAND_TO_PLANNER,
	}))
	requireMagnumUnfilled(t, "Blueprints.ResolveStray", "magnum-diff-judge", err)

	_, err = client.Offer(ctx, connect.NewRequest(&orreryv1.BlueprintsOfferRequest{
		Design: "synthetic-design", Choice: orreryv1.OfferChoice_OFFER_CHOICE_ACCEPT, Offer: 1,
	}))
	requireMagnumUnfilled(t, "Blueprints.Offer", "magnum-contract-stage", err)
}

// TestMagnumProtosDesignsBegin checks that serve answers Designs.Begin unimplemented, naming magnum-contract-stage,
// and that each existing Designs call still answers as it did with no store or stage: unavailable.
func TestMagnumProtosDesignsBegin(t *testing.T) {
	ctx := t.Context()
	client := orreryv1connect.NewDesignsClient(magnumHTTPClient(), magnumServeURL(t))

	_, err := client.Begin(ctx, connect.NewRequest(&orreryv1.DesignsBeginRequest{Id: "synthetic-design"}))
	requireMagnumUnfilled(t, "Designs.Begin", "magnum-contract-stage", err)

	const storeUnavailable, stageUnavailable = "design store unavailable", "design stage service unavailable"
	_, err = client.List(ctx, connect.NewRequest(&orreryv1.DesignsListRequest{}))
	requireMagnumUnavailable(t, "Designs.List", err, storeUnavailable)
	_, err = client.Get(ctx, connect.NewRequest(&orreryv1.DesignsGetRequest{Id: "synthetic-design"}))
	requireMagnumUnavailable(t, "Designs.Get", err, storeUnavailable)
	_, err = client.Answer(ctx, connect.NewRequest(&orreryv1.DesignsAnswerRequest{
		Design: "synthetic-design", Question: 1, Answer: "synthetic answer",
	}))
	requireMagnumUnavailable(t, "Designs.Answer", err, stageUnavailable)
	_, err = client.Say(ctx, connect.NewRequest(&orreryv1.DesignsSayRequest{
		Design: "synthetic-design", Question: 1, Words: "synthetic words",
	}))
	requireMagnumUnavailable(t, "Designs.Say", err, stageUnavailable)
	_, err = client.Continue(ctx, connect.NewRequest(&orreryv1.DesignsContinueRequest{Id: "synthetic-design"}))
	requireMagnumUnavailable(t, "Designs.Continue", err, stageUnavailable)
	_, err = client.Dispose(ctx, connect.NewRequest(&orreryv1.DesignsDisposeRequest{
		Design: "synthetic-design", Item: "synthetic-item", Disposition: "adopted",
	}))
	requireMagnumUnavailable(t, "Designs.Dispose", err, stageUnavailable)
}

// TestMagnumProtosUsageFieldTotals checks that serve answers Usage.FieldTotals unimplemented, naming magnum-server, and
// that each existing Usage call still answers as it did with no ledger or store: unavailable.
func TestMagnumProtosUsageFieldTotals(t *testing.T) {
	ctx := t.Context()
	client := orreryv1connect.NewUsageClient(magnumHTTPClient(), magnumServeURL(t))

	_, err := client.FieldTotals(ctx, connect.NewRequest(&orreryv1.UsageFieldTotalsRequest{Project: "synthetic-repo"}))
	requireMagnumUnfilled(t, "Usage.FieldTotals", "magnum-server", err)

	const ledgerUnavailable = "usage ledger unavailable"
	_, err = client.AccountSpend(ctx, connect.NewRequest(&orreryv1.UsageAccountSpendRequest{To: 1}))
	requireMagnumUnavailable(t, "Usage.AccountSpend", err, ledgerUnavailable)
	_, err = client.AccountUse(ctx, connect.NewRequest(&orreryv1.UsageAccountUseRequest{From: 0, To: 1}))
	requireMagnumUnavailable(t, "Usage.AccountUse", err, ledgerUnavailable)
	_, err = client.DirectoryTotals(ctx, connect.NewRequest(&orreryv1.UsageDirectoryTotalsRequest{From: 0, To: 1}))
	requireMagnumUnavailable(t, "Usage.DirectoryTotals", err, ledgerUnavailable)
	_, err = client.EpicTotals(ctx, connect.NewRequest(&orreryv1.UsageEpicTotalsRequest{Epic: "synthetic-repo/epic"}))
	requireMagnumUnavailable(t, "Usage.EpicTotals", err, ledgerUnavailable)
	_, err = client.Readings(ctx, connect.NewRequest(&orreryv1.UsageReadingsRequest{}))
	requireMagnumUnavailable(t, "Usage.Readings", err, ledgerUnavailable)
	_, err = client.SessionTotals(ctx, connect.NewRequest(&orreryv1.UsageSessionTotalsRequest{Session: "orrery-1"}))
	requireMagnumUnavailable(t, "Usage.SessionTotals", err, ledgerUnavailable)
	_, err = client.Spend(ctx, connect.NewRequest(&orreryv1.UsageSpendRequest{From: 0, To: 1}))
	requireMagnumUnavailable(t, "Usage.Spend", err, ledgerUnavailable)
}
