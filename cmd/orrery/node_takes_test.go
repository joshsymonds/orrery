package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// nodeTakeBuild is the build that the nodes of the report and take tests run.
const nodeTakeBuild = "0123456789abcdef0123456789abcdef01234567"

// nodeTakeKeeper is the controller's keeper for the take test: the real fleetctl.Keeper, whose Report hands the Result of
// each report that carries one to settled, once the keeper has settled it.
type nodeTakeKeeper struct {
	enginehost.Keeper
	settled chan *fleetv1.Result
}

// Report records the report of host with the keeper, and then hands the Result of the report to settled.
func (k *nodeTakeKeeper) Report(
	ctx context.Context, host string, req *fleetv1.ReportRequest,
) (*fleetv1.ReportResponse, error) {
	resp, err := k.Keeper.Report(ctx, host, req)
	if err != nil {
		return nil, fmt.Errorf("take test: report from %s: %w", host, err)
	}
	if result := req.GetResult(); result != nil {
		k.settled <- result
	}
	return resp, nil
}

// startNodeTakeController starts the test controller's relay, which admits agent b of hosts.toml at hostAddr, and whose
// Fleet service is keeper. The relay runs until the test ends, and its address is returned. The peer that is agent b
// has hostAddr's IP among its addresses, so the relay names it as b.
func startNodeTakeController(t *testing.T, hostAddr string, keeper enginehost.Keeper) string {
	t.Helper()
	whois := &relayWhoIs{
		relay: nodeAnswer(&tailcfg.Node{ComputedName: "orreryd-box"}),
		peer: nodeAnswer(&tailcfg.Node{
			Name:         "b.tail1234.ts.net.",
			ComputedName: "b",
			Addresses:    []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
		}),
	}
	handler := enginehost.NewHandler(enginehost.ServeConfig{Fleet: &enginehost.Fleet{Keeper: keeper}})
	relay, err := hostrelay.Listen(t.Context(), hostrelay.Config{
		Address: "127.0.0.1:0",
		Hosts:   []hosts.Host{{Name: "b", Address: hostAddr}},
		WhoIs:   whois,
		Handler: handler,
		Secret:  nodeSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	relayAddr := relay.Addr().String()
	relayCtx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- relay.Serve(relayCtx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
	return relayAddr
}

// listenNodeTakeDials listens on a loopback address, which hosts.toml gives agent b as its address, and returns that
// address with the channel that receives each connection made to it. The listener runs until the test ends.
func listenNodeTakeDials(t *testing.T) (string, <-chan net.Conn) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dials := make(chan net.Conn, 16)
	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			dials <- conn
		}
	}()
	t.Cleanup(func() {
		if err := ln.Close(); err != nil {
			t.Error(err)
		}
	})
	return ln.Addr().String(), dials
}

// TestHostTakesThroughTheRelayDialsNoHost checks that a node takes the item that the controller queued in its inbox
// through its relay. The node holds its Take stream open through sessions.sock and the relay, receives the item, and its
// Result settles the item in the store. The controller dials no host for this: the address that hosts.toml gives agent b
// accepts no connection.
func TestHostTakesThroughTheRelayDialsNoHost(t *testing.T) {
	t.Parallel()
	hostAddr, dials := listenNodeTakeDials(t)

	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	controller := fleetctl.New(fleetctl.Config{
		Store: st,
		Now:   func() time.Time { return time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC) },
	})
	// The host holds no Take yet, so the send is queued and answers at once.
	id, queued, _, err := controller.Send(t.Context(), "b", &fleetv1.Work{Kind: &fleetv1.Work_MarkSeen{
		MarkSeen: &orreryv1.MarkSeenRequest{Pane: "%1"},
	}})
	if err != nil || !queued {
		t.Fatalf("Send = queued %v, error %v, want queued", queued, err)
	}

	keeper := &nodeTakeKeeper{Keeper: controller, settled: make(chan *fleetv1.Result, 16)}
	relayAddr := startNodeTakeController(t, hostAddr, keeper)
	clock := &nodeReportClock{timers: make(chan nodeTimer, 4)}
	startNodeReports(t, relayAddr, clock)

	got := <-keeper.settled
	if got.GetId() != id {
		t.Fatalf("node answered work %s, want the queued item %s", got.GetId(), id)
	}
	unsettled, err := st.UnsettledWork(t.Context(), "b")
	if err != nil {
		t.Fatalf("UnsettledWork: %v", err)
	}
	if len(unsettled) != 0 {
		t.Errorf("b has %d unsettled items after its Result, want none", len(unsettled))
	}
	select {
	case conn := <-dials:
		t.Fatalf("the controller dialed host b, from %s", conn.RemoteAddr())
	default:
	}
}
