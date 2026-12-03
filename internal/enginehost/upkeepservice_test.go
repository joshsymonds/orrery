package enginehost

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// The repository, epic and session the Upkeep tests grant, revoke and list under. The upkeep epic is one of the
// repository's, and the session is a sessions row a caller resolves to.
const (
	upkeepAuthRepo    = "/work/upkeep-auth-repo"
	upkeepAuthEpic    = "synthetic-repo-5e6f7a8/upkeep-auth-epic"
	upkeepAuthSession = "engine-upkeep-auth"
	upkeepAuthWords   = "Fix the open failure-ledger items of this repository."
)

// upkeepAuthClock returns the reading every grant and revoke is made at, so no test reads a real clock.
func upkeepAuthClock() time.Time {
	return time.Unix(1_700_007_300, 0)
}

// startUpkeepAuthServer serves the Upkeep service over upkeep on httptest and returns the client that dials it. A nil
// upkeep is a service with no store. The server stops at cleanup.
func startUpkeepAuthServer(t *testing.T, upkeep UpkeepStore) enginev1connect.UpkeepClient {
	t.Helper()
	path, handler := enginev1connect.NewUpkeepHandler(&upkeepService{upkeep: upkeep, now: upkeepAuthClock})
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return enginev1connect.NewUpkeepClient(srv.Client(), srv.URL)
}

// openUpkeepAuthStore opens a store in a temp dir, with a second handle on the same file for raw rows, and returns
// both.
func openUpkeepAuthStore(t *testing.T) (*store.Store, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	return openTestStore(t, path), openStoreDB(t, path)
}

// seedUpkeepAuthEpic makes upkeepAuthEpic an accepted epic of upkeepAuthRepo, records one failure in the ledger for it,
// and stores the upkeep epic row under authorization with that failure's item, as the drafting pass would. It returns
// the item's id.
func seedUpkeepAuthEpic(t *testing.T, st *store.Store, db *sql.DB, authorization int64) int64 {
	t.Helper()
	ctx := t.Context()
	at := time.Unix(1_700_007_100, 0)
	if err := st.CreateEpic(ctx, store.EpicRow{
		ID: upkeepAuthEpic, Repository: upkeepAuthRepo, Title: "Synthetic upkeep epic", Phase: "accepted",
		Created: at, Changed: at,
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", upkeepAuthEpic, err)
	}
	if err := st.RecordFailure(ctx, store.FailureRecord{
		Epic: upkeepAuthEpic, Source: "gate:upkeep-auth", Commit: "commit-upkeep-auth",
		Ruling: store.FailureRulingUpkeep, KeyLines: "--- FAIL: TestUpkeepAuth", Identity: store.FailureIdentity{
			Package: "example.com/synthetic/upkeepauth", Test: "TestUpkeepAuth", File: "upkeepauth/synthetic_test.go",
			Kind: store.FailureKindAssertion, Description: "synthetic failure",
		},
	}, at); err != nil {
		t.Fatalf("RecordFailure: %v", err)
	}
	items, err := st.FailureItems(ctx, upkeepAuthRepo)
	if err != nil || len(items) != 1 {
		t.Fatalf("FailureItems = %d, %v, want the one item the failure made", len(items), err)
	}
	item := items[0].ID
	if _, err = db.ExecContext(ctx,
		`INSERT INTO upkeep_epics (epic, repository, authorization, created) VALUES (?, ?, ?, ?)`,
		upkeepAuthEpic, upkeepAuthRepo, authorization, at.Unix()); err != nil {
		t.Fatalf("insert upkeep epic: %v", err)
	}
	if _, err = db.ExecContext(ctx,
		`INSERT INTO upkeep_epic_items (epic, item) VALUES (?, ?)`, upkeepAuthEpic, item); err != nil {
		t.Fatalf("insert upkeep epic item: %v", err)
	}
	return item
}

// wantUpkeepCode fails the test unless err is a Connect error with code want. what names the call that answered err.
func wantUpkeepCode(t *testing.T, what string, err error, want connect.Code) {
	t.Helper()
	if got := connect.CodeOf(err); err == nil || got != want {
		t.Fatalf("%s: err = %v, want code %v", what, err, want)
	}
}

func TestUpkeepAuthorizationService_GrantReplyCoversRelease(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, _ := openUpkeepAuthStore(t)
	client := startUpkeepAuthServer(t, st)

	granted, err := client.GrantUpkeep(ctx, connect.NewRequest(&v1.GrantUpkeepRequest{
		Repository: upkeepAuthRepo + "/", Words: upkeepAuthWords,
	}))
	if err != nil {
		t.Fatalf("GrantUpkeep: %v", err)
	}
	for _, want := range []string{
		"fixing the repository's open failure-ledger items",
		"releasing each fix by the repository's own release steps (.orrery/project.toml)",
		"no further question per batch",
	} {
		if !strings.Contains(granted.Msg.GetReply(), want) {
			t.Errorf("reply = %q, want it to say %q", granted.Msg.GetReply(), want)
		}
	}
	if got := granted.Msg.GetAuthorization(); got.GetRepository() != upkeepAuthRepo ||
		got.GetWords() != upkeepAuthWords {
		t.Fatalf("authorization = %+v, want the cleaned repository %q with the owner's words", got, upkeepAuthRepo)
	}

	_, err = client.GrantUpkeep(ctx, connect.NewRequest(&v1.GrantUpkeepRequest{
		Repository: " ", Words: upkeepAuthWords,
	}))
	wantUpkeepCode(t, "GrantUpkeep with a blank repository", err, connect.CodeInvalidArgument)
	_, err = client.GrantUpkeep(ctx, connect.NewRequest(&v1.GrantUpkeepRequest{
		Repository: upkeepAuthRepo, Words: " ",
	}))
	wantUpkeepCode(t, "GrantUpkeep with blank words", err, connect.CodeInvalidArgument)
}

func TestUpkeepAuthorizationService_RevokeNamesLiveEpic(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, db := openUpkeepAuthStore(t)
	client := startUpkeepAuthServer(t, st)
	granted, err := client.GrantUpkeep(ctx, connect.NewRequest(&v1.GrantUpkeepRequest{
		Repository: upkeepAuthRepo, Words: upkeepAuthWords,
	}))
	if err != nil {
		t.Fatalf("GrantUpkeep: %v", err)
	}
	item := seedUpkeepAuthEpic(t, st, db, granted.Msg.GetAuthorization().GetId())
	epicBefore, err := st.Epic(ctx, upkeepAuthEpic)
	if err != nil {
		t.Fatalf("Epic before the revoke: %v", err)
	}

	revoked, err := client.RevokeUpkeep(ctx, connect.NewRequest(&v1.RevokeUpkeepRequest{
		Repository: upkeepAuthRepo, Words: "Stop the upkeep for now.",
	}))
	if err != nil {
		t.Fatalf("RevokeUpkeep: %v", err)
	}
	reply := revoked.Msg.GetReply()
	for _, want := range []string{"no new upkeep epic starts", upkeepAuthEpic, "runs on to its end as any accepted epic"} {
		if !strings.Contains(reply, want) {
			t.Errorf("reply = %q, want it to say %q", reply, want)
		}
	}
	if got := revoked.Msg.GetLiveEpics(); !reflect.DeepEqual(got, []string{upkeepAuthEpic}) {
		t.Fatalf("live_epics = %q, want [%s]", got, upkeepAuthEpic)
	}
	if got := revoked.Msg.GetAuthorization().GetRevokeWords(); got != "Stop the upkeep for now." {
		t.Fatalf("revoke_words = %q, want the owner's words", got)
	}

	epicAfter, err := st.Epic(ctx, upkeepAuthEpic)
	if err != nil || !reflect.DeepEqual(epicBefore, epicAfter) {
		t.Fatalf("the epic after the revoke = %+v, %v, want it untouched: %+v", epicAfter, err, epicBefore)
	}
	listed, err := st.UpkeepAuthorizations(ctx)
	if err != nil || len(listed) != 1 || len(listed[0].Epics) != 1 || !listed[0].Epics[0].Settled.IsZero() ||
		len(listed[0].Epics[0].Items) != 1 || listed[0].Epics[0].Items[0] != item {
		t.Fatalf("the upkeep epic after the revoke = %+v, %v, want it unsettled with its item", listed, err)
	}
}

func TestUpkeepAuthorizationService_RefusesSession(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, _ := openUpkeepAuthStore(t)
	at := time.Unix(1_700_007_000, 0)
	if err := st.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: upkeepAuthSession, Dir: "/work/upkeep-auth-session"},
	}, at); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	client := startUpkeepAuthServer(t, st)
	const reason = "the owner grants and revokes upkeep authorization; run orrery upkeep from your own terminal or " +
		"use serve's upkeep control"
	fromSession := func(req connect.AnyRequest) {
		req.Header().Set(protocol.HeaderSession, upkeepAuthSession)
	}

	grant := connect.NewRequest(&v1.GrantUpkeepRequest{Repository: upkeepAuthRepo, Words: upkeepAuthWords})
	fromSession(grant)
	_, err := client.GrantUpkeep(ctx, grant)
	wantUpkeepCode(t, "GrantUpkeep from a session", err, connect.CodePermissionDenied)
	if err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("GrantUpkeep from a session: err = %v, want the reason %q", err, reason)
	}
	if listed, listErr := st.UpkeepAuthorizations(ctx); listErr != nil || len(listed) != 0 {
		t.Fatalf("authorizations after a refused grant = %d, %v, want none", len(listed), listErr)
	}

	if _, err = client.GrantUpkeep(ctx, connect.NewRequest(&v1.GrantUpkeepRequest{
		Repository: upkeepAuthRepo, Words: upkeepAuthWords,
	})); err != nil {
		t.Fatalf("GrantUpkeep from the owner: %v", err)
	}
	revoke := connect.NewRequest(&v1.RevokeUpkeepRequest{Repository: upkeepAuthRepo, Words: "Stop."})
	fromSession(revoke)
	_, err = client.RevokeUpkeep(ctx, revoke)
	wantUpkeepCode(t, "RevokeUpkeep from a session", err, connect.CodePermissionDenied)
	if err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("RevokeUpkeep from a session: err = %v, want the reason %q", err, reason)
	}
	live, found, err := st.LiveUpkeepAuthorization(ctx, upkeepAuthRepo)
	if err != nil || !found || live.Words != upkeepAuthWords || !live.Revoked.IsZero() {
		t.Fatalf("live grant after a refused revoke = %+v, %t, %v, want it still live", live, found, err)
	}
}

func TestUpkeepAuthorizationService_ListShowsEpicPhase(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, db := openUpkeepAuthStore(t)
	client := startUpkeepAuthServer(t, st)
	granted, err := client.GrantUpkeep(ctx, connect.NewRequest(&v1.GrantUpkeepRequest{
		Repository: upkeepAuthRepo, Words: upkeepAuthWords,
	}))
	if err != nil {
		t.Fatalf("GrantUpkeep: %v", err)
	}
	item := seedUpkeepAuthEpic(t, st, db, granted.Msg.GetAuthorization().GetId())

	listed, err := client.ListUpkeep(ctx, connect.NewRequest(&v1.ListUpkeepRequest{}))
	if err != nil {
		t.Fatalf("ListUpkeep: %v", err)
	}
	auths := listed.Msg.GetAuthorizations()
	if len(auths) != 1 || auths[0].GetRepository() != upkeepAuthRepo || auths[0].GetRevoked() != 0 {
		t.Fatalf("ListUpkeep = %+v, want the one live grant of %s", auths, upkeepAuthRepo)
	}
	epics := auths[0].GetEpics()
	if len(epics) != 1 || epics[0].GetEpic() != upkeepAuthEpic || epics[0].GetPhase() != "accepted" ||
		!reflect.DeepEqual(epics[0].GetItems(), []int64{item}) {
		t.Fatalf("the grant's epics = %+v, want %s in phase accepted with its item", epics, upkeepAuthEpic)
	}
}

func TestUpkeepAuthorizationService_NilStoreUnavailable(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	client := startUpkeepAuthServer(t, nil)

	_, err := client.GrantUpkeep(ctx, connect.NewRequest(&v1.GrantUpkeepRequest{
		Repository: upkeepAuthRepo, Words: upkeepAuthWords,
	}))
	wantUpkeepCode(t, "GrantUpkeep with no store", err, connect.CodeUnavailable)
	_, err = client.RevokeUpkeep(ctx, connect.NewRequest(&v1.RevokeUpkeepRequest{Repository: upkeepAuthRepo}))
	wantUpkeepCode(t, "RevokeUpkeep with no store", err, connect.CodeUnavailable)
	_, err = client.ListUpkeep(ctx, connect.NewRequest(&v1.ListUpkeepRequest{}))
	wantUpkeepCode(t, "ListUpkeep with no store", err, connect.CodeUnavailable)
}
