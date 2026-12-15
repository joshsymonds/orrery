package hostrelay

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR9_ClientServicePorts(t *testing.T) {
	s := ClientSession{Version: ClientProtocol, Generation: "first", Host: "node", Incarnation: "device"}
	a := serviceAttempt(t, s)
	child := ClientChild{PID: 24, Start: 75, Group: 24}
	event := ClientReply{Session: s, Operation: ClientRedeem, Record: ClientRecord{
		Attempt: a, Child: child, State: ClientExited, EventID: "exit-1",
	}}
	events, err := NewClientEvents(s)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("incomplete", testIncompleteClientService)
	t.Run("wrong-session", func(t *testing.T) {
		stale := event
		stale.Session.Generation = "previous"
		if events.Redeem(stale, a, child) == nil {
			t.Fatal("accepted previous generation")
		}
		testClientReconnect(t, s, a)
	})
	t.Run("altered-attempt", func(t *testing.T) {
		changed := event
		changed.Record.Attempt.Use.Attempt.AttemptID = "other"
		if events.Redeem(changed, a, child) == nil {
			t.Fatal("accepted changed attempt")
		}
		changed = event
		changed.Record.Child.Start++
		if events.Redeem(changed, a, child) == nil {
			t.Fatal("accepted reused child PID")
		}
	})
	t.Run("handoff", func(t *testing.T) {
		handoff := ClientHandoff{
			Version:   ClientProtocol,
			GrantID:   a.Use.Attempt.GrantID,
			RequestID: a.Use.Attempt.RequestID,
			Work:      a.Lease.Work,
			Child:     child,
			Request:   &v1.AcquireRequest{ClientPid: 23, Command: []string{"test"}},
		}
		record := ClientRecord{Attempt: a, Child: child, State: ClientLive}
		if !handoff.Bound(record) {
			t.Fatal("refused matching child")
		}
		handoff.Request.Command[0] = "changed"
		if handoff.Bound(record) {
			t.Fatal("accepted a different local command")
		}
	})
	t.Run("inspection", func(t *testing.T) {
		cmd := ClientCommand{Session: s, Operation: ClientInspect, Attempt: a}
		if !cmd.Valid() {
			t.Fatal("inspection requires a surviving assertion")
		}
		cmd.Operation = ClientReclaim
		if cmd.Valid() {
			t.Fatal("reclaim without fresh admission")
		}
	})
	t.Run("replay", func(t *testing.T) {
		if err := events.Redeem(event, a, child); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(events.Redeem(event, a, child), fleet.ErrStaleRuling) {
			t.Fatal("accepted duplicate terminal event")
		}
	})
	t.Run("unstarted", func(t *testing.T) {
		var unopened *ClientExchange
		if _, err := unopened.Call(t.Context(), ClientCommand{}); !errors.Is(err, fleet.ErrRulingsUnavailable) {
			t.Fatalf("unopened exchange: %v", err)
		}
		reply := ClientReply{
			Session:   s,
			Operation: ClientRegister,
			Record:    ClientRecord{Attempt: a, State: ClientReserved},
		}
		if reply.Confirmed(s, a) {
			t.Fatal("registration allowed execution")
		}
		reply.Operation = ClientConfirm
		if reply.Confirmed(s, a) {
			t.Fatal("inert reservation acknowledged as started")
		}
		reply.Record.State = ClientStarted
		if !reply.Confirmed(s, a) {
			t.Fatal("exact started acknowledgement refused")
		}
	})
}

func serviceAttempt(t *testing.T, s ClientSession) ClientAttempt {
	t.Helper()
	work, err := SelectClient(&v1.AcquireRequest{ClientPid: 23, Command: []string{"test"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	m := &fv.FleetMachine{MachineId: "machine", Incarnation: s.Incarnation}
	peer := fleet.ClientProcess{
		Host: s.Host, MachineID: m.MachineId, Incarnation: s.Incarnation, BootID: "boot", PID: 23, Start: 74, UID: 501,
	}
	return ClientAttempt{
		Lease: fleet.ClientLease{Process: peer, Directory: "/src", Work: work.Work},
		Use: fleet.Use{
			Snapshot:   fleet.SnapshotRef{ID: "snapshot", Generation: 3, FactsVersion: "facts"},
			DecisionID: "decision",
			Version:    fleet.RequestVersion{RequestID: "request", Revision: 1, Sequence: 2},
			Attempt: fleet.AttemptFence{
				RequestID: "request",
				AttemptID: "attempt",
				LeaseID:   "lease",
				GrantID:   "grant",
				HolderID:  "holder",
				Machine:   m,
			},
			Placement: fleet.Placement{RouteID: "route", HolderID: "holder", Destination: m},
		},
	}
}

func testClientReconnect(t *testing.T, s ClientSession, a ClientAttempt) {
	t.Helper()
	cmd := ClientCommand{Session: s, Operation: ClientCurrent, Assertion: ClientAssertion{
		Connection: "challenge", ID: "consumed", Peer: a.Lease.Process, Request: ClientRequest{Work: a.Lease.Work},
	}}
	reading := ClientReading{
		Association: ClientAssociation{
			Session:   s,
			Assertion: cmd.Assertion,
		},
		Directory: a.Lease.Directory,
		Config:    "/config",
	}
	live := s
	reconnect := false
	x, err := NewClientExchange(ClientExchangeEdges{
		CurrentSession: func(string) (ClientSession, bool) { return live, true },
		Ready:          func(ClientSession) { t.Fatal("unexpected notification") },
		Call: func(context.Context, ClientCommand) (ClientReply, error) {
			if reconnect {
				live.Generation = "next"
			}
			return ClientReply{Session: s, Operation: ClientCurrent, Reading: reading}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := x.Call(t.Context(), cmd)
	if err != nil || reply.Reading != reading {
		t.Fatalf("valid association rejected: %v", err)
	}
	reconnect = true
	if _, err = x.Call(t.Context(), cmd); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatalf("generation changed during observation: %v", err)
	}
}

func testIncompleteClientService(t *testing.T) {
	if _, err := NewClientObserver(ClientObserverEdges{}); !errors.Is(err, fleet.ErrRulingsUnavailable) {
		t.Fatalf("missing kernel observer: %v", err)
	}
	if _, err := NewClientExchange(
		ClientExchangeEdges{Ready: func(ClientSession) {}},
	); !errors.Is(
		err,
		fleet.ErrRulingsUnavailable,
	) {
		t.Fatalf("missing exchange: %v", err)
	}
	w := httptest.NewRecorder()
	serveClientLocal(nil, w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, ClientLocalPath, nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("local handshake status %d", w.Code)
	}
}
