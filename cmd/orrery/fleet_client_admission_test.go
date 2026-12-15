package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

type clientPolicy struct {
	msg       *v1.AcquireRequest
	used      atomic.Pointer[fleet.Use]
	checks    atomic.Int32
	reclaimed chan string
	name      string
}

func (p *clientPolicy) Bind(_ context.Context, b fleet.Binding) (*fv.FleetRequest, error) {
	pin := &fv.FleetComponent{Version: "1", Sha256: "hash"}
	return &fv.FleetRequest{
		RequestId:  b.RequestID,
		Arrived:    timestamppb.New(b.Arrived),
		Keys:       b.Keys,
		Argv:       b.Argv,
		Origin:     b.Origin,
		Provenance: b.Provenance,
		Pins: &fv.FleetPins{
			Source:             fv.FleetSource_FLEET_SOURCE_INSTALLED,
			CodeRevision:       &fv.FleetRevision{Commit: "abc", Sha256: "abc"},
			Runner:             pin,
			Policy:             pin,
			Capabilities:       pin,
			Declaration:        &fv.FleetRevision{Commit: "abc", Blob: "file", Sha256: "def"},
			DeclarationRef:     "installed",
			Profile:            "test",
			DeclarationVersion: 1,
		},
	}, nil
}
func (p *clientPolicy) Revalidate(ctx context.Context, b fleet.Binding, saved *fv.FleetRequest) error {
	fresh, err := p.Bind(ctx, b)
	if err != nil || !proto.Equal(fresh, saved) {
		return fleet.ErrStaleRuling
	}
	return nil
}

func (p *clientPolicy) ports() *enginehost.FleetClientPorts {
	peer := fleet.ClientProcess{
		Host:        "lab",
		MachineID:   "lab",
		Incarnation: "boot",
		BootID:      "kernel",
		PID:         os.Getpid(),
		Start:       7,
	}
	observe := func(context.Context, grants.ClientGrant) (grants.ClientObservation, error) {
		return grants.ClientObservation{}, fleet.ErrStaleRuling
	}
	ports := &enginehost.FleetClientPorts{
		Controller: "control",
		Consume: func(context.Context) (hostrelay.ClientAssertion, error) {
			msg := proto.CloneOf(p.msg)
			id := "initial"
			if use := p.used.Load(); use != nil {
				msg.GrantId = use.Attempt.GrantID
				id = "reclaim"
			}
			request, err := hostrelay.SelectClient(msg, false)
			return hostrelay.ClientAssertion{Connection: id, ID: id, Peer: peer, Request: request}, err
		},
		Authorize: func(context.Context, hostrelay.ClientAssertion, *v1.AcquireRequest) (enginehost.FleetInputs, error) {
			return enginehost.FleetInputs{
				Selection: fleet.Selection{Repository: p.msg.Project},
				Origin:    &fv.FleetMachine{MachineId: "lab", Incarnation: "boot"},
				Checkout: fleet.Checkout{
					Host:      "lab",
					BootID:    "kernel",
					Directory: p.msg.Project,
					PID:       os.Getpid(),
					Start:     7,
				},
			}, nil
		},
		Authority: fleet.ClientAuthority{
			Bind: func(context.Context, fleet.ClientAdmission, fleet.Binding) (fleet.Binder, error) { return p, nil },
			Inventory: func(_ context.Context, _ fleet.ClientAdmission, b fleet.Binding, _ time.Time) (fleet.InventoryVersion, error) {
				return fleet.InventoryVersion{
					Version: "one",
					Inventory: fleet.Inventory{
						Policy: &fv.FleetComponent{Version: "1", Sha256: "hash"},
						Pools:  []fleet.Pool{{Host: "lab", Name: "tests", Cap: 1, Members: []string{"tests-1"}}},
						Facts:  fleet.Facts{Machines: []fleet.Observation{{Machine: b.Origin, Host: "lab"}}}},
					Routes: map[string]fleet.Candidate{
						"local": {Origin: b.Origin, Destination: b.Origin, RequestID: b.RequestID, RouteID: "local"},
					},
				}, nil
			},
			CheckLocal: func(fleet.ClientAdmission, fleet.Candidate, []fleet.Allocation) (fleet.Check, fleet.Allocation) {
				return fleet.Check{Satisfied: p.name != "unsupported"}, fleet.Allocation{CPU: 1}
			},
			BeforeUse: func(_ context.Context, _ fleet.ClientAdmission, _ fleet.Binding, use fleet.Use) error {
				p.checks.Add(1)
				if p.name == "stale" {
					return fleet.ErrStaleRuling
				}
				p.used.Store(&use)
				return nil
			},
		},
		Custody: grants.ClientCustody{Stop: observe, Reconcile: observe,
			Terminal: func(_ context.Context, g grants.ClientGrant) (grants.ClientObservation, error) {
				use := p.used.Load()
				if use == nil || !grants.SameFleetAttempt(use.Attempt, g.Use.Attempt) {
					return grants.ClientObservation{}, fleet.ErrStaleRuling
				}
				return grants.ClientObservation{
					Grant:         grants.ClientGrant{Lease: g.Lease, Use: *use},
					ObservationID: "observed",
					State:         grants.ClientExited,
				}, nil
			},
			Reclaim: func(_ context.Context, a fleet.ClientAdmission, g grants.ClientGrant) error {
				if a.Assertion != "reclaim" || a.GrantID != g.Use.Attempt.GrantID {
					return fleet.ErrStaleRuling
				}
				p.reclaimed <- a.GrantID
				return nil
			},
		},
	}
	return ports
}

func (p *clientPolicy) serve(t *testing.T) (string, *grants.Broker, *store.Store, chan fleet.Lane) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.db")
	storetest.Seed(t, path)
	db, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	now := func() time.Time { return time.Unix(100, 0) }
	ports := p.ports()
	wakes := make(chan fleet.Lane, 16)
	broker := grants.NewBroker(grants.Config{Host: "lab", Now: now, Store: db,
		Rulings: &grants.RulingConfig{Journal: db, ClientAuthority: ports.Authority, ClientCustody: ports.Custody,
			Notify: func(_ context.Context, lane fleet.Lane) { wakes <- lane }}})
	t.Cleanup(broker.Close)
	if err = broker.JoinFleet(); err != nil {
		t.Fatal(err)
	}
	if err = broker.Restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(t.TempDir(), "d")
	ln, err := enginehost.Listen(protocol.SessionSocketPath(socket))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	pools := &enginehost.ShellPools{PoolCommands: broker, Clients: ports, Now: now}
	go func() { done <- enginehost.ServeWith(ctx, ln, enginehost.ServeConfig{Pools: pools, CallerHost: "lab"}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return socket, broker, db, wakes
}

type cutClient struct {
	enginev1connect.PoolsClient
	cut      chan context.CancelFunc
	attached chan string
}

func (c cutClient) Acquire(
	ctx context.Context,
	req *connect.Request[v1.AcquireRequest],
) (*connect.ServerStreamForClient[v1.AcquireResponse], error) {
	if req.Msg.GrantId == "" && c.cut != nil {
		child, cancel := context.WithCancel(ctx)
		c.cut <- cancel
		ctx = child
	}
	stream, err := c.PoolsClient.Acquire(ctx, req)
	if err == nil && req.Msg.GrantId != "" {
		c.attached <- stream.ResponseHeader().Get("Orrery-Client-Terminal")
	}
	return stream, err
}

func TestFleetR9_ClientAdmission(t *testing.T) {
	for _, name := range []string{"run", "gate", "kindless", "withheld", "declined", "unsupported", "stale", "reconnect"} {
		t.Run(name, func(t *testing.T) { testClientAdmission(t, name) })
	}
}

func testClientAdmission(t *testing.T, name string) {
	t.Helper()
	mode := "print"
	if name == "reconnect" {
		mode = "sleep"
	}
	argv := helperArgv(t, mode)
	repo := setupProject(t, testsPoolFile+gateTable("lint", argv, 30, "tests = 1"), "")
	msg := &v1.AcquireRequest{Project: repo, ClientPid: int32(os.Getpid()), Command: argv,
		Pools: []*v1.PoolDefinition{testsDefinition()}, Needs: []*v1.PoolNeed{{Pool: "tests", Count: 1}}}
	if name == "kindless" {
		msg.Pools = nil
		msg.Needs = nil
	}
	p := &clientPolicy{msg: msg, name: name, reclaimed: make(chan string, 1)}
	socket, b, db, wakes := p.serve(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var printed bytes.Buffer
	var out io.Writer = &printed
	ready := make(shellStarts, 1)
	if name == "reconnect" {
		out = ready
	}
	var stderr bytes.Buffer
	done := make(chan error, 1)
	client := cutClient{
		PoolsClient: enginev1connect.NewPoolsClient(
			cli.SessionHTTPClient(protocol.SessionSocketPath(socket)),
			cli.SessionBaseURL,
		),
	}
	if name == "reconnect" {
		client.cut = make(chan context.CancelFunc, 1)
		client.attached = make(chan string, 1)
	}
	retry := make(chan time.Time)
	args := runCommandArgs(t, mode, "tests=1")
	go func() {
		switch name {
		case "gate":
			done <- runGate(ctx, globals{daemonSocket: socket}, []string{"lint"}, nil, out, &stderr, os.Getenv)
		case "kindless", "reconnect":
			done <- statusError{code: cli.RunWithGrant(ctx, cli.RunConfig{RetryAfter: func(time.Duration) <-chan time.Time { return retry }, Pools: client, Request: msg, Argv: argv, Environ: os.Environ(), Stdout: out, Stderr: &stderr})}
		default:
			done <- runCommand(ctx, globals{daemonSocket: socket}, args[1:], nil, out, &stderr, os.Getenv)
		}
	}()
	select {
	case <-wakes:
	case err := <-done:
		t.Fatal(err, stderr.String())
	}
	page, err := b.Snapshot(ctx, 0)
	if err != nil || len(page.Waiting) != 1 || len(page.Leases) != 0 || len(ready) != 0 {
		t.Fatal(err, page)
	}
	item := page.Waiting[0]
	action := fleet.Action{Target: &item.Version, Kind: fleet.Decline, Reason: "test refusal", Remedy: "fix inputs"}
	want := 0
	switch name {
	case "withheld":
		if len(item.Eligible) != 1 {
			t.Fatal(item)
		}
		cancel()
		want = cli.ExitNoGrant
	case "declined":
		want = cli.ExitNoGrant
	case "unsupported":
		if len(item.Findings) == 0 || len(item.Eligible) != 0 {
			t.Fatal(item)
		}
		want = cli.ExitNoGrant
	default:
		if len(item.Eligible) != 1 {
			t.Fatal(item)
		}
		action.Kind, action.Placement, action.Remedy = fleet.Admit, &item.Eligible[0].Placement, ""
		if name == "stale" {
			want = cli.ExitNoGrant
		}
	}
	if name != "withheld" {
		effects, applyErr := b.Apply(ctx, fleet.Batch{Snapshot: page.Snapshot, Actions: []fleet.Action{action}})
		if applyErr != nil {
			t.Fatal(applyErr, effects)
		}
		t.Logf("warden=%s grants=%v", action.Kind, effects.Uses)
	}
	starts := 0
	if name == "reconnect" {
		select {
		case line := <-ready:
			if !strings.HasPrefix(line, "ready ") {
				t.Fatal(line)
			}
			starts++
		case err = <-done:
			t.Fatal(err, stderr.String())
		}
		(<-client.cut)()
		for lane := range wakes {
			if lane == fleet.Distress {
				break
			}
		}
		detached, readErr := db.RestoreFleet(ctx)
		if readErr != nil || len(detached.Grants) != 1 || len(detached.Finishes) != 0 {
			t.Fatal("lost charge", readErr)
		}
		close(retry)
		select {
		case id := <-p.reclaimed:
			if id != detached.Grants[0].ID || <-client.attached != "1" {
				t.Fatal("wrong reattachment", id)
			}
			t.Log("reclaimed", id)
		case err = <-done:
			t.Fatal(err, stderr.String())
		}
		cancel()
		want = sigtermStatus
	}
	err = <-done
	// The helper also prints its environment. Pipe writes can split or combine lines.
	for line := range strings.Lines(printed.String()) {
		if line == "ran\n" {
			starts++
		}
	}
	starts += len(ready)
	state, readErr := db.RestoreFleet(t.Context())
	if readErr != nil || !errors.Is(err, statusError{code: want}) || len(state.Grants) != 0 {
		t.Fatal(err, readErr, stderr.String(), state.Grants)
	}
	if want == cli.ExitNoGrant {
		if starts != 0 || p.used.Load() != nil || (name == "stale" && p.checks.Load() != 1) {
			t.Fatal("bad refusal", starts, p.checks.Load(), stderr.String())
		}
	} else {
		if starts != 1 || p.checks.Load() != 1 || len(state.Decisions) != 1 || len(state.Finishes) != 1 ||
			len(state.Decisions[0].Clients) != 1 {
			t.Fatal(starts, state.Finishes, stderr.String())
		}
		d := state.Decisions[0]
		if d.Allocations[p.used.Load().Attempt.LeaseID].CPU != 1 {
			t.Fatal("missing charge")
		}
		t.Log("reservations", d.Allocations)
	}
	t.Logf("starts=%d held=%d terminal=%v", starts, len(state.Grants), state.Finishes)
}
