// Package tailnet is the private tailnet of a fleet journey: a substitute for tailscaled's LocalAPI that names each
// member by its loopback source, as node.Tailnet's client asks it, and links that carry a worker's TCP streams to the
// controller's relay from that worker's own loopback source, and can be partitioned and restored. Nothing in it reaches
// a real tailscaled, a host path or any address outside loopback.
package tailnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"
)

const (
	// owner is the synthetic login every member of the private tailnet is signed in as.
	owner = "owner@example.invalid"
	// ownerID is the owner's user id, which every member's node names as its user.
	ownerID tailcfg.UserID = 1
	// headerTimeout bounds how long a LocalAPI client may take to send its request headers, as the repository's other
	// servers bound theirs. It never elapses for a client that sends its request.
	headerTimeout = 5 * time.Second
)

// Server is the LocalAPI substitute that Serve starts. It answers WhoIs, the one call the relay and the node agent make
// of tailscaled, on a unix socket.
type Server struct {
	listener net.Listener
	srv      *http.Server
	answers  map[netip.Addr][]byte
	served   chan struct{}
	stop     func() bool
	once     sync.Once
	mu       sync.Mutex
	errs     []error
}

// Serve starts the LocalAPI substitute on socketPath until ctx ends or Close is called. membership maps each member's
// loopback address, without a port, to its name. Every member is an untagged node of the owner. Serve refuses an
// empty membership, an address that is not a loopback IP, a member without a name and a name given twice, before it
// creates the socket.
func Serve(ctx context.Context, socketPath string, membership map[string]string) (*Server, error) {
	answers, err := whoIsAnswers(membership)
	if err != nil {
		return nil, err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("tailnet: listen on the LocalAPI socket: %w", err)
	}
	s := &Server{listener: listener, answers: answers, served: make(chan struct{})}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /localapi/v0/whois", s.whoIs)
	s.srv = &http.Server{Handler: mux, ReadHeaderTimeout: headerTimeout}
	go s.serve()
	s.stop = context.AfterFunc(ctx, s.shutdown)
	return s, nil
}

// Close stops the server, if its context has not already, and removes its socket. It reports every failure the server
// met and is safe to repeat.
func (s *Server) Close() error {
	s.stop()
	s.shutdown()
	s.mu.Lock()
	defer s.mu.Unlock()
	return errors.Join(s.errs...)
}

// whoIsAnswers validates membership and returns tailscaled's WhoIs answer for each member's address, encoded as
// tailscaled encodes it. Node ids follow the members' addresses in order, so each run names them alike.
func whoIsAnswers(membership map[string]string) (map[netip.Addr][]byte, error) {
	if len(membership) == 0 {
		return nil, errors.New("tailnet: the membership names no member")
	}
	answers := make(map[netip.Addr][]byte, len(membership))
	names := make(map[string]bool, len(membership))
	for i, source := range slices.Sorted(maps.Keys(membership)) {
		ip, err := loopbackIP(source)
		if err != nil {
			return nil, err
		}
		name := membership[source]
		switch {
		case name == "":
			return nil, fmt.Errorf("tailnet: member %s has no name", source)
		case names[name]:
			return nil, fmt.Errorf("tailnet: two members are named %s", name)
		case answers[ip] != nil:
			return nil, fmt.Errorf("tailnet: two members are at %s", ip)
		}
		names[name] = true
		answer, err := json.Marshal(&apitype.WhoIsResponse{
			Node: &tailcfg.Node{
				ID:           tailcfg.NodeID(i + 1),
				StableID:     tailcfg.StableNodeID(name),
				Name:         name + ".",
				ComputedName: name,
				User:         ownerID,
				Addresses:    []netip.Prefix{netip.PrefixFrom(ip, ip.BitLen())},
			},
			UserProfile: &tailcfg.UserProfile{ID: ownerID, LoginName: owner, DisplayName: "Owner"},
		})
		if err != nil {
			return nil, fmt.Errorf("tailnet: encode the WhoIs answer for %s: %w", name, err)
		}
		answers[ip] = answer
	}
	return answers, nil
}

// loopbackIP parses s as a loopback IP address, without a port or a zone.
func loopbackIP(s string) (netip.Addr, error) {
	ip, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("tailnet: %q is not an IP address: %w", s, err)
	}
	if !ip.IsLoopback() || ip.Zone() != "" {
		return netip.Addr{}, fmt.Errorf("tailnet: %s is not a loopback address", ip)
	}
	return ip, nil
}

// whoIs answers /localapi/v0/whois as tailscaled does: addr is an IP or IP:port, a malformed one is a bad request and
// an address of no member is not found, which the LocalAPI client reports as local.ErrPeerNotFound.
func (s *Server) whoIs(w http.ResponseWriter, r *http.Request) {
	addr := r.URL.Query().Get("addr")
	ip, err := netip.ParseAddr(addr)
	if err != nil {
		addrPort, portErr := netip.ParseAddrPort(addr)
		if portErr != nil {
			http.Error(w, "invalid 'addr' parameter", http.StatusBadRequest)
			return
		}
		ip = addrPort.Addr()
	}
	answer, ok := s.answers[ip]
	if !ok {
		http.Error(w, "no match for IP:port", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if _, writeErr := w.Write(answer); writeErr != nil {
		s.fail(fmt.Errorf("tailnet: answer WhoIs of %s: %w", addr, writeErr))
	}
}

// serve serves the LocalAPI until shutdown. A failure other than the shutdown is reported by Close.
func (s *Server) serve() {
	defer close(s.served)
	if err := s.srv.Serve(s.listener); !errors.Is(err, http.ErrServerClosed) {
		s.fail(fmt.Errorf("tailnet: serve the LocalAPI: %w", err))
	}
}

// shutdown closes the server and its connections, waits for serve to return and closes the listener, which removes the
// socket. The listener is closed here too because a server closed before serve started never closes it.
func (s *Server) shutdown() {
	s.once.Do(func() {
		if err := s.srv.Close(); err != nil {
			s.fail(fmt.Errorf("tailnet: close the LocalAPI server: %w", err))
		}
		<-s.served
		if err := s.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			s.fail(fmt.Errorf("tailnet: close the LocalAPI socket: %w", err))
		}
	})
}

// fail records err for Close to report.
func (s *Server) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.errs = append(s.errs, err)
}
