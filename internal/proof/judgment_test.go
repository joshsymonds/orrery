package proof

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestProofJudgmentInterfaces(t *testing.T) {
	t.Run("context_page", func(t *testing.T) {
		req := &v1.ProofsGetRequest{
			Version: Version,
			Selector: &v1.ProofsGetRequest_Context{
				Context: &v1.ProofsGetRequest_ContextSelector{Section: "claims"},
			},
		}
		page := &v1.ProofsGetResponse{Version: Version, Context: &v1.ProofsGetResponse_ContextPage{}}
		if !ContextAnswered(req, page) || ContextAnswered(req, &v1.ProofsGetResponse{Version: Version}) {
			t.Fatal("expected only a response with a context page to answer the selector")
		}
	})
	t.Run("consumer_slots", func(t *testing.T) {
		keys := map[string]bool{}
		for _, slot := range []*uint32{nil, proto.Uint32(0), proto.Uint32(1), proto.Uint32(2)} {
			receiver := &v1.ProofRecord_Consumer{Scope: &v1.ProofRecord_Scope{Change: "c"}, Task: "T1", Slot: slot}
			key, err := ConsumerKey(receiver)
			if err != nil || keys[key] {
				t.Fatalf("lost slot presence or identity %v (%v)", receiver, err)
			}
			keys[key] = true
		}
	})
	t.Run("selection_and_review", testSelectionAndReview)
	t.Run("unknown_cost", testHistoryCost)
	t.Run("unavailable_reader", func(t *testing.T) {
		var reader Reader = Unavailable{}
		var selector Selector = Unavailable{}
		var reviewer WitnessReviewer = Unavailable{}
		if page, err := reader.ReadProofs(t.Context(), Access{}, nil); page != nil || !errors.Is(err, ErrUnavailable) {
			t.Fatal(page, err)
		}
		if choice, err := selector.Select(
			t.Context(),
			SelectionInput{},
		); choice != nil ||
			!errors.Is(err, ErrUnavailable) {
			t.Fatal(choice, err)
		}
		if result, err := reviewer.Review(
			t.Context(),
			ReviewInput{},
		); result != nil ||
			!errors.Is(err, ErrUnavailable) {
			t.Fatal(result, err)
		}
	})
}

func testSelectionAndReview(t *testing.T) {
	receiver := &v1.ProofRecord_Consumer{Slot: proto.Uint32(0), Phase: "red"}
	request := &Record{
		Actor: "reviewer",
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Receiver: receiver,
			Operation: &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{
				ExpectationIds: []string{"red"}, ObservationIds: []string{"obs"},
			}},
		}},
	}
	pair := &v1.ProofRecord_Verdicts{
		Receiver: proto.CloneOf(receiver),
		Execution: &v1.ProofRecord_Verdict{
			Outcome: v1.ProofRecord_OUTCOME_FAILED, Reason: "nonzero exit",
			ExpectationIds: []string{"red"}, ObservationIds: []string{"obs"}, Members: []string{"test"},
		},
		Assertion: &v1.ProofRecord_Verdict{
			Outcome: v1.ProofRecord_OUTCOME_SUCCEEDED, Reason: "expected red",
			ExpectationIds: []string{"red"}, ObservationIds: []string{"obs"}, Members: []string{"test"},
		},
	}
	if err := validatePair(pair, request, "test"); err != nil {
		t.Fatal(err)
	}
	if pair.Execution.Actor != request.Actor || pair.Assertion.Actor != request.Actor ||
		pair.Execution.Outcome != v1.ProofRecord_OUTCOME_FAILED ||
		pair.Assertion.Outcome != v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Fatalf("expected attributed failure and successful assertion, got %v", pair)
	}

	wrongSlot := proto.CloneOf(pair)
	wrongSlot.Receiver.Slot = nil
	if err := validatePair(wrongSlot, request, "test"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("missing receiver slot: got %v, want ErrForbidden", err)
	}
	pair.Assertion.ExpectationIds = []string{"green"}
	if err := validatePair(pair, request, "test"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unrelated assertion: got %v, want ErrForbidden", err)
	}
}

type historyReader struct {
	t         *testing.T
	principal Principal
}

func (r historyReader) ReadProofs(
	_ context.Context, access Access, query *v1.ProofsGetRequest,
) (*v1.ProofsGetResponse, error) {
	r.t.Helper()
	if access.Principal != r.principal || query.GetChange() != "c" || query.GetVersion() != Version {
		r.t.Fatalf("unexpected scope for %v: %v", access.Principal, query)
	}
	page := &v1.ProofsGetResponse{Version: Version, Snapshot: "s", Context: &v1.ProofsGetResponse_ContextPage{}}
	selector := query.GetContext()
	if selector.GetSection() == "index" && query.GetSnapshot() == "" && query.GetContinuation() == "" {
		return page, nil
	}
	if selector.GetSection() != "history" || selector.GetFocus() != "attempt" || query.GetSnapshot() != "s" {
		r.t.Fatalf("expected pinned attempt history, got %v", query)
	}
	cost := &v1.ProofRecord_Cost{CpuMicros: proto.Int64(0), MeasuredBy: "host"}
	switch query.GetContinuation() {
	case "":
		page.Continuation = "next"
	case "next":
		page.Snapshot = "changed"
		cost.UsdMicros = proto.Int64(42)
	default:
		r.t.Fatalf("unexpected continuation: %v", query)
	}
	page.Context.Entries = []*v1.ProofsGetResponse_Entry{{
		Fact: &v1.ProofsGetResponse_Entry_History{History: &v1.ProofsGetResponse_History{Cost: cost}},
	}}
	return page, nil
}

func testHistoryCost(t *testing.T) {
	reader := historyReader{t: t, principal: Principal{Kind: "step", ID: "selector"}}
	root := &v1.ProofsGetRequest{Version: Version, Root: &v1.ProofsGetRequest_Change{Change: "c"}}
	role, err := BuildContext(t.Context(), reader, Access{Principal: reader.principal}, "selection", root)
	if err != nil {
		t.Fatal(err)
	}
	page, err := role.Page(t.Context(), "history", "attempt", "")
	if err != nil || len(page.GetContext().GetEntries()) != 1 || page.GetContinuation() != "next" {
		t.Fatalf("expected first history page, got %v (%v)", page, err)
	}
	cost := page.Context.Entries[0].GetHistory().GetCost()
	if cost == nil || cost.CpuMicros == nil || *cost.CpuMicros != 0 || cost.UsdMicros != nil ||
		cost.ElapsedMicros != nil {
		t.Fatalf("expected measured zero CPU and unknown price and elapsed time, got %v", cost)
	}
	stale, err := role.Page(t.Context(), "history", "attempt", page.Continuation)
	if stale != nil || !errors.Is(err, ErrStale) {
		t.Fatalf("changed snapshot must return no history and ErrStale, got %v (%v)", stale, err)
	}
}
