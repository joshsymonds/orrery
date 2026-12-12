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

// TestDesignOrderSendsRemove checks that design_order sends remove when it is given true, with the edge it names, and
// sends it unset when it is not given.
func TestDesignOrderSendsRemove(t *testing.T) {
	t.Parallel()
	fake := &fakeDesigns{}
	p := designPeer(t, fake)
	const (
		first  = "synthetic-repo-1b2c3d4/remove-first"
		second = "synthetic-repo-2c3d4e5/remove-second"
	)
	removed := p.tool("design_order",
		`{"design":"design-remove","contract":"`+second+`","after":"`+first+`","remove":true}`)
	ordered := p.tool("design_order", `{"design":"design-remove","contract":"`+second+`","after":"`+first+`"}`)
	for _, outcome := range []toolOutcome{removed, ordered} {
		if outcome.isError {
			t.Fatalf("design_order refused: %s", outcome.text)
		}
	}

	orders := fake.calls().orders
	if len(orders) != 2 {
		t.Fatalf("order requests = %d, want 2", len(orders))
	}
	if got := orders[0]; !got.GetRemove() || got.GetContract() != second || len(got.GetAfter()) != 1 ||
		got.GetAfter()[0] != first {
		t.Errorf("remove request = %v, want remove set on the edge %s after %s", got, second, first)
	}
	if orders[1].GetRemove() {
		t.Errorf("order with no remove sent remove set")
	}
}
