package enginehost

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// The repositories and epics the Failures tests record under. Each epic is of the repository its name pairs with.
const (
	failureTestRepoA   = "/work/failure-service-a"
	failureTestRepoB   = "/work/failure-service-b"
	failureTestEpicA   = "synthetic-repo-2c3d4e5/failure-a"
	failureTestEpicB   = "synthetic-repo-2c3d4e5/failure-b"
	failureTestCommit  = "commit-failure-service"
	failureTestMissing = 999_999
)

// startFailureServer serves the Failures service over ledger on a sessions socket in a temporary directory, and returns
// the client that dials it. The server stops at cleanup.
func startFailureServer(t *testing.T, ledger FailureStore) enginev1connect.FailuresClient {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sessions.sock")
	ln, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- ServeWith(ctx, ln, ServeConfig{Failures: ledger}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ServeWith after cleanup: %v", err)
		}
	})
	return enginev1connect.NewFailuresClient(unixHTTPClient(t, path), "http://failures.invalid")
}

// failureTestIdentity returns the identity of a synthetic failure: a test in one package, with one sign and kind,
// described by description.
func failureTestIdentity(test, description string) store.FailureIdentity {
	return store.FailureIdentity{
		Package: "example.com/synthetic/failure", Test: test, File: "failure/synthetic_test.go", Sign: "sign-failure",
		Kind: store.FailureKindAssertion, Description: description,
	}
}

// createFailureTestEpic creates epic id as an accepted epic of repository, with no contract.
func createFailureTestEpic(t *testing.T, st *store.Store, id, repository string) {
	t.Helper()
	at := time.Unix(1_700_006_000, 0)
	if err := st.CreateEpic(t.Context(), store.ChangeRow{
		ID: id, Repository: repository, Title: "Synthetic failure epic", Phase: "accepted", Created: at, Changed: at,
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", id, err)
	}
}

// recordFailureTest records an occurrence of identity by epic, reported from source at unix second at.
func recordFailureTest(t *testing.T, st *store.Store, epic, source string, identity store.FailureIdentity, at int64) {
	t.Helper()
	if err := st.RecordFailure(t.Context(), store.FailureRecord{
		Epic: epic, Source: source, Commit: failureTestCommit, Ruling: store.FailureRulingBase,
		KeyLines: "key lines of " + source, Identity: identity,
	}, time.Unix(at, 0)); err != nil {
		t.Fatalf("RecordFailure from %s: %v", source, err)
	}
}

// wantFailureCode fails the test unless err is a Connect error with code want. what names the call that answered err.
func wantFailureCode(t *testing.T, what string, err error, want connect.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s succeeded, want code %v", what, want)
	}
	if got := connect.CodeOf(err); got != want {
		t.Fatalf("%s: code %v (%v), want %v", what, got, err, want)
	}
}

// TestFailureLedgerReads_ServiceListAndGet checks that ListFailures lists a repository's items, every repository's for
// an empty repository, each with its identity, state, occurrence count and newest occurrence, and that GetFailure
// returns an item with its occurrences, oldest first.
func TestFailureLedgerReads_ServiceListAndGet(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	createFailureTestEpic(t, st, failureTestEpicA, failureTestRepoA)
	createFailureTestEpic(t, st, failureTestEpicB, failureTestRepoB)
	identity := failureTestIdentity("TestSynthetic", "boom")
	recordFailureTest(t, st, failureTestEpicA, "gate:one", identity, 1_700_006_100)
	recordFailureTest(t, st, failureTestEpicA, "gate:two", identity, 1_700_006_200)
	recordFailureTest(t, st, failureTestEpicB, "gate:three", failureTestIdentity("TestOther", "plain"), 1_700_006_300)
	client := startFailureServer(t, st)

	listed, err := client.ListFailures(ctx, connect.NewRequest(&v1.ListFailuresRequest{Repository: failureTestRepoA}))
	if err != nil {
		t.Fatalf("ListFailures of %s: %v", failureTestRepoA, err)
	}
	if len(listed.Msg.GetItems()) != 1 {
		t.Fatalf("ListFailures of %s lists %d items, want 1", failureTestRepoA, len(listed.Msg.GetItems()))
	}
	item := listed.Msg.GetItems()[0]
	if item.GetRepository() != failureTestRepoA || item.GetState() != store.FailureOpen {
		t.Errorf("item repository %q state %q, want %q open", item.GetRepository(), item.GetState(), failureTestRepoA)
	}
	if got := item.GetIdentity(); got.GetTest() != "TestSynthetic" || got.GetDescription() != "boom" ||
		got.GetPackage() != identity.Package || got.GetFile() != identity.File || got.GetSign() != identity.Sign ||
		got.GetKind() != identity.Kind {
		t.Errorf("item identity = %+v, want the identity recorded", got)
	}
	if item.GetOccurrenceCount() != 2 {
		t.Errorf("item occurrence count = %d, want 2", item.GetOccurrenceCount())
	}
	if newest := item.GetNewest(); newest.GetSource() != "gate:two" || newest.GetCreated() != 1_700_006_200 {
		t.Errorf("newest occurrence source %q created %d, want gate:two at 1700006200", newest.GetSource(),
			newest.GetCreated())
	}

	every, err := client.ListFailures(ctx, connect.NewRequest(&v1.ListFailuresRequest{}))
	if err != nil {
		t.Fatalf("ListFailures of every repository: %v", err)
	}
	if len(every.Msg.GetItems()) != 2 {
		t.Fatalf("ListFailures of every repository lists %d items, want 2", len(every.Msg.GetItems()))
	}

	got, err := client.GetFailure(ctx, connect.NewRequest(&v1.GetFailureRequest{Item: item.GetId()}))
	if err != nil {
		t.Fatalf("GetFailure %d: %v", item.GetId(), err)
	}
	if got.Msg.GetItem().GetId() != item.GetId() || got.Msg.GetItem().GetOccurrenceCount() != 2 {
		t.Errorf("GetFailure item %d with %d occurrences, want %d with 2", got.Msg.GetItem().GetId(),
			got.Msg.GetItem().GetOccurrenceCount(), item.GetId())
	}
	occurrences := got.Msg.GetOccurrences()
	if len(occurrences) != 2 {
		t.Fatalf("GetFailure has %d occurrences, want 2", len(occurrences))
	}
	if occurrences[0].GetSource() != "gate:one" || occurrences[1].GetSource() != "gate:two" {
		t.Errorf("occurrence sources %q then %q, want gate:one then gate:two", occurrences[0].GetSource(),
			occurrences[1].GetSource())
	}
	if first := occurrences[0]; first.GetEpic() != failureTestEpicA || first.GetKeyLines() != "key lines of gate:one" ||
		first.GetCommit() != failureTestCommit || first.GetRuling() != store.FailureRulingBase ||
		first.GetCreated() != 1_700_006_100 {
		t.Errorf("first occurrence = %+v, want the one recorded by %s", first, failureTestEpicA)
	}
}

// TestFailureLedgerReads_ServiceUnknownItem checks that GetFailure and SetFailure refuse an id no item has as NotFound.
func TestFailureLedgerReads_ServiceUnknownItem(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	createFailureTestEpic(t, st, failureTestEpicA, failureTestRepoA)
	recordFailureTest(t, st, failureTestEpicA, "gate:one", failureTestIdentity("TestSynthetic", "boom"), 1_700_006_100)
	client := startFailureServer(t, st)

	_, err := client.GetFailure(ctx, connect.NewRequest(&v1.GetFailureRequest{Item: failureTestMissing}))
	wantFailureCode(t, "GetFailure of an unknown item", err, connect.CodeNotFound)
	_, err = client.SetFailure(ctx, connect.NewRequest(&v1.SetFailureRequest{
		Item: failureTestMissing, State: store.FailureOpen, Words: "Reopened by the owner.",
		Maker: &v1.FailureMaker{Kind: store.StageMakerOwnerServe},
	}))
	wantFailureCode(t, "SetFailure of an unknown item", err, connect.CodeNotFound)
}

// TestFailureLedgerReads_ServiceNilLedgerUnavailable checks that with no failure ledger every Failures RPC is refused
// as unavailable.
func TestFailureLedgerReads_ServiceNilLedgerUnavailable(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	client := startFailureServer(t, nil)

	_, err := client.ListFailures(ctx, connect.NewRequest(&v1.ListFailuresRequest{}))
	wantFailureCode(t, "ListFailures with no ledger", err, connect.CodeUnavailable)
	_, err = client.GetFailure(ctx, connect.NewRequest(&v1.GetFailureRequest{Item: 1}))
	wantFailureCode(t, "GetFailure with no ledger", err, connect.CodeUnavailable)
	_, err = client.SetFailure(ctx, connect.NewRequest(&v1.SetFailureRequest{
		Item: 1, State: store.FailureOpen, Words: "Reopened.",
		Maker: &v1.FailureMaker{Kind: store.StageMakerOwnerServe},
	}))
	wantFailureCode(t, "SetFailure with no ledger", err, connect.CodeUnavailable)
}

// TestFailureLedgerRecordsAndJoins_ServiceSetKeepsWords checks that a second record of a failure joins its item, that
// SetFailure moves a closed item back to open with the words given and answers it with its occurrences kept, and that
// blank words are refused as InvalidArgument and change nothing.
func TestFailureLedgerRecordsAndJoins_ServiceSetKeepsWords(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	createFailureTestEpic(t, st, failureTestEpicA, failureTestRepoA)
	identity := failureTestIdentity("TestSynthetic", "boom")
	recordFailureTest(t, st, failureTestEpicA, "gate:one", identity, 1_700_006_100)
	recordFailureTest(t, st, failureTestEpicA, "gate:two", identity, 1_700_006_200)
	listed, err := st.FailureItems(ctx, store.FailureFilter{Repository: failureTestRepoA})
	if err != nil || len(listed) != 1 || listed[0].Occurrences != 2 {
		t.Fatalf("FailureItems of %s = %d items, %v, want one item with 2 occurrences",
			failureTestRepoA, len(listed), err)
	}
	id := listed[0].ID
	closedAt := time.Unix(1_700_006_300, 0)
	closed := store.FailureStateChange{State: store.FailureClosed, Words: "Closed by the owner."}
	if err = st.SetFailure(ctx, id, closed, closedAt); err != nil {
		t.Fatalf("SetFailure closed: %v", err)
	}
	client := startFailureServer(t, st)

	owner := &v1.FailureMaker{Kind: store.StageMakerOwnerServe}
	_, err = client.SetFailure(ctx, connect.NewRequest(&v1.SetFailureRequest{
		Item: id, State: store.FailureOpen, Words: " \t", Maker: owner,
	}))
	wantFailureCode(t, "SetFailure with blank words", err, connect.CodeInvalidArgument)
	stillClosed, err := st.FailureItems(ctx, store.FailureFilter{Repository: failureTestRepoA})
	if err != nil || stillClosed[0].State != store.FailureClosed || stillClosed[0].Words != "Closed by the owner." {
		t.Fatalf("after a refused set the item is %q with words %q, %v, want closed", stillClosed[0].State,
			stillClosed[0].Words, err)
	}

	const words = "Reopened: the gate still fails."
	reopened, err := client.SetFailure(ctx, connect.NewRequest(&v1.SetFailureRequest{
		Item: id, State: store.FailureOpen, Words: words, Maker: owner,
	}))
	if err != nil {
		t.Fatalf("SetFailure: %v", err)
	}
	if item := reopened.Msg.GetItem(); item.GetState() != store.FailureOpen || item.GetWords() != words ||
		item.GetOccurrenceCount() != 2 {
		t.Errorf("reopened item is %q with words %q and %d occurrences, want open with %q and 2", item.GetState(),
			item.GetWords(), item.GetOccurrenceCount(), words)
	}

	got, err := client.GetFailure(ctx, connect.NewRequest(&v1.GetFailureRequest{Item: id}))
	if err != nil {
		t.Fatalf("GetFailure after reopen: %v", err)
	}
	if item := got.Msg.GetItem(); item.GetState() != store.FailureOpen || item.GetWords() != words {
		t.Errorf("GetFailure after reopen is %q with words %q, want open with %q",
			item.GetState(), item.GetWords(), words)
	}
	if len(got.Msg.GetOccurrences()) != 2 {
		t.Errorf("GetFailure after reopen has %d occurrences, want 2", len(got.Msg.GetOccurrences()))
	}
}

// The SetFailure tests' conversation session, the design its delegation is of, the message of that delegation, and the
// time the service's clock reads in them, in unix seconds.
const (
	failureTestSession    = "engine-failure-set"
	failureTestDesign     = "synthetic-failure-design"
	failureTestDelegation = "Set aside what the gate keeps reporting."
	failureTestSetUnix    = 1_700_006_500
)

// setFailureFixture returns a store holding one open item of failureTestRepoA, recorded by failureTestEpicA, with the
// conversation session failureTestSession and failureTestEpicB of the same repository, and a service over it whose
// clock reads failureTestSetUnix. It returns the store, the service and the item's id.
func setFailureFixture(t *testing.T) (*store.Store, *failureService, int64) {
	t.Helper()
	ctx := t.Context()
	st := epicTestStore(t)
	session := store.EngineAdd{ID: failureTestSession, Dir: "/work/failure-set"}
	if err := st.ApplyEngine(ctx, []store.EngineOp{session}, time.Unix(1_700_006_000, 0)); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	createFailureTestEpic(t, st, failureTestEpicA, failureTestRepoA)
	createFailureTestEpic(t, st, failureTestEpicB, failureTestRepoA)
	recordFailureTest(t, st, failureTestEpicA, "gate:set", failureTestIdentity("TestSetFailure", "boom"), 1_700_006_100)
	items, err := st.FailureItems(ctx, store.FailureFilter{Repository: failureTestRepoA})
	if err != nil || len(items) != 1 {
		t.Fatalf("FailureItems of %s = %d items, %v, want one", failureTestRepoA, len(items), err)
	}
	svc := &failureService{ledger: st, now: func() time.Time { return time.Unix(failureTestSetUnix, 0) }}
	return st, svc, items[0].ID
}

// delegateFailureSet stores the delegation of failureTestDesign by failureTestSession, and returns its seq.
func delegateFailureSet(t *testing.T, st *store.Store) int64 {
	t.Helper()
	delegation, err := st.Delegate(t.Context(), store.DesignDelegation{
		Design: failureTestDesign, Kinds: []string{store.DecisionDisposition}, Message: failureTestDelegation,
		Session: failureTestSession, At: 1_700_006_050,
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	return delegation.Seq
}

// setFailureCall makes a SetFailure call of msg on svc, with the caller headers of session, or none when session is "".
func setFailureCall(
	t *testing.T, svc *failureService, session string, msg *v1.SetFailureRequest,
) (*connect.Response[v1.SetFailureResponse], error) {
	t.Helper()
	req := connect.NewRequest(msg)
	if session != "" {
		req.Header().Set(protocol.HeaderSession, session)
	}
	return svc.SetFailure(t.Context(), req)
}

// TestSetFailureState_OwnerServeCloses checks that the owner, through serve's call with no session, closes an item with
// words, and that the response reads the item back closed, with the words, its change time and owner_serve as its
// maker.
func TestSetFailureState_OwnerServeCloses(t *testing.T) {
	t.Parallel()
	_, svc, id := setFailureFixture(t)
	resp, err := setFailureCall(t, svc, "", &v1.SetFailureRequest{
		Item: id, State: store.FailureClosed, Words: "Closed by the owner.",
		Maker: &v1.FailureMaker{Kind: store.StageMakerOwnerServe},
	})
	if err != nil {
		t.Fatalf("SetFailure closed by serve: %v", err)
	}
	item := resp.Msg.GetItem()
	if item.GetState() != store.FailureClosed || item.GetWords() != "Closed by the owner." ||
		item.GetChanged() != failureTestSetUnix {
		t.Errorf("item is %q with words %q changed %d, want closed, the words and %d", item.GetState(),
			item.GetWords(), item.GetChanged(), failureTestSetUnix)
	}
	if want := (&v1.FailureMaker{Kind: store.StageMakerOwnerServe}); !proto.Equal(item.GetMaker(), want) {
		t.Errorf("maker = %v, want %v", item.GetMaker(), want)
	}
}

// TestSetFailureState_FixingByEpic checks that a conversation moves an item to fixing by an epic that exists, and that
// the response reads back the fixing epic and the maker's reason, while the store keeps the session the caller resolved
// to.
func TestSetFailureState_FixingByEpic(t *testing.T) {
	t.Parallel()
	st, svc, id := setFailureFixture(t)
	resp, err := setFailureCall(t, svc, failureTestSession, &v1.SetFailureRequest{
		Item: id, State: store.FailureFixing, Words: "Fixing in the tip.", Epic: failureTestEpicB,
		Maker: &v1.FailureMaker{Kind: store.StageMakerConversation, Reason: "The owner asked for the fix."},
	})
	if err != nil {
		t.Fatalf("SetFailure fixing by an epic: %v", err)
	}
	item := resp.Msg.GetItem()
	if item.GetState() != store.FailureFixing || item.GetFixingEpic() != failureTestEpicB {
		t.Errorf("item is %q fixing %q, want fixing %s", item.GetState(), item.GetFixingEpic(), failureTestEpicB)
	}
	if got := item.GetMaker(); got.GetKind() != store.StageMakerConversation ||
		got.GetReason() != "The owner asked for the fix." {
		t.Errorf("maker = %v, want the conversation's reason", got)
	}
	stored, err := st.FailureItems(t.Context(), store.FailureFilter{Repository: failureTestRepoA})
	if err != nil || len(stored) != 1 || stored[0].Maker.Session != failureTestSession {
		t.Errorf("stored maker of the item = %+v, %v, want the session %s", stored, err, failureTestSession)
	}
}

// TestSetFailureState_OpenByOwnerConversation checks that the owner, in the conversation, reopens a closed item with
// the quote of the owner's words, and that the response reads the item back open with the quote as its maker's.
func TestSetFailureState_OpenByOwnerConversation(t *testing.T) {
	t.Parallel()
	st, svc, id := setFailureFixture(t)
	if err := st.SetFailure(t.Context(), id, store.FailureStateChange{State: store.FailureClosed, Words: "Closed."},
		time.Unix(1_700_006_200, 0)); err != nil {
		t.Fatalf("SetFailure closed: %v", err)
	}
	const quote = "Reopen it, the gate still fails."
	resp, err := setFailureCall(t, svc, failureTestSession, &v1.SetFailureRequest{
		Item: id, State: store.FailureOpen, Words: "Reopened on the owner's word.",
		Maker: &v1.FailureMaker{Kind: store.StageMakerOwnerConversation, Quote: quote},
	})
	if err != nil {
		t.Fatalf("SetFailure open by the owner in the conversation: %v", err)
	}
	item := resp.Msg.GetItem()
	if item.GetState() != store.FailureOpen || item.GetWords() != "Reopened on the owner's word." {
		t.Errorf("item is %q with words %q, want open with the words", item.GetState(), item.GetWords())
	}
	want := &v1.FailureMaker{Kind: store.StageMakerOwnerConversation, Quote: quote}
	if !proto.Equal(item.GetMaker(), want) {
		t.Errorf("maker = %v, want %v", item.GetMaker(), want)
	}
}

// TestSetFailureState_SetAsideByDelegation checks that a conversation naming a delegation the design holds sets an item
// aside, and that the response reads back the design, the delegation and the delegation's words in the maker.
func TestSetFailureState_SetAsideByDelegation(t *testing.T) {
	t.Parallel()
	st, svc, id := setFailureFixture(t)
	seq := delegateFailureSet(t, st)
	resp, err := setFailureCall(t, svc, failureTestSession, &v1.SetFailureRequest{
		Item: id, State: store.FailureSetAside, Words: "Set aside for the owner.",
		Maker: &v1.FailureMaker{
			Kind: store.StageMakerConversation, Reason: "The gate reports it on every run.",
			Design: failureTestDesign, Delegation: seq,
		},
	})
	if err != nil {
		t.Fatalf("SetFailure set aside by a delegation: %v", err)
	}
	item := resp.Msg.GetItem()
	want := &v1.FailureMaker{
		Kind: store.StageMakerConversation, Reason: "The gate reports it on every run.", Design: failureTestDesign,
		Delegation: seq, DelegationWords: failureTestDelegation,
	}
	if item.GetState() != store.FailureSetAside || !proto.Equal(item.GetMaker(), want) {
		t.Errorf("item is %q with maker %v, want set_aside with %v", item.GetState(), item.GetMaker(), want)
	}
}

// TestSetFailureState_RefusesRequests checks that a SetFailure with blank words, an item no one holds, a state that is
// not one of the four, a fixing move with no epic or with an epic no one holds, and an epic with another state is
// refused with the code its field earns, and that each refusal moves nothing.
func TestSetFailureState_RefusesRequests(t *testing.T) {
	t.Parallel()
	st, svc, id := setFailureFixture(t)
	serve := &v1.FailureMaker{Kind: store.StageMakerOwnerServe}
	refusals := []struct {
		name string
		msg  *v1.SetFailureRequest
		code connect.Code
	}{
		{"blank words", &v1.SetFailureRequest{Item: id, State: store.FailureClosed, Words: " \t", Maker: serve},
			connect.CodeInvalidArgument},
		{"an unknown item", &v1.SetFailureRequest{
			Item: failureTestMissing, State: store.FailureClosed, Words: "Closed.", Maker: serve,
		}, connect.CodeNotFound},
		{"an unknown state", &v1.SetFailureRequest{Item: id, State: "bogus", Words: "Moved.", Maker: serve},
			connect.CodeInvalidArgument},
		{"fixing with no epic", &v1.SetFailureRequest{
			Item: id, State: store.FailureFixing, Words: "Fixing.", Maker: serve,
		}, connect.CodeInvalidArgument},
		{"fixing an epic no one holds", &v1.SetFailureRequest{
			Item: id, State: store.FailureFixing, Words: "Fixing.", Epic: "synthetic-repo-2c3d4e5/failure-missing",
			Maker: serve,
		}, connect.CodeInvalidArgument},
		{"closed with an epic", &v1.SetFailureRequest{
			Item: id, State: store.FailureClosed, Words: "Closed.", Epic: failureTestEpicB, Maker: serve,
		}, connect.CodeInvalidArgument},
	}
	for _, refusal := range refusals {
		_, err := setFailureCall(t, svc, "", refusal.msg)
		wantFailureCode(t, "SetFailure with "+refusal.name, err, refusal.code)
	}
	items, err := st.FailureItems(t.Context(), store.FailureFilter{Repository: failureTestRepoA})
	if err != nil || len(items) != 1 || items[0].State != store.FailureOpen || items[0].Words != "" {
		t.Fatalf("item after the refusals = %+v, %v, want open with no words", items, err)
	}
}

// TestSetFailureState_RefusesMakerOfWrongKind checks that a maker whose caller is of the wrong kind, a maker that is
// none of the three kinds, and a maker missing the evidence its kind takes are refused, and that each refusal moves
// nothing.
func TestSetFailureState_RefusesMakerOfWrongKind(t *testing.T) {
	t.Parallel()
	st, svc, id := setFailureFixture(t)
	refusals := []struct {
		name    string
		session string
		maker   *v1.FailureMaker
		code    connect.Code
	}{
		{"owner_serve with a session", failureTestSession, &v1.FailureMaker{Kind: store.StageMakerOwnerServe},
			connect.CodePermissionDenied},
		{"owner_conversation with no session", "", &v1.FailureMaker{
			Kind: store.StageMakerOwnerConversation, Quote: "Close it.",
		}, connect.CodePermissionDenied},
		{"conversation with no session", "", &v1.FailureMaker{
			Kind: store.StageMakerConversation, Reason: "The gate is flaky.",
		}, connect.CodePermissionDenied},
		{"owner_conversation with no quote", failureTestSession, &v1.FailureMaker{
			Kind: store.StageMakerOwnerConversation,
		}, connect.CodeInvalidArgument},
		{"conversation with no reason", failureTestSession, &v1.FailureMaker{
			Kind: store.StageMakerConversation,
		}, connect.CodeInvalidArgument},
		{"a kind none of the three", failureTestSession, &v1.FailureMaker{Kind: "upkeep_authorization"},
			connect.CodeInvalidArgument},
		{"no maker", failureTestSession, nil, connect.CodeInvalidArgument},
	}
	for _, refusal := range refusals {
		_, err := setFailureCall(t, svc, refusal.session, &v1.SetFailureRequest{
			Item: id, State: store.FailureClosed, Words: "Closed.", Maker: refusal.maker,
		})
		wantFailureCode(t, "SetFailure with "+refusal.name, err, refusal.code)
	}
	items, err := st.FailureItems(t.Context(), store.FailureFilter{Repository: failureTestRepoA})
	if err != nil || len(items) != 1 || items[0].State != store.FailureOpen {
		t.Fatalf("item after the refused makers = %+v, %v, want open", items, err)
	}
}

// TestSetFailureState_RefusesSetAsideUnlessDelegated checks that a conversation naming no design and delegation may not
// set an item aside, as PermissionDenied, and that a conversation naming a design and a delegation the design does not
// hold is refused as FailedPrecondition naming the pair, whichever state it moves the item to.
func TestSetFailureState_RefusesSetAsideUnlessDelegated(t *testing.T) {
	t.Parallel()
	st, svc, id := setFailureFixture(t)
	seq := delegateFailureSet(t, st)
	conversation := &v1.FailureMaker{Kind: store.StageMakerConversation, Reason: "The gate is flaky."}

	_, err := setFailureCall(t, svc, failureTestSession, &v1.SetFailureRequest{
		Item: id, State: store.FailureSetAside, Words: "Set aside.", Maker: conversation,
	})
	wantFailureCode(t, "set_aside by a conversation with no delegation", err, connect.CodePermissionDenied)

	unheld := &v1.FailureMaker{
		Kind:       store.StageMakerConversation,
		Reason:     "The gate is flaky.",
		Design:     failureTestDesign,
		Delegation: seq + 1,
	}
	_, err = setFailureCall(t, svc, failureTestSession, &v1.SetFailureRequest{
		Item: id, State: store.FailureSetAside, Words: "Set aside.", Maker: unheld,
	})
	wantFailureCode(t, "set_aside by a delegation the design does not hold", err, connect.CodeFailedPrecondition)
	if err == nil || !strings.Contains(err.Error(), failureTestDesign) {
		t.Errorf("refusal %v does not name design %s", err, failureTestDesign)
	}

	named := &v1.FailureMaker{
		Kind:   store.StageMakerConversation,
		Reason: "The gate is flaky.",
		Design: failureTestDesign,
	}
	_, err = setFailureCall(t, svc, failureTestSession, &v1.SetFailureRequest{
		Item: id, State: store.FailureClosed, Words: "Closed.", Maker: named,
	})
	wantFailureCode(t, "closed by a design named with no delegation", err, connect.CodeFailedPrecondition)

	items, err := st.FailureItems(t.Context(), store.FailureFilter{Repository: failureTestRepoA})
	if err != nil || len(items) != 1 || items[0].State != store.FailureOpen {
		t.Fatalf("item after the refusals = %+v, %v, want open", items, err)
	}
}

// TestTriageLedgerSlice_ListFailuresOpenAndSearch: ListFailures with open set and a search returns only the open items
// of the repository it names whose package, test, file, sign, kind or description holds the search, compared without
// case, each with its description. A closed item that matches, an open item that does not and a matching item of
// another repository are left out.
func TestTriageLedgerSlice_ListFailuresOpenAndSearch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	createFailureTestEpic(t, st, failureTestEpicA, failureTestRepoA)
	createFailureTestEpic(t, st, failureTestEpicB, failureTestRepoB)
	recordFailureTest(
		t,
		st,
		failureTestEpicA,
		"gate:1",
		failureTestIdentity("TestOne", "the Socket hung"),
		1_700_006_100,
	)
	recordFailureTest(t, st, failureTestEpicA, "gate:2", failureTestIdentity("TestTwo", "a wrong count"), 1_700_006_200)
	recordFailureTest(t, st, failureTestEpicA, "gate:3", failureTestIdentity("TestThree", "socket shut"), 1_700_006_300)
	recordFailureTest(t, st, failureTestEpicB, "gate:4", failureTestIdentity("TestFour", "socket elsewhere"),
		1_700_006_400)
	closed, err := st.FailureItems(ctx, store.FailureFilter{Repository: failureTestRepoA, Search: "TestThree"})
	if err != nil || len(closed) != 1 {
		t.Fatalf("items of TestThree = %+v, %v; want one", closed, err)
	}
	if err = st.SetFailure(ctx, closed[0].ID, store.FailureStateChange{State: store.FailureClosed, Words: "fixed"},
		time.Unix(1_700_006_500, 0)); err != nil {
		t.Fatalf("SetFailure: %v", err)
	}

	client := startFailureServer(t, st)
	listed, err := client.ListFailures(ctx, connect.NewRequest(&v1.ListFailuresRequest{
		Repository: failureTestRepoA, Open: true, Search: "SOCKET",
	}))
	if err != nil {
		t.Fatalf("ListFailures: %v", err)
	}
	items := listed.Msg.GetItems()
	if len(items) != 1 || items[0].GetIdentity().GetTest() != "TestOne" || items[0].GetState() != store.FailureOpen ||
		items[0].GetIdentity().GetDescription() != "the Socket hung" {
		t.Errorf("ListFailures(open, search SOCKET) = %v, want only TestOne, open, with its description", items)
	}
}
