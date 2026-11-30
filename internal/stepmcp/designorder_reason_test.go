package stepmcp

import "testing"

// TestStartAfterReasonOrderSendsReason checks that design_order sends the reason it is given with the edge it orders,
// and sends "" when it is given none.
func TestStartAfterReasonOrderSendsReason(t *testing.T) {
	t.Parallel()
	fake := &fakeDesigns{}
	p := designPeer(t, fake)
	const (
		first  = "synthetic-repo-9e0f1a2/reason-first"
		second = "synthetic-repo-0f1a2b3/reason-second"
		reason = "Second needs the first's schema"
	)
	withReason := p.tool("design_order",
		`{"design":"design-reason","contract":"`+second+`","after":"`+first+`","reason":"`+reason+`"}`)
	withoutReason := p.tool("design_order",
		`{"design":"design-reason","contract":"`+second+`","after":"`+first+`"}`)
	for _, outcome := range []toolOutcome{withReason, withoutReason} {
		if outcome.isError {
			t.Fatalf("design_order refused: %s", outcome.text)
		}
	}

	orders := fake.calls().orders
	if len(orders) != 2 {
		t.Fatalf("order requests = %d, want 2", len(orders))
	}
	if got := orders[0].GetReason(); got != reason {
		t.Errorf("order with a reason sent reason %q, want %q", got, reason)
	}
	if got := orders[1].GetReason(); got != "" {
		t.Errorf("order with no reason sent reason %q, want none", got)
	}
}
