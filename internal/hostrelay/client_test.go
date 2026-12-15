package hostrelay

import (
	"context"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
)

type clientEdge struct {
	enginev1connect.UnimplementedPoolsHandler
	changed atomic.Bool
	saved   string
	seen    chan ClientAssertion
	t       *testing.T
}

func (e *clientEdge) WhoIs(_ context.Context, _ string) (*apitype.WhoIsResponse, error) {
	name := "a"
	if e.changed.Load() {
		name = "b"
	}
	return peerAnswer(testLogin, &tailcfg.Node{Name: name + ".tail1234.ts.net", StableID: "device"}).resp, nil
}

func (e *clientEdge) Acquire(
	ctx context.Context,
	req *connect.Request[v1.AcquireRequest],
	stream *connect.ServerStream[v1.AcquireResponse],
) error {
	for _, key := range []string{clientProof, clientChallenge, "Orrery-Terminal", "Orrery-Client-Assertion", protocol.HeaderSecret} {
		if req.Header().Values(key) != nil {
			e.t.Errorf("caller supplied %s reached Acquire", key)
		}
	}
	ctx = BindClient(ctx, req.Msg, req.Header().Get("Orrery-After-Stop") == "1")
	a, err := ConsumeAssertion(ctx)
	if err == nil {
		if a.Peer.Host != req.Header().Get(protocol.HeaderHost) {
			e.t.Error("origin mismatch")
		}
		if _, err := ConsumeAssertion(ctx); err == nil {
			e.t.Error("redeemed twice")
		}
	}
	e.seen <- a
	return stream.Send(&v1.AcquireResponse{})
}

// Change the external identity or wire evidence after socket admission,
// before the actual RPC decoder finishes reading the request.
func (e *clientEdge) intercept(name string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch name {
		case "changed-host":
			e.changed.Store(true)
		case "replay", "tampered":
			body, ok := r.Body.(*clientBody)
			if !ok {
				e.t.Error("missing authenticated body")
				break
			}
			verify := body.finish
			body.finish = func(digest []byte) {
				switch {
				case name == "tampered":
					digest[0] ^= 1
				case e.saved == "":
					e.saved = r.Trailer.Get(clientProof)
				default:
					r.Trailer.Set(clientProof, e.saved)
				}
				verify(digest)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func startClientEdge(t *testing.T, name string) (*clientEdge, string, string) {
	t.Helper()
	edge := &clientEdge{seen: make(chan ClientAssertion, 1), t: t}
	_, handler := enginev1connect.NewPoolsHandler(edge)
	relay, err := Listen(
		t.Context(),
		Config{
			Address: "127.0.0.1:0",
			Hosts:   testAgents(),
			WhoIs:   edge,
			Secret:  testSecret,
			Handler: edge.intercept(name, handler),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- relay.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	addr := relay.Addr().String()
	sock := startForward(t, addr)

	return edge, addr, sock
}

func TestFleetR9_ClientPeer(t *testing.T) {
	for _, name := range []string{"valid", "forged", "wrong-pid", "reused-pid", "changed-host", "old-peer", "reconnect", "replay", "tampered"} {
		t.Run(name, func(t *testing.T) {
			edge, addr, sock := startClientEdge(t, name)
			client := enginev1connect.NewPoolsClient(unixClient(t, sock), "http://forward")
			msg := &v1.AcquireRequest{ClientPid: int32(os.Getpid()), Command: []string{"check"}, GrantId: "grant"}
			if name == "wrong-pid" {
				msg.ClientPid++
			}
			if name == "old-peer" {
				client = enginev1connect.NewPoolsClient(http.DefaultClient, "http://"+addr)
			}
			call := func() ClientAssertion {
				req := connect.NewRequest(msg)
				req.Header().Set(protocol.HeaderSecret, testSecret)
				req.Header().Set("Orrery-After-Stop", "1")
				if name == "forged" || name == "old-peer" {
					for _, k := range []string{clientProof, clientChallenge, "Orrery-Terminal", "Orrery-Client-Assertion", protocol.HeaderHost} {
						req.Header()[k] = []string{"fake", "copied"}
					}
				}
				s, err := client.Acquire(t.Context(), req)
				if err != nil {
					t.Fatal(err)
				}
				for s.Receive() {
				}
				if err := s.Err(); err != nil {
					t.Fatal(err)
				}
				return <-edge.seen
			}
			a := call()
			if name == "old-peer" || name == "wrong-pid" || name == "changed-host" || name == "tampered" {
				if a != (ClientAssertion{}) {
					t.Fatalf("accepted %+v", a)
				}
				return
			}
			start, _ := hostexec.LocalPeerProcess(os.Getpid())
			request, err := SelectClient(msg, true)
			if err != nil || a.ID == "" || a.Connection == "" || a.Request != request || a.Peer.Host != "a" ||
				a.Peer.PID != os.Getpid() ||
				a.Peer.Start != start ||
				a.Peer.UID != uint32(os.Geteuid()) ||
				a.Peer.Incarnation != "device" ||
				a.Peer.MachineID == "" ||
				a.Peer.BootID == "" {
				t.Fatalf("wrong peer %+v: %v", a, err)
			}
			if name == "replay" && call() != (ClientAssertion{}) {
				t.Fatal("accepted copied proof on fresh connection")
			}
			if name == "reused-pid" {
				conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", sock)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				p, ok := localClient(t.Context(), conn).Value(localPeerKey{}).(localPeer)
				if !ok || p.start != a.Peer.Start {
					t.Fatal("missing live peer")
				}
				p.start++
				if _, ok := p.observe(MeasureMachine); ok {
					t.Fatal("signed after PID reuse")
				}
			}
			if name == "reconnect" {
				b := call()
				if b.Connection == "" || b.Connection == a.Connection || b.ID == a.ID || b.Peer != a.Peer {
					t.Fatalf("reconnect %+v", b)
				}
			}
		})
	}
}
