package enginehost

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/protocol"
)

type rpcWarden struct {
	*fakePools
	answer    chan func(grants.Request, func(grants.Event) error) error
	incidents chan fleet.Reason
}

func (*rpcWarden) Ruled() bool { return true }
func (w *rpcWarden) Raise(_ context.Context, r fleet.Reason) error {
	select {
	case w.incidents <- r:
		return nil
	default:
		return errors.New("duplicate incident")
	}
}
func (w *rpcWarden) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	select {
	case w.got <- req:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		w.ended <- ctx.Err()
		return ctx.Err()
	case answer := <-w.answer:
		return answer(req, send)
	}
}

func TestFleetR2_LegacyAcquire(t *testing.T) {
	w := &rpcWarden{
		fakePools: newFakePools(nil),
		answer:    make(chan func(grants.Request, func(grants.Event) error) error),
		incidents: make(chan fleet.Reason, 1),
	}
	origin := &fleetv1.FleetMachine{MachineId: "studio", Incarnation: "boot"}
	inputs := FleetInputs{
		Selection:    fleet.Selection{Repository: "trusted", CodeCommit: strings.Repeat("a", 40)},
		Origin:       origin,
		Runner:       paperComponent("client"),
		Policy:       paperComponent("policy"),
		Capabilities: paperComponent("local"),
	}
	prior := make(chan ShellSource, 1)
	p := &ShellPools{
		PoolCommands: w,
		Now:          func() time.Time { return time.Unix(100, 0) },
		Lookup: func(ctx context.Context, host string, pid int, id string) (ShellSource, error) {
			if host != "" || pid != 4242 {
				return ShellSource{}, errors.New("unverified client")
			}
			if id != "" {
				select {
				case src := <-prior:
					return src, nil
				case <-ctx.Done():
					return ShellSource{}, ctx.Err()
				}
			}
			return ShellSource{Inputs: inputs}, nil
		},
	}
	client := newPoolsClient(t, startPoolsServer(t, p))
	msg := newAcquire()
	msg.Project = "/untrusted"
	msg.Needs = nil
	msg.Pools = nil
	var checks atomic.Int32
	type result struct {
		events []*v1.AcquireResponse
		err    error
	}
	call := func(ctx context.Context, request *v1.AcquireRequest) <-chan result {
		done := make(chan result, 1)
		go func() {
			req := connect.NewRequest(proto.CloneOf(request))
			req.Header().Set(protocol.HeaderHost, "spoof")
			stream, err := client.Acquire(ctx, req)
			if err != nil {
				done <- result{err: err}
				return
			}
			events, err := drain(stream)
			done <- result{events, err}
		}()
		return done
	}
	invalid := newAcquire()
	invalid.Pools[0].WakeLimitSeconds = 0
	if got := <-call(t.Context(), invalid); connect.CodeOf(got.err) != connect.CodeInvalidArgument {
		t.Fatal(got)
	}
	var original ShellSource
	seen := map[string]bool{}
	for _, mode := range []string{"cancel", "decline", "admit", "reconnect", "changed-grant", "lost", "ambiguous", "remote", "no-command"} {
		ctx, cancel := context.WithCancel(t.Context())
		request := proto.CloneOf(msg)
		reconnect := mode == "reconnect" || mode == "lost" || mode == "changed-grant"
		if reconnect || mode == "ambiguous" {
			request.GrantId = "g"
			previous := original
			previous.Stopped = mode == "ambiguous"
			prior <- previous
		}
		if mode == "no-command" {
			request.Command = nil
		}
		done := call(ctx, request)
		var req grants.Request
		select {
		case req = <-w.got:
		case got := <-done:
			cancel()
			t.Fatalf("%s ended before broker: %v events=%v", mode, got.err, got.events)
		}
		if req.Fleet == nil || req.ClientHost != "" || req.Kind != "" || !req.Starting.IsZero() ||
			len(req.Needs) != 0 ||
			req.Fleet.Restartable {
			t.Fatalf("%s: %+v", mode, req)
		}
		b := req.Fleet.Binding
		if mode == "no-command" || mode == "ambiguous" {
			if b != nil || req.Fleet.Diagnostic == nil || len(req.Fleet.Diagnostic.Findings) == 0 {
				t.Fatal("missing non-executable diagnostic")
			}
		} else {
			if b == nil || !proto.Equal(b.Origin, origin) || b.Selection.Repository != "trusted" || len(b.Keys) != 1 ||
				b.Keys[0].WorkId != b.RequestID ||
				b.RequestID == "" ||
				seen[b.RequestID] != reconnect ||
				!slices.Equal(b.Argv, msg.Command) {
				t.Fatalf("%s: wrong occurrence %+v", mode, b)
			}
			seen[b.RequestID] = true
		}
		if mode == "cancel" {
			cancel()
			if got := <-done; len(got.events) != 0 || got.err == nil || !errors.Is(<-w.ended, context.Canceled) ||
				checks.Load() != 0 {
				t.Fatal(got)
			}
			t.Logf(
				"kindless no-needs withheld cancellation client=studio/%d request=%s attempt=none starts=0",
				req.ClientPID,
				b.RequestID,
			)
			continue
		}
		before := checks.Load()
		grant := rpcShellGrant(req, &checks)
		if mode == "admit" {
			original = ShellSource{Original: &req, Inputs: inputs, Prior: grant.Fleet.Use}
		}
		if mode == "changed-grant" {
			grant.ID = "replacement"
			grant.Fleet.Use.Attempt.GrantID = grant.ID
		}
		if mode == "remote" {
			grant.Fleet.Use.Placement.Destination = &fleetv1.FleetMachine{MachineId: "remote", Incarnation: "other"}
		}
		answer := func(_ grants.Request, send func(grants.Event) error) error {
			switch mode {
			case "decline", "no-command", "ambiguous":
				return grants.ErrRefused
			case "lost":
				return send(grants.Event{Position: 1})
			}
			return send(grants.Event{Grant: grant})
		}
		select {
		case w.answer <- answer:
		case got := <-done:
			cancel()
			t.Fatalf("%s ended before answer: %v", mode, got.err)
		}
		got := <-done
		cancel()
		if mode == "admit" || mode == "reconnect" {
			if got.err != nil || len(got.events) != 1 || got.events[0].GetGranted().GetGrantId() != "g" {
				t.Fatal(got)
			}
		} else if connect.CodeOf(got.err) != connect.CodeFailedPrecondition || len(got.events) != 0 {
			t.Fatalf("%s: %+v", mode, got)
		}
		if mode == "remote" || mode == "lost" || mode == "changed-grant" {
			var reason fleet.Reason
			select {
			case reason = <-w.incidents:
			default:
				t.Fatal("missing Warden route diagnostic")
			}
			if reason.Lane != fleet.Distress || reason.Cause != "shell-route" ||
				reason.Request == nil ||
				reason.Request.RequestID != b.RequestID {
				t.Fatal(reason)
			}
		}
		if (checks.Load() != before) != (mode == "admit") || checks.Load() > 1 {
			t.Fatal(mode, checks.Load())
		}
		id := req.Fleet.Diagnostic
		switch {
		case mode == "decline":
			t.Logf("kindless declined client=studio/%d request=%s attempt=none starts=0", req.ClientPID, b.RequestID)
		case id != nil:
			t.Logf("%s diagnostic=%s starts=0", mode, id.RequestID)
		default:
			t.Logf(
				"kindless unmeasured %s client=studio/%d request=%s attempt=%s starts=%d total=%d",
				mode,
				req.ClientPID,
				b.RequestID,
				grant.Fleet.Use.Attempt.AttemptID,
				checks.Load()-before,
				checks.Load(),
			)
		}
	}
	if _, err := client.Hold(t.Context(), connect.NewRequest(&v1.PoolsHoldRequest{Member: "m"})); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Free(t.Context(), connect.NewRequest(&v1.PoolsFreeRequest{Member: "m"})); err != nil {
		t.Fatal(err)
	}
	if <-w.held != (heldMember{member: "m"}) || <-w.freed != (heldMember{member: "m"}) || checks.Load() != 1 {
		t.Fatal("hold/free started work")
	}
	t.Log("owner hold/free new starts=0")
}

func rpcShellGrant(req grants.Request, checks *atomic.Int32) *grants.Grant {
	b := req.Fleet.Binding
	if b == nil {
		return nil
	}
	use := fleet.Use{
		Version:    fleet.RequestVersion{RequestID: b.RequestID, Revision: 1},
		DecisionID: "d",
		Attempt: fleet.AttemptFence{
			RequestID: b.RequestID,
			AttemptID: "a",
			GrantID:   "g",
			LeaseID:   "l",
			Machine:   b.Origin,
			HolderID:  "h",
		},
		Placement: fleet.Placement{RouteID: "local", Destination: b.Origin, HolderID: "h"},
	}
	return &grants.Grant{
		ID: "g",
		Fleet: &grants.Reservation{
			Route:      req.Routes[0],
			Use:        use,
			Reattached: req.GrantID != "",
			Check:      func(context.Context, fleet.Use) error { checks.Add(1); return nil },
		},
	}
}
