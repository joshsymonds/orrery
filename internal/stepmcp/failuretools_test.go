package stepmcp

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// fakeFailures answers the failure calls with the configured replies and records each request.
type fakeFailures struct {
	mu        sync.Mutex
	lists     []*v1.ListFailuresRequest
	gets      []*v1.GetFailureRequest
	sets      []*v1.SetFailureRequest
	listReply *v1.ListFailuresResponse
	getReply  *v1.GetFailureResponse
	setReply  *v1.SetFailureResponse
	err       error
}

func (f *fakeFailures) ListFailures(
	_ context.Context,
	req *connect.Request[v1.ListFailuresRequest],
) (*connect.Response[v1.ListFailuresResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists = append(f.lists, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.listReply), nil
}

func (f *fakeFailures) GetFailure(
	_ context.Context,
	req *connect.Request[v1.GetFailureRequest],
) (*connect.Response[v1.GetFailureResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets = append(f.gets, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.getReply), nil
}

func (f *fakeFailures) SetFailure(
	_ context.Context,
	req *connect.Request[v1.SetFailureRequest],
) (*connect.Response[v1.SetFailureResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets = append(f.sets, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.setReply), nil
}

// setRequests is a copy of the SetFailure requests the fake received.
func (f *fakeFailures) setRequests() []*v1.SetFailureRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sets)
}

// listRequests is a copy of the ListFailures requests the fake received.
func (f *fakeFailures) listRequests() []*v1.ListFailuresRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.lists)
}

// getRequests is a copy of the GetFailure requests the fake received.
func (f *fakeFailures) getRequests() []*v1.GetFailureRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.gets)
}

// sampleFailureItem is a ledger item with its fields set to values distinct from each other.
func sampleFailureItem() *v1.FailureItem {
	return &v1.FailureItem{
		Id:         7,
		Repository: "orrery",
		Identity: &v1.FailureIdentity{
			Package:     "internal/store",
			Test:        "TestOpenStore",
			File:        "internal/store/store_test.go",
			Sign:        "want 2, got 3",
			Kind:        "assertion",
			Description: "the count is wrong",
		},
		State:           "open",
		Words:           "seen twice",
		OccurrenceCount: 2,
		Newest: &v1.FailureOccurrence{
			Id:          12,
			Epic:        testEpicID,
			Source:      "gate",
			Commit:      testRevision,
			Ruling:      "unrelated",
			KeyLines:    "--- FAIL: TestOpenStore",
			Description: "the count is wrong",
			Created:     1700000200,
		},
		Created: 1700000000,
		Changed: 1700000200,
	}
}

func TestFailureLedgerReads_MCPFailureList(t *testing.T) {
	t.Parallel()
	listed := &v1.ListFailuresResponse{Items: []*v1.FailureItem{sampleFailureItem()}}

	t.Run("sends the repository and returns the items as protobuf JSON", func(t *testing.T) {
		t.Parallel()
		fake := &fakeFailures{listReply: listed}
		p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(fake))

		outcome := p.tool("failure_list", `{"repository":"orrery"}`)

		if outcome.isError {
			t.Fatalf("failure_list returned an error: %s", outcome.text)
		}
		calls := fake.listRequests()
		want := &v1.ListFailuresRequest{Repository: "orrery"}
		if len(calls) != 1 || !proto.Equal(calls[0], want) {
			t.Fatalf("ListFailures requests = %v, want %v", calls, want)
		}
		var got v1.ListFailuresResponse
		unmarshalResult(t, outcome.text, &got)
		if !proto.Equal(&got, listed) {
			t.Fatalf("failure_list result = %s, want the items", outcome.text)
		}
	})

	t.Run("an omitted repository sends an empty one, which lists every repository", func(t *testing.T) {
		t.Parallel()
		fake := &fakeFailures{listReply: listed}
		p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(fake))

		outcome := p.tool("failure_list", `{}`)

		if outcome.isError {
			t.Fatalf("failure_list returned an error: %s", outcome.text)
		}
		calls := fake.listRequests()
		if len(calls) != 1 || calls[0].GetRepository() != "" {
			t.Fatalf("ListFailures requests = %v, want one with an empty repository", calls)
		}
	})

	t.Run("an empty ledger emits an empty items array", func(t *testing.T) {
		t.Parallel()
		p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(&fakeFailures{listReply: &v1.ListFailuresResponse{}}))

		outcome := p.tool("failure_list", `{"repository":"orrery"}`)

		if outcome.isError {
			t.Fatalf("failure_list returned an error: %s", outcome.text)
		}
		items, ok := decodeObject(t, outcome.text)["items"].([]any)
		if !ok || len(items) != 0 {
			t.Fatalf("failure_list result = %s, want an explicit empty items array", outcome.text)
		}
	})

	t.Run("a failed call is a tool error with its text", func(t *testing.T) {
		t.Parallel()
		p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(&fakeFailures{err: errors.New("ledger is down")}))

		outcome := p.tool("failure_list", `{}`)

		if !outcome.isError || outcome.text != "ledger is down" {
			t.Fatalf("failure_list = %+v, want a tool error with the call's text", outcome)
		}
	})

	t.Run("an unknown key is refused", func(t *testing.T) {
		t.Parallel()
		fake := &fakeFailures{listReply: listed}
		p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(fake))

		outcome := p.tool("failure_list", `{"repo":"orrery"}`)

		if !outcome.isError || !strings.Contains(outcome.text, "decode arguments") {
			t.Fatalf("failure_list = %+v, want a refusal of the unknown key", outcome)
		}
		if calls := fake.listRequests(); len(calls) != 0 {
			t.Fatalf("ListFailures requests = %v, want none for a refused call", calls)
		}
	})

	t.Run("without a Failures client the ledger is unavailable", func(t *testing.T) {
		t.Parallel()
		p := newPeerWithEvidence(t, nil, nil, nil)

		outcome := p.tool("failure_list", `{}`)

		if !outcome.isError || !strings.Contains(outcome.text, "ledger is unavailable") {
			t.Fatalf("failure_list = %+v, want a tool error that the ledger is unavailable", outcome)
		}
	})
}

func TestFailureLedgerReads_MCPFailureGet(t *testing.T) {
	t.Parallel()
	got := &v1.GetFailureResponse{
		Item: sampleFailureItem(),
		Occurrences: []*v1.FailureOccurrence{
			{Id: 11, Epic: testEpicID, Source: "gate", Commit: testRevision, Ruling: "unrelated", Created: 1700000000},
			{Id: 12, Epic: testEpicID, Source: "gate", Commit: testRevision, Ruling: "unrelated", Created: 1700000200},
		},
	}

	t.Run("sends the item and returns it with its occurrences as protobuf JSON", func(t *testing.T) {
		t.Parallel()
		fake := &fakeFailures{getReply: got}
		p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(fake))

		outcome := p.tool("failure_get", `{"item":7}`)

		if outcome.isError {
			t.Fatalf("failure_get returned an error: %s", outcome.text)
		}
		calls := fake.getRequests()
		want := &v1.GetFailureRequest{Item: 7}
		if len(calls) != 1 || !proto.Equal(calls[0], want) {
			t.Fatalf("GetFailure requests = %v, want %v", calls, want)
		}
		var answer v1.GetFailureResponse
		unmarshalResult(t, outcome.text, &answer)
		if !proto.Equal(&answer, got) {
			t.Fatalf("failure_get result = %s, want the item and its occurrences", outcome.text)
		}
	})

	t.Run("a missing item is refused before the item is read", func(t *testing.T) {
		t.Parallel()
		fake := &fakeFailures{getReply: got}
		p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(fake))

		outcome := p.tool("failure_get", `{}`)

		if !outcome.isError || outcome.text != "item is required" {
			t.Fatalf("failure_get = %+v, want a tool error that item is required", outcome)
		}
		if calls := fake.getRequests(); len(calls) != 0 {
			t.Fatalf("GetFailure requests = %v, want none for a refused call", calls)
		}
	})

	t.Run("a failed call is a tool error with its text", func(t *testing.T) {
		t.Parallel()
		p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(&fakeFailures{err: errors.New("no such item")}))

		outcome := p.tool("failure_get", `{"item":99}`)

		if !outcome.isError || outcome.text != "no such item" {
			t.Fatalf("failure_get = %+v, want a tool error with the call's text", outcome)
		}
	})

	t.Run("an unknown key is refused", func(t *testing.T) {
		t.Parallel()
		fake := &fakeFailures{getReply: got}
		p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(fake))

		outcome := p.tool("failure_get", `{"item":7,"id":7}`)

		if !outcome.isError || !strings.Contains(outcome.text, "decode arguments") {
			t.Fatalf("failure_get = %+v, want a refusal of the unknown key", outcome)
		}
		if calls := fake.getRequests(); len(calls) != 0 {
			t.Fatalf("GetFailure requests = %v, want none for a refused call", calls)
		}
	})

	t.Run("without a Failures client the ledger is unavailable", func(t *testing.T) {
		t.Parallel()
		p := newPeerWithEvidence(t, nil, nil, nil)

		outcome := p.tool("failure_get", `{"item":7}`)

		if !outcome.isError || !strings.Contains(outcome.text, "ledger is unavailable") {
			t.Fatalf("failure_get = %+v, want a tool error that the ledger is unavailable", outcome)
		}
	})
}

// TestFailureSetToolFailureState_SendsEachState checks that failure_set sends an item, the state it moves it to and its
// words to SetFailure, for each of the four states.
func TestFailureSetToolFailureState_SendsEachState(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"open", "fixing", "closed", "set_aside"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			fake := &fakeFailures{setReply: &v1.SetFailureResponse{Item: sampleFailureItem()}}
			p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(fake))

			outcome := p.tool("failure_set",
				`{"item":7,"state":"`+state+`","words":"Moved by the owner.","maker":"owner_serve"}`)

			if outcome.isError {
				t.Fatalf("failure_set returned an error: %s", outcome.text)
			}
			calls := fake.setRequests()
			want := &v1.SetFailureRequest{
				Item: 7, State: state, Words: "Moved by the owner.", Maker: &v1.FailureMaker{Kind: "owner_serve"},
			}
			if len(calls) != 1 || !proto.Equal(calls[0], want) {
				t.Fatalf("SetFailure requests = %v, want %v", calls, want)
			}
		})
	}
}

// TestFailureSetToolFailureState_SendsMakerAndEpic checks that failure_set sends the epic fixing an item and the maker
// its flat fields name, for each kind of maker.
func TestFailureSetToolFailureState_SendsMakerAndEpic(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args string
		want *v1.SetFailureRequest
	}{
		{
			name: "fixing names its epic",
			args: `{"item":7,"state":"fixing","words":"Fixing in the tip.","epic":"orrery/fix","maker":"owner_serve"}`,
			want: &v1.SetFailureRequest{
				Item: 7, State: "fixing", Words: "Fixing in the tip.", Epic: "orrery/fix",
				Maker: &v1.FailureMaker{Kind: "owner_serve"},
			},
		},
		{
			name: "owner_conversation sends the owner's quote",
			args: `{"item":7,"state":"open","words":"Reopened.","maker":"owner_conversation","quote":"Reopen it."}`,
			want: &v1.SetFailureRequest{
				Item: 7, State: "open", Words: "Reopened.",
				Maker: &v1.FailureMaker{Kind: "owner_conversation", Quote: "Reopen it."},
			},
		},
		{
			name: "conversation sends its reason, design and delegation",
			args: `{"item":7,"state":"set_aside","words":"Set aside.","maker":"conversation",` +
				`"reason":"The gate is flaky.","design":"synthetic-design","delegation":3}`,
			want: &v1.SetFailureRequest{
				Item: 7, State: "set_aside", Words: "Set aside.",
				Maker: &v1.FailureMaker{
					Kind: "conversation", Reason: "The gate is flaky.", Design: "synthetic-design", Delegation: 3,
				},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeFailures{setReply: &v1.SetFailureResponse{Item: sampleFailureItem()}}
			p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(fake))

			outcome := p.tool("failure_set", tc.args)

			if outcome.isError {
				t.Fatalf("failure_set returned an error: %s", outcome.text)
			}
			calls := fake.setRequests()
			if len(calls) != 1 || !proto.Equal(calls[0], tc.want) {
				t.Fatalf("SetFailure requests = %v, want %v", calls, tc.want)
			}
		})
	}
}

// TestFailureSetToolFailureState_ReturnsItemAsJSON checks that failure_set answers with the item it moved, as protobuf
// JSON, with its fixing epic and its maker.
func TestFailureSetToolFailureState_ReturnsItemAsJSON(t *testing.T) {
	t.Parallel()
	moved := sampleFailureItem()
	moved.State = "fixing"
	moved.FixingEpic = testEpicID
	moved.Maker = &v1.FailureMaker{
		Kind: "conversation", Reason: "The owner asked for the fix.", Design: "synthetic-design", Delegation: 3,
		DelegationWords: "Fix what the gate keeps reporting.",
	}
	fake := &fakeFailures{setReply: &v1.SetFailureResponse{Item: moved}}
	p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(fake))

	outcome := p.tool("failure_set",
		`{"item":7,"state":"fixing","words":"Fixing.","epic":"`+testEpicID+`","maker":"conversation",`+
			`"reason":"The owner asked for the fix.","design":"synthetic-design","delegation":3}`)

	if outcome.isError {
		t.Fatalf("failure_set returned an error: %s", outcome.text)
	}
	var answer v1.SetFailureResponse
	unmarshalResult(t, outcome.text, &answer)
	if !proto.Equal(answer.GetItem(), moved) {
		t.Fatalf("failure_set result = %s, want the item moved", outcome.text)
	}
}

// TestFailureSetToolFailureState_GetShowsMaker checks that failure_get returns an item's fixing epic and the maker it was
// moved with, with the design, the delegation and the delegation's words.
func TestFailureSetToolFailureState_GetShowsMaker(t *testing.T) {
	t.Parallel()
	item := sampleFailureItem()
	item.State = "fixing"
	item.FixingEpic = testEpicID
	item.Maker = &v1.FailureMaker{
		Kind: "conversation", Reason: "The owner decided.", Design: "synthetic-design", Delegation: 3,
		DelegationWords: "Fix what the gate keeps reporting.",
	}
	fake := &fakeFailures{getReply: &v1.GetFailureResponse{Item: item}}
	p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(fake))

	outcome := p.tool("failure_get", `{"item":7}`)

	if outcome.isError {
		t.Fatalf("failure_get returned an error: %s", outcome.text)
	}
	var answer v1.GetFailureResponse
	unmarshalResult(t, outcome.text, &answer)
	if answer.GetItem().GetFixingEpic() != testEpicID || !proto.Equal(answer.GetItem().GetMaker(), item.GetMaker()) {
		t.Fatalf("failure_get result = %s, want the fixing epic and the maker", outcome.text)
	}
}

// TestFailureSetToolFailureState_RefusesMissingItemAndBlankWords checks that failure_set refuses a call with no item,
// or with words that are empty or blank, before it calls SetFailure.
func TestFailureSetToolFailureState_RefusesMissingItemAndBlankWords(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args string
		want string
	}{
		{"no item", `{"state":"closed","words":"Closed.","maker":"owner_serve"}`, "item is required"},
		{"empty words", `{"item":7,"state":"closed","words":"","maker":"owner_serve"}`, "words is required"},
		{"blank words", `{"item":7,"state":"closed","words":" \t","maker":"owner_serve"}`, "words is required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeFailures{setReply: &v1.SetFailureResponse{Item: sampleFailureItem()}}
			p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(fake))

			outcome := p.tool("failure_set", tc.args)

			if !outcome.isError || outcome.text != tc.want {
				t.Fatalf("failure_set = %+v, want a tool error that says %q", outcome, tc.want)
			}
			if calls := fake.setRequests(); len(calls) != 0 {
				t.Fatalf("SetFailure requests = %v, want none for a refused call", calls)
			}
		})
	}
}

// TestFailureSetToolFailureState_PassesRefusalThrough checks that a refusal SetFailure makes, such as a delegation the
// design does not hold, is the tool's error text.
func TestFailureSetToolFailureState_PassesRefusalThrough(t *testing.T) {
	t.Parallel()
	refusal := connect.NewError(connect.CodeFailedPrecondition,
		errors.New("maker: design synthetic-design holds no delegation 9"))
	fake := &fakeFailures{err: refusal}
	p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(fake))

	outcome := p.tool("failure_set",
		`{"item":7,"state":"set_aside","words":"Set aside.","maker":"conversation","reason":"Flaky.",`+
			`"design":"synthetic-design","delegation":9}`)

	if !outcome.isError || !strings.Contains(outcome.text, "maker: design synthetic-design holds no delegation 9") {
		t.Fatalf("failure_set = %+v, want a tool error with the refusal", outcome)
	}
	if calls := fake.setRequests(); len(calls) != 1 {
		t.Fatalf("SetFailure requests = %v, want the one call refused", calls)
	}
}

// TestFailureSetToolFailureState_RefusesUnknownKeyAndNoLedger checks that failure_set refuses an unknown key before it
// calls SetFailure, and that without a Failures client it is unavailable.
func TestFailureSetToolFailureState_RefusesUnknownKeyAndNoLedger(t *testing.T) {
	t.Parallel()
	t.Run("an unknown key is refused", func(t *testing.T) {
		t.Parallel()
		fake := &fakeFailures{setReply: &v1.SetFailureResponse{Item: sampleFailureItem()}}
		p := newPeerWithEvidence(t, nil, nil, nil, WithFailures(fake))

		outcome := p.tool("failure_set",
			`{"item":7,"state":"closed","words":"Closed.","maker":"owner_serve","id":7}`)

		if !outcome.isError || !strings.Contains(outcome.text, "decode arguments") {
			t.Fatalf("failure_set = %+v, want a refusal of the unknown key", outcome)
		}
		if calls := fake.setRequests(); len(calls) != 0 {
			t.Fatalf("SetFailure requests = %v, want none for a refused call", calls)
		}
	})

	t.Run("without a Failures client the ledger is unavailable", func(t *testing.T) {
		t.Parallel()
		p := newPeerWithEvidence(t, nil, nil, nil)

		outcome := p.tool("failure_set",
			`{"item":7,"state":"closed","words":"Closed.","maker":"owner_serve"}`)

		if !outcome.isError || !strings.Contains(outcome.text, "ledger is unavailable") {
			t.Fatalf("failure_set = %+v, want a tool error that the ledger is unavailable", outcome)
		}
	})
}
