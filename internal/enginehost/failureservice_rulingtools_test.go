package enginehost

import (
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// rulingToolsHangIdentity returns the identity of a synthetic hang in test, described by description.
func rulingToolsHangIdentity(test, description string) store.FailureIdentity {
	identity := failureTestIdentity(test, description)
	identity.Kind = store.FailureKindHang
	return identity
}

// listedTests returns the sorted tests of the items a ListFailures answer lists.
func listedTests(items []*v1.FailureItem) []string {
	tests := make([]string, 0, len(items))
	for _, item := range items {
		tests = append(tests, item.GetIdentity().GetTest())
	}
	slices.Sort(tests)
	return tests
}

// TestRulingTools_FailureListKindHang checks that ListFailures with kind hang lists only the open hang item, leaving
// out a closed hang item and an open assertion item whose description holds the word change. The search hang does
// answer that assertion item, since change holds hang, which is why the request needs a kind.
func TestRulingTools_FailureListKindHang(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	createFailureTestEpic(t, st, failureTestEpicA, failureTestRepoA)
	recordFailureTest(t, st, failureTestEpicA, "gate:open-hang",
		rulingToolsHangIdentity("TestHangOpen", "the socket stalled"), 1_700_006_100)
	recordFailureTest(t, st, failureTestEpicA, "gate:closed-hang",
		rulingToolsHangIdentity("TestHangClosed", "the socket stalled too"), 1_700_006_200)
	recordFailureTest(t, st, failureTestEpicA, "gate:assertion",
		failureTestIdentity("TestAssertChange", "a change broke a count"), 1_700_006_300)
	closed, err := st.FailureItems(ctx, store.FailureFilter{Repository: failureTestRepoA, Search: "TestHangClosed"})
	if err != nil || len(closed) != 1 {
		t.Fatalf("items of TestHangClosed = %+v, %v; want one", closed, err)
	}
	if err = st.SetFailure(ctx, closed[0].ID, store.FailureStateChange{State: store.FailureClosed, Words: "fixed"},
		time.Unix(1_700_006_400, 0)); err != nil {
		t.Fatalf("SetFailure: %v", err)
	}

	client := startFailureServer(t, st)
	byKind, err := client.ListFailures(ctx, connect.NewRequest(&v1.ListFailuresRequest{
		Repository: failureTestRepoA, Open: true, Kind: "hang",
	}))
	if err != nil {
		t.Fatalf("ListFailures(open, kind hang): %v", err)
	}
	if got, want := listedTests(byKind.Msg.GetItems()), []string{"TestHangOpen"}; !slices.Equal(got, want) {
		t.Errorf("ListFailures(open, kind hang) lists %v, want %v", got, want)
	}

	bySearch, err := client.ListFailures(ctx, connect.NewRequest(&v1.ListFailuresRequest{
		Repository: failureTestRepoA, Open: true, Search: "hang",
	}))
	if err != nil {
		t.Fatalf("ListFailures(open, search hang): %v", err)
	}
	want := []string{"TestAssertChange", "TestHangOpen"}
	if got := listedTests(bySearch.Msg.GetItems()); !slices.Equal(got, want) {
		t.Errorf("ListFailures(open, search hang) lists %v, want %v", got, want)
	}
}
