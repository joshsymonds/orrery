package enginehost

import (
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestDesignOrderRemoveDeletesEdge checks that OrderDesign with remove set deletes the stored edge whatever reason it is
// given, replies with the design without it and with the contract's other edge as it was, and appends one 'unordered'
// line naming the contract and then the contract it no longer starts after, made by the caller's conversation.
func TestDesignOrderRemoveDeletesEdge(t *testing.T) {
	t.Parallel()
	st, _ := paneCallerStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	const design = "design-unorder"
	createDesign(t, server.designs, design, "Design unorder")
	const (
		first  = "synthetic-repo-1a2b3c4/unorder-first"
		second = "synthetic-repo-2b3c4d5/unorder-second"
		third  = "synthetic-repo-3c4d5e6/unorder-third"
	)
	storeDesignTestContract(t, st, design, first)
	storeDesignTestContract(t, st, design, second)
	storeDesignTestContract(t, st, design, third)
	order := connect.NewRequest(&v1.OrderDesignRequest{
		Design: design, Contract: third, After: []string{first, second}, Reason: "Third reads both",
	})
	headlessCaller(order.Header())
	if _, err := server.designs.OrderDesign(t.Context(), order); err != nil {
		t.Fatalf("OrderDesign: %v", err)
	}
	logged, err := st.DesignLog(t.Context(), design)
	if err != nil {
		t.Fatalf("DesignLog: %v", err)
	}

	remove := connect.NewRequest(&v1.OrderDesignRequest{
		Design: design, Contract: third, After: []string{first}, Reason: "ignored", Remove: true,
	})
	headlessCaller(remove.Header())
	reply, err := server.designs.OrderDesign(t.Context(), remove)
	if err != nil {
		t.Fatalf("OrderDesign remove: %v", err)
	}

	starts := designContract(reply.Msg.GetDesign(), third).GetStartsAfter()
	if len(starts) != 1 || starts[0].GetAfter() != second || starts[0].GetReason() != "Third reads both" {
		t.Errorf("reply serves %s starts after %v, want only %s with its reason", third, starts, second)
	}
	unordered := store.DesignLogLine{
		Design: design, Seq: int64(len(logged)) + 1, At: designTestAt().Unix(), Maker: store.LogMakerConversation,
		Session: contractTestHeadless, What: "unordered", IDs: []string{third, first},
	}
	wantDesignLog(t, st, design, append(logged, unordered))
}

// TestDesignOrderRemoveRefusesMissingEdge checks that OrderDesign with remove set refuses an edge that is not stored as
// not found with a message naming both contracts, refuses an unknown design as not found, and logs nothing.
func TestDesignOrderRemoveRefusesMissingEdge(t *testing.T) {
	t.Parallel()
	st, _ := paneCallerStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	const design = "design-unorder-refused"
	createDesign(t, server.designs, design, "Design unorder refused")
	const (
		first  = "synthetic-repo-4d5e6f7/unorder-first"
		second = "synthetic-repo-5e6f7a8/unorder-second"
	)
	storeDesignTestContract(t, st, design, first)
	storeDesignTestContract(t, st, design, second)
	logged, err := st.DesignLog(t.Context(), design)
	if err != nil {
		t.Fatalf("DesignLog: %v", err)
	}

	cases := []struct {
		name   string
		design string
		names  []string
	}{
		{name: "edge never stored", design: design, names: []string{second, first}},
		{name: "unknown design", design: "design-unknown"},
	}
	for _, tc := range cases {
		req := connect.NewRequest(&v1.OrderDesignRequest{
			Design: tc.design, Contract: second, After: []string{first}, Remove: true,
		})
		headlessCaller(req.Header())
		_, err := server.designs.OrderDesign(t.Context(), req)
		var connectErr *connect.Error
		if !errors.As(err, &connectErr) {
			t.Fatalf("%s: OrderDesign error = %v, want a Connect error", tc.name, err)
		}
		if connectErr.Code() != connect.CodeNotFound {
			t.Errorf("%s: code = %v, want %v", tc.name, connectErr.Code(), connect.CodeNotFound)
		}
		for _, id := range tc.names {
			if !strings.Contains(connectErr.Message(), id) {
				t.Errorf("%s: message %q does not name %s", tc.name, connectErr.Message(), id)
			}
		}
	}
	wantDesignLog(t, st, design, logged)
}
