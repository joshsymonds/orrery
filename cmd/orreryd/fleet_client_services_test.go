package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

type custodyNode struct {
	mu                              sync.Mutex
	fault                           string
	home                            *productionHome
	msg                             *v1.AcquireRequest
	assertion                       hostrelay.ClientAssertion
	session                         hostrelay.ClientSession
	exchange                        *hostrelay.ClientExchange
	record                          hostrelay.ClientRecord
	offline, forge                  bool
	starts, reads, associations     int
	reclaims, reoffers, redemptions int
	ack                             chan string
	missing                         chan struct{}
}

func (n *custodyNode) current(host string) (hostrelay.ClientSession, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.offline {
		select {
		case n.missing <- struct{}{}:
		default:
		}
	}
	return n.session, !n.offline && host == n.session.Host
}

func (n *custodyNode) install(
	relay *hostrelay.Relay,
	ready func(hostrelay.ClientSession),
) (*hostrelay.ClientExchange, func(string) (hostrelay.ClientSession, bool), error) {
	if relay != n.home.state.Relay {
		return nil, nil, fleet.ErrStaleRuling
	}
	x, err := hostrelay.NewClientExchange(
		hostrelay.ClientExchangeEdges{CurrentSession: n.current, Call: n.call, Ready: ready},
	)
	n.exchange = x
	return x, n.current, err
}

func (n *custodyNode) call(ctx context.Context, c hostrelay.ClientCommand) (hostrelay.ClientReply, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	r := hostrelay.ClientReply{Session: c.Session, Operation: c.Operation}
	switch c.Operation {
	case hostrelay.ClientAssociate, hostrelay.ClientCurrent:
		if c.Assertion != n.assertion {
			return r, fleet.ErrStaleRuling
		}
		if c.Operation == hostrelay.ClientAssociate {
			n.associations++
		} else {
			n.reads++
		}
		r.Reading = hostrelay.ClientReading{
			Association: hostrelay.ClientAssociation{Session: c.Session, Assertion: c.Assertion},
			Directory:   n.msg.Project,
			Config:      filepath.Dir(n.home.Config),
		}
	case hostrelay.ClientRegister, hostrelay.ClientConfirm:
		state, err := n.home.Store.RestoreFleet(ctx)
		if err != nil {
			return r, err
		}
		grant, started, err := grants.CommittedClient(state, c.Attempt.Use.Attempt.GrantID)
		if err != nil || !c.Attempt.Matches(hostrelay.ClientAttempt(grant)) ||
			started != (c.Operation == hostrelay.ClientConfirm) {
			return r, fleet.ErrStaleRuling
		}
		if started {
			if n.record.State != hostrelay.ClientReserved || !c.Attempt.Matches(n.record.Attempt) {
				return r, fleet.ErrStaleRuling
			}
			n.record.State = hostrelay.ClientStarted
			n.starts++
			if n.fault == "lost-confirmation" {
				return r, fleet.ErrRulingsUnavailable
			}
			break
		}
		n.record = hostrelay.ClientRecord{Attempt: c.Attempt, State: hostrelay.ClientReserved}
		if n.fault == "changed-generation" {
			member := c.Attempt.Use.Placement.Members[0]
			hold := store.HoldRow{Host: member.Host, Member: member.Name, Since: n.home.At}
			if holdErr := n.home.Store.AddHold(ctx, hold); holdErr != nil {
				return r, holdErr
			}
		}
	case hostrelay.ClientStop:
		n.record.State = hostrelay.ClientStopped
		n.record.EventID = "stop"
	case hostrelay.ClientReclaim:
		n.reclaims++
	case hostrelay.ClientReoffer:
		n.reoffers++
	case hostrelay.ClientRedeem:
		n.redemptions++
	case hostrelay.ClientAcknowledge:
		state, err := n.home.Store.RestoreFleet(ctx)
		if err != nil || len(state.Grants) != 0 || len(state.Finishes) != 1 {
			return r, fleet.ErrStaleRuling
		}
		n.ack <- c.EventID
	case hostrelay.ClientInspect:
	default:
		return r, fleet.ErrStaleRuling
	}
	r.Record = n.record
	if n.forge && c.Operation == hostrelay.ClientRedeem {
		r.Record.Child.Start++
	}
	return r, nil
}

type custodyRuntime struct {
	*custodyNode
	*enginehost.RuledController
	rpc    enginev1connect.PoolsClient
	server *httptest.Server
}

func (n *custodyNode) open(t *testing.T) *custodyRuntime {
	t.Helper()
	h := n.home
	ctx := t.Context()
	h.connections.ClientRelay = n.install
	services, err := productionController(ctx, h.state, h.connections, h.executable)
	services = awaitControllerSettled(t, services)
	if err != nil {
		t.Fatal(err)
	}
	links := &services.clients.connections.Clients
	if _, err = links.Consume(ctx); err == nil || !links.Lifecycle.Complete() {
		t.Fatal("missing stream accepted or incomplete lifecycle")
	}
	links.Consume = func(context.Context) (hostrelay.ClientAssertion, error) {
		n.mu.Lock()
		defer n.mu.Unlock()
		return n.assertion, nil
	}
	cfg := enginehost.FleetCutoverConfig{StateDir: h.State, Getenv: h.Getenv}
	cfg.Controller.Broker = grants.Config{Store: h.Store, Host: h.state.Controller, Clock: h.state.Clock}
	cfg.Controller.Broker.Hosts = map[string]grants.HostProcesses{h.origin.Name: n}
	if err = services.Configure(ctx, &cfg); err != nil {
		t.Fatal(err)
	}
	host := newSessionHost(slog.New(slog.DiscardHandler))
	host.controllerHosts = h.state.Hosts
	controller, err := host.OpenFleetRuntime(ctx, cfg, services.Fixed["lab"].Peer)
	if err != nil {
		t.Fatal(err)
	}
	// Drive Warden decisions explicitly from the captured board.
	controller.Fleet.Close()
	server := httptest.NewServer(
		enginehost.NewRelayHandler(enginehost.ServeConfig{Pools: controller.Shell, CallerHost: h.state.Controller}),
	)
	runtime := &custodyRuntime{n, controller, enginev1connect.NewPoolsClient(server.Client(), server.URL), server}
	t.Cleanup(runtime.shutdown)
	return runtime
}

func (r *custodyRuntime) shutdown() {
	if r.server != nil {
		r.server.Close()
		r.Close()
		r.server = nil
	}
}

func (r *custodyRuntime) state(t *testing.T) store.FleetRestore {
	t.Helper()
	state, err := r.home.Store.RestoreFleet(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func (r *custodyRuntime) counts(t *testing.T, starts, settled, held int) {
	t.Helper()
	s := r.state(t)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.starts != starts || len(s.Finishes) != settled || len(s.Grants) != held {
		t.Fatalf("starts=%d settlements=%d retained=%d", r.starts, len(s.Finishes), len(s.Grants))
	}
	t.Logf("checked starts=%d settlements=%d retained-charge=%d", starts, settled, held)
}

func (r *custodyRuntime) acquire(t *testing.T, prior string, after, withhold bool) string {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	msg := proto.CloneOf(r.msg)
	msg.GrantId = prior
	selector, err := hostrelay.SelectClient(msg, after)
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.assertion.Request = selector
	r.assertion.ID = fmt.Sprint(r.associations + 1)
	r.assertion.Connection = "challenge-" + r.assertion.ID
	r.mu.Unlock()
	req := connect.NewRequest(msg)
	req.Header().Set(protocol.HeaderHost, r.home.origin.Name)
	if after {
		req.Header().Set("Orrery-After-Stop", "1")
	}
	stream, err := r.rpc.Acquire(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Receive() {
		t.Fatal(stream.Err())
	}
	if (prior == "" || after) && !r.decide(t, stream, withhold) {
		return ""
	}
	id := stream.Msg().GetGranted().GetGrantId()
	r.mu.Lock()
	defer r.mu.Unlock()
	if id == "" || id != r.record.Attempt.Use.Attempt.GrantID ||
		stream.ResponseHeader().Get("Orrery-Client-Terminal") != "1" {
		t.Fatal(stream.Msg())
	}
	r.record.State = hostrelay.ClientLive
	r.record.Child = hostrelay.ClientChild{PID: 18, Start: 23, Group: 18}
	return id
}

func (r *custodyRuntime) decide(
	t *testing.T,
	stream *connect.ServerStreamForClient[v1.AcquireResponse],
	withhold bool,
) bool {
	t.Helper()
	ctx := t.Context()
	if stream.Msg().GetQueued() == nil {
		t.Fatal(stream.Msg())
	}
	page, readErr := r.Broker.Snapshot(ctx, 0)
	if readErr != nil || len(page.Waiting) != 1 || len(page.Waiting[0].Eligible) != 2 {
		t.Fatal(readErr, page.Waiting)
	}
	if withhold {
		return false
	}
	item := page.Waiting[0]
	action := fleet.Action{
		Kind:      fleet.Admit,
		Target:    &item.Version,
		Placement: &item.Eligible[0].Placement,
		Reason:    "authenticated local client",
	}
	if _, err := r.Broker.Apply(
		ctx,
		fleet.Batch{Snapshot: page.Snapshot, Actions: []fleet.Action{action}},
	); err != nil {
		t.Fatal(err)
	}
	if r.fault != "" {
		if stream.Receive() || stream.Err() == nil {
			t.Fatal("delivered unconfirmed grant")
		}
		return false
	}
	if !stream.Receive() {
		t.Fatal(stream.Err())
	}
	return true
}

func (r *custodyRuntime) status(t *testing.T, id string, want bool) {
	t.Helper()
	req := connect.NewRequest(&v1.PoolsStatusRequest{})
	req.Header().Set("Orrery-Client-Terminal", id)
	res, err := r.rpc.Status(t.Context(), req)
	if (err == nil) != want || want && res.Header().Get("Orrery-Client-Settled") != id {
		t.Fatal(err, res)
	}
}

func TestFleetR9_ClientServices(t *testing.T) {
	for _, name := range []string{"current", "withheld", "committed-use", "forged-terminal", "duplicate", "live-reclaim", "after-stop", "offline-restore", "reconnect", "late-result"} {
		t.Run(name, func(t *testing.T) { exerciseCustody(t, name) })
	}
}

func exerciseCustody(t *testing.T, name string) {
	t.Helper()
	h := productionFixture(t)
	ports, msg := clientFixture(t, h, "authorized")
	a, err := ports.Consume(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(h.State, "fleet"), 0700); err != nil {
		t.Fatal(err)
	}
	node := &custodyNode{
		home:      h,
		msg:       msg,
		assertion: a,
		ack:       make(chan string, 2),
		missing:   make(chan struct{}, 1),
		session: hostrelay.ClientSession{
			Host:        a.Peer.Host,
			Incarnation: a.Peer.Incarnation,
			Version:     hostrelay.ClientProtocol,
			Generation:  "one",
		},
	}
	if name == "changed-generation" || name == "lost-confirmation" {
		node.fault = name
	}
	r := node.open(t)
	id := r.acquire(t, "", false, name == "withheld" || name == "current")
	if name == "changed-generation" {
		r.counts(t, 0, 1, 0)
		if len(r.state(t).OperatorHolds) != 1 || node.record.State != hostrelay.ClientReserved {
			t.Fatal("missing intervening hold")
		}
		return
	}
	if name == "lost-confirmation" {
		r.counts(t, 1, 0, 1)
		return
	}
	if id == "" {
		r.counts(t, 0, 0, 0)
		if name == "current" {
			node.mu.Lock()
			defer node.mu.Unlock()
			if node.reads < 2 || node.associations != 1 {
				t.Fatal("did not resample current peer")
			}
		}
		return
	}
	r.counts(t, 1, 0, 1)
	switch name {
	case "committed-use":
		for _, fault := range []string{"changed-generation", "lost-confirmation"} {
			t.Run(fault, func(t *testing.T) { exerciseCustody(t, fault) })
		}
		r.status(t, id, false)
		r.counts(t, 1, 0, 1)
	case "forged-terminal", "duplicate":
		node.mu.Lock()
		node.record.State = hostrelay.ClientExited
		node.record.EventID = "exit"
		node.forge = name == "forged-terminal"
		node.mu.Unlock()
		if name == "forged-terminal" {
			r.status(t, id, false)
			if node.redemptions != 1 || len(node.ack) != 0 {
				t.Fatal("forgery did not reach redemption or was acknowledged")
			}
			r.counts(t, 1, 0, 1)
			return
		}
		r.status(t, id, true)
		r.status(t, id, false)
		r.counts(t, 1, 1, 0)
		if <-node.ack != "exit" || node.redemptions != 1 {
			t.Fatal("wrong redemption")
		}
	case "live-reclaim", "offline-restore", "reconnect":
		r.server.CloseClientConnections()
		r.shutdown()
		node.offline = name != "live-reclaim"
		r = node.open(t)
		if name == "live-reclaim" {
			if r.acquire(t, id, false, false) != id || node.reclaims != 1 {
				t.Fatal("did not reclaim")
			}
			r.counts(t, 1, 0, 1)
			return
		}
		<-node.missing
		r.counts(t, 1, 0, 1)
		if name == "reconnect" {
			node.mu.Lock()
			node.record.State = hostrelay.ClientExited
			node.record.EventID = "retained"
			node.session.Generation = "new"
			node.offline = false
			node.mu.Unlock()
			if err = node.exchange.Connected(node.session); err != nil {
				t.Fatal(err)
			}
			if <-node.ack != "retained" {
				t.Fatal("wrong retained evidence")
			}
			r.counts(t, 1, 1, 0)
		}
	case "after-stop", "late-result":
		old := r.state(t).Histories[0].Request
		if err = r.Broker.StopRunContext(
			t.Context(),
			grants.RunStop{Grant: id, End: true, Reason: "owner stop"},
		); err != nil {
			t.Fatal(err)
		}
		if <-node.ack != "stop" {
			t.Fatal("missing stop")
		}
		r.counts(t, 1, 1, 0)
		replacement := r.acquire(t, id, true, false)
		fresh := r.state(t).Histories[0].Request
		if replacement == id || node.reoffers != 1 || !proto.Equal(old, fresh) {
			t.Fatal("changed occurrence or reused attempt")
		}
		if name == "late-result" {
			r.status(t, id, false)
		}
		r.counts(t, 2, 1, 1)
	}
}

func (*custodyNode) ProcessAlive(context.Context, int, int64) (bool, error) {
	return false, fleet.ErrRulingsUnavailable
}
func (*custodyNode) HolderAlive(context.Context, string) (bool, error) {
	return false, fleet.ErrRulingsUnavailable
}
