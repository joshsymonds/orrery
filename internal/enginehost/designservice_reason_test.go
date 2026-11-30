package enginehost

import (
	"slices"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// TestStartAfterReasonOrderServed checks that OrderDesign stores the reason it is given with each edge, that GetDesign
// and ListDesigns serve each edge with its reason, that an edge ordered with no reason is served with "", and that
// ordering a stored edge again with a reason sets it.
func TestStartAfterReasonOrderServed(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	const design = "design-reason"
	createDesign(t, server.designs, design, "Design reason")
	const (
		first  = "synthetic-repo-6b7c8d9/reason-first"
		second = "synthetic-repo-7c8d9e0/reason-second"
		third  = "synthetic-repo-8d9e0f1/reason-third"
	)
	const secondReason, thirdReason = "Second reads the first's schema", "Third waits for the first"
	storeDesignTestContract(t, st, design, first)
	storeDesignTestContract(t, st, design, second)
	storeDesignTestContract(t, st, design, third)

	order := func(contract, reason string) {
		t.Helper()
		_, err := server.designs.OrderDesign(t.Context(), connect.NewRequest(&v1.OrderDesignRequest{
			Design: design, Contract: contract, After: []string{first}, Reason: reason,
		}))
		if err != nil {
			t.Fatalf("OrderDesign %s after %s with reason %q: %v", contract, first, reason, err)
		}
	}
	// checkStarts reads the design through GetDesign and through ListDesigns, and fails the test unless each reads
	// want as the edges each contract starts after.
	checkStarts := func(stage string, want map[string][]*v1.StoredDesignEdge) {
		t.Helper()
		got, err := server.designs.GetDesign(t.Context(), connect.NewRequest(&v1.GetDesignRequest{Id: design}))
		if err != nil {
			t.Fatalf("%s: GetDesign: %v", stage, err)
		}
		listed, err := server.designs.ListDesigns(t.Context(), connect.NewRequest(&v1.ListDesignsRequest{}))
		if err != nil {
			t.Fatalf("%s: ListDesigns: %v", stage, err)
		}
		var listedDesign *v1.StoredDesign
		for _, stored := range listed.Msg.GetDesigns() {
			if stored.GetId() == design {
				listedDesign = stored
			}
		}
		views := []struct {
			name   string
			stored *v1.StoredDesign
		}{{"GetDesign", got.Msg.GetDesign()}, {"ListDesigns", listedDesign}}
		for _, view := range views {
			if view.stored == nil {
				t.Fatalf("%s: ListDesigns does not list design %s", stage, design)
			}
			for _, id := range []string{first, second, third} {
				starts := designContract(view.stored, id).GetStartsAfter()
				if !slices.EqualFunc(starts, want[id], func(a, b *v1.StoredDesignEdge) bool {
					return proto.Equal(a, b)
				}) {
					t.Errorf("%s: %s serves %s starts after %v, want %v", stage, view.name, id, starts, want[id])
				}
			}
		}
	}

	order(second, secondReason)
	order(third, "")
	checkStarts("ordered with and without a reason", map[string][]*v1.StoredDesignEdge{
		second: {{After: first, Reason: secondReason}},
		third:  {{After: first}},
	})

	order(third, thirdReason)
	order(second, "")
	checkStarts("ordered again with a reason and with none", map[string][]*v1.StoredDesignEdge{
		second: {{After: first, Reason: secondReason}},
		third:  {{After: first, Reason: thirdReason}},
	})
}
