package enginehost

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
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
	if err := st.CreateEpic(t.Context(), store.EpicRow{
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

// TestFailureLedgerReads_ServiceUnknownItem checks that GetFailure and ReopenFailure refuse an id no item has as
// NotFound.
func TestFailureLedgerReads_ServiceUnknownItem(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	createFailureTestEpic(t, st, failureTestEpicA, failureTestRepoA)
	recordFailureTest(t, st, failureTestEpicA, "gate:one", failureTestIdentity("TestSynthetic", "boom"), 1_700_006_100)
	client := startFailureServer(t, st)

	_, err := client.GetFailure(ctx, connect.NewRequest(&v1.GetFailureRequest{Item: failureTestMissing}))
	wantFailureCode(t, "GetFailure of an unknown item", err, connect.CodeNotFound)
	_, err = client.ReopenFailure(ctx, connect.NewRequest(&v1.ReopenFailureRequest{
		Item: failureTestMissing, Words: "Reopened by the owner.",
	}))
	wantFailureCode(t, "ReopenFailure of an unknown item", err, connect.CodeNotFound)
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
	_, err = client.ReopenFailure(ctx, connect.NewRequest(&v1.ReopenFailureRequest{Item: 1, Words: "Reopened."}))
	wantFailureCode(t, "ReopenFailure with no ledger", err, connect.CodeUnavailable)
}

// TestFailureLedgerRecordsAndJoins_ServiceReopenKeepsWords checks that a second record of a failure joins its item,
// that ReopenFailure moves a closed item back to open with the words given and answers it with its occurrences kept,
// and that blank words are refused as InvalidArgument and change nothing.
func TestFailureLedgerRecordsAndJoins_ServiceReopenKeepsWords(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	createFailureTestEpic(t, st, failureTestEpicA, failureTestRepoA)
	identity := failureTestIdentity("TestSynthetic", "boom")
	recordFailureTest(t, st, failureTestEpicA, "gate:one", identity, 1_700_006_100)
	recordFailureTest(t, st, failureTestEpicA, "gate:two", identity, 1_700_006_200)
	listed, err := st.FailureItems(ctx, failureTestRepoA)
	if err != nil || len(listed) != 1 || listed[0].Occurrences != 2 {
		t.Fatalf("FailureItems of %s = %d items, %v, want one item with 2 occurrences",
			failureTestRepoA, len(listed), err)
	}
	id := listed[0].ID
	closedAt := time.Unix(1_700_006_300, 0)
	if err = st.SetFailureState(ctx, id, store.FailureClosed, "Closed by the owner.", closedAt); err != nil {
		t.Fatalf("SetFailureState closed: %v", err)
	}
	client := startFailureServer(t, st)

	_, err = client.ReopenFailure(ctx, connect.NewRequest(&v1.ReopenFailureRequest{Item: id, Words: " \t"}))
	wantFailureCode(t, "ReopenFailure with blank words", err, connect.CodeInvalidArgument)
	stillClosed, err := st.FailureItems(ctx, failureTestRepoA)
	if err != nil || stillClosed[0].State != store.FailureClosed || stillClosed[0].Words != "Closed by the owner." {
		t.Fatalf("after a refused reopen the item is %q with words %q, %v, want closed", stillClosed[0].State,
			stillClosed[0].Words, err)
	}

	const words = "Reopened: the gate still fails."
	reopened, err := client.ReopenFailure(ctx, connect.NewRequest(&v1.ReopenFailureRequest{Item: id, Words: words}))
	if err != nil {
		t.Fatalf("ReopenFailure: %v", err)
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
