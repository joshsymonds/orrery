package hostrelay

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// ClientRequest covers every body field plus the effect outside the body.
type ClientRequest struct {
	Work, GrantID string
	AfterStop     bool
}

// SelectClient separates stable work from the intent of this call.
func SelectClient(msg *v1.AcquireRequest, afterStop bool) (ClientRequest, error) {
	if msg == nil || msg.GetClientPid() < 1 || len(msg.GetCommand()) == 0 || (afterStop && msg.GetGrantId() == "") {
		return ClientRequest{}, fleet.ErrStaleRuling
	}
	work := proto.CloneOf(msg)
	work.GrantId = ""
	raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(work)
	if err != nil {
		return ClientRequest{}, fmt.Errorf("encode client work: %w", err)
	}
	digest := sha256.Sum256(raw)
	return ClientRequest{Work: hex.EncodeToString(digest[:]), GrantID: msg.GetGrantId(), AfterStop: afterStop}, nil
}

// ClientAssertion comes only from ConsumeClient on the authenticated relay.
// ConsumeClient must atomically consume the negotiated node's single-use
// assertion for this stream. Forwarded HTTP metadata cannot supply it.
type ClientAssertion struct {
	Connection, ID string
	Peer           fleet.ClientProcess
	Request        ClientRequest
}

// ConsumeClient redeems one assertion on the current authenticated stream.
type ConsumeClient func(context.Context) (ClientAssertion, error)

const (
	clientPath      = "/private/fleet/client/v1"
	clientChallenge = "Orrery-Client-Challenge"
	clientProof     = "Orrery-Client-Proof"
	acquirePath     = enginev1connect.PoolsAcquireProcedure
)

type localPeerKey struct{}
type localPeer struct {
	conn  net.Conn
	pid   int
	start int64
}

func localClient(ctx context.Context, conn net.Conn) context.Context {
	peer := hostPeer(conn)
	if peer.pid == 0 {
		return ctx
	}
	return context.WithValue(ctx, localPeerKey{}, peer)
}

func hostPeer(conn net.Conn) localPeer {
	pid := hostexec.LocalPeerPID(conn)
	if pid == 0 {
		return localPeer{}
	}
	start, _ := hostexec.LocalPeerProcess(pid)
	return localPeer{conn, pid, start}
}

// MachineIdentity is the machine-local measurement that a client process is signed with and that custody compares
// against the parent's recorded identity.
type MachineIdentity struct{ MachineID, BootID string }

// MachineMeasure reads the machine identity of this host afresh. It fails when the identity is absent.
type MachineMeasure func() (MachineIdentity, error)

// The fixed paths of the machine-local measurement.
const (
	MachineIDPath = "/etc/machine-id"
	BootIDPath    = "/proc/sys/kernel/random/boot_id"
)

// MeasureMachine is the production measurement: /etc/machine-id and the kernel boot ID.
func MeasureMachine() (MachineIdentity, error) {
	return MeasureWith(os.ReadFile)
}

// MeasureWith reads the machine ID and the boot ID, each by its fixed path, with read. A failed read fails the
// measurement.
func MeasureWith(read func(string) ([]byte, error)) (MachineIdentity, error) {
	machine, err := read(MachineIDPath)
	if err != nil {
		return MachineIdentity{}, fmt.Errorf("read machine-id: %w", err)
	}
	boot, err := read(BootIDPath)
	if err != nil {
		return MachineIdentity{}, fmt.Errorf("read boot-id: %w", err)
	}
	return MachineIdentity{strings.TrimSpace(string(machine)), strings.TrimSpace(string(boot))}, nil
}

func (p localPeer) observe(measure MachineMeasure) (fleet.ClientProcess, bool) {
	if p.start <= 0 || hostexec.LocalPeerPID(p.conn) != p.pid {
		return fleet.ClientProcess{}, false
	}
	uid := os.Geteuid()
	if uid < 0 || uint64(uid) > math.MaxUint32 {
		return fleet.ClientProcess{}, false
	}
	identity, err := measure()
	if err != nil {
		return fleet.ClientProcess{}, false
	}
	start, _ := hostexec.LocalPeerProcess(p.pid)
	return fleet.ClientProcess{
		PID:       p.pid,
		UID:       uint32(uid),
		Start:     start,
		MachineID: identity.MachineID,
		BootID:    identity.BootID,
	}, start == p.start
}

func stripClient(header http.Header) {
	for key := range header {
		switch http.CanonicalHeaderKey(key) {
		case protocol.HeaderSession, protocol.HeaderTmux, protocol.HeaderTmuxPane, "Orrery-After-Stop":
			continue
		}
		if strings.HasPrefix(strings.ToLower(key), "orrery-") {
			delete(header, key)
		}
	}
}

// The node signs at EOF, so even a compressed Connect envelope remains
// streaming. The controller verifies the bytes Connect actually consumed.
type clientBody struct {
	io.ReadCloser
	digest hash.Hash
	finish func([]byte)
}

func (b *clientBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.digest.Write(p[:n])
	if errors.Is(err, io.EOF) && b.finish != nil {
		b.finish(b.digest.Sum(nil))
		b.finish = nil
	}
	return n, bodyError(err)
}

func clientMAC(secret, nonce string, h http.Header, digest, peer []byte) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%s %q %q %q %q %q ", clientPath, nonce, h.Values("Content-Type"), h.Values("Content-Encoding"),
		h.Values("Connect-Content-Encoding"), h.Values("Orrery-After-Stop"))
	mac.Write(digest)
	mac.Write(peer)
	return mac.Sum(nil)
}

type clientTransport struct {
	origin   *ClientOrigin
	observer *ClientObserver
	shared   *http.Transport
	address  string
	measure  MachineMeasure
}

func (t clientTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path != acquirePath || req.Method != http.MethodPost || req.Body == nil {
		return forwardRequest(t.shared, req)
	}
	// Never borrow a different request's socket, including during redial.
	tr := &http.Transport{DialContext: t.shared.DialContext}
	defer tr.CloseIdleConnections()
	hello, err := http.NewRequestWithContext(req.Context(), http.MethodPost, "http://"+t.address+clientPath, nil)
	if err != nil {
		return nil, fmt.Errorf("client handshake: %w", err)
	}
	secret := req.Header.Get(protocol.HeaderSecret)
	hello.Header.Set(protocol.HeaderSecret, secret)
	resp, err := tr.RoundTrip(hello)
	if err != nil {
		return nil, fmt.Errorf("client handshake: %w", err)
	}
	if closeErr := resp.Body.Close(); closeErr != nil {
		return nil, fmt.Errorf("close client handshake: %w", closeErr)
	}
	nonce := resp.Header.Get(clientChallenge)
	req.Close = true
	local, verified := req.Context().Value(localPeerKey{}).(localPeer)
	if verified && resp.StatusCode == http.StatusNoContent && nonce != "" {
		req.ContentLength = -1
		req.Trailer = http.Header{clientProof: nil}
		streamCtx := req.Context()
		req.Body = &clientBody{ReadCloser: req.Body, digest: sha256.New(), finish: func(digest []byte) {
			peer, ok := local.observe(t.measure)
			if ok && t.origin != nil {
				ok = t.origin.remember(req, nonce, local.conn, peer)
			}
			if !ok {
				return
			}
			raw, encodeErr := json.Marshal(peer)
			if encodeErr != nil {
				return
			}
			proof := append(clientMAC(secret, nonce, req.Header, digest, raw), raw...)
			t.observer.remember(streamCtx, nonce, local, peer)
			req.Trailer.Set(clientProof, base64.RawStdEncoding.EncodeToString(proof))
		}}
	}
	return forwardRequest(tr, req)
}

func forwardRequest(tr *http.Transport, req *http.Request) (*http.Response, error) {
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return nil, fmt.Errorf("forward request: %w", err)
	}
	return resp, nil
}

type streamKey struct{}
type clientStream struct {
	hub        *clientHub
	generation string
	once       atomic.Bool
	assertion  ClientAssertion
}

func (r *Relay) clientHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		peer, ok := req.Context().Value(socketKey{}).(*peerConn)
		stripForward(req, r.clients != nil)
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		nonce := peer.challenge
		peer.challenge = ""
		if req.URL.Path == clientPath {
			if req.Method != http.MethodPost || req.Body != http.NoBody || peer.stable == "" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			peer.challenge = rand.Text()
			if r.clients != nil {
				session, _ := r.clients.session(peer.host)
				peer.generation = session.Generation
			}
			w.Header().Set(clientChallenge, peer.challenge)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if nonce != "" && req.URL.Path == acquirePath && req.Method == http.MethodPost &&
			len(req.Header.Values("Orrery-After-Stop")) <= 1 {
			stream := &clientStream{hub: r.clients, generation: peer.generation}
			req = req.WithContext(context.WithValue(req.Context(), streamKey{}, stream))
			req.Body = &clientBody{ReadCloser: req.Body, digest: sha256.New(), finish: func(digest []byte) {
				stream.assertion = r.verifyClient(req, peer, nonce, digest)
			}}
		}
		next.ServeHTTP(w, req)
	})
}

func (r *Relay) verifyClient(req *http.Request, peer *peerConn, nonce string, digest []byte) ClientAssertion {
	proofs := req.Trailer.Values(clientProof)
	stripClient(req.Trailer)
	if len(proofs) != 1 {
		return ClientAssertion{}
	}
	proof, err := base64.RawStdEncoding.DecodeString(proofs[0])
	if err != nil || len(proof) <= sha256.Size {
		return ClientAssertion{}
	}
	raw := proof[sha256.Size:]
	var process fleet.ClientProcess
	if !hmac.Equal(proof[:sha256.Size], clientMAC(r.secret, nonce, req.Header, digest, raw)) ||
		json.Unmarshal(
			raw,
			&process,
		) != nil || process.Start <= 0 || process.PID <= 0 || process.BootID == "" || process.MachineID == "" {
		return ClientAssertion{}
	}
	current, err := r.admit(req.Context(), peer.Conn)
	if err != nil || current.host != peer.host || current.stable != peer.stable {
		return ClientAssertion{}
	}
	process.Host, process.Incarnation = peer.host, string(peer.stable)
	return ClientAssertion{
		Connection: nonce,
		ID:         rand.Text(),
		Peer:       process,
		Request:    ClientRequest{AfterStop: req.Header.Get("Orrery-After-Stop") == "1"},
	}
}

// BindClient seals the single decoded Acquire on the authenticated stream.
// Only the RPC decoder supplies msg. Missing proof leaves consumption closed.
func BindClient(ctx context.Context, msg *v1.AcquireRequest, afterStop bool) context.Context {
	stream, ok := ctx.Value(streamKey{}).(*clientStream)
	if !ok || !stream.once.CompareAndSwap(false, true) {
		return ctx
	}
	assertion := stream.assertion
	request, err := SelectClient(msg, afterStop)
	if err != nil || assertion.ID == "" || assertion.Peer.PID != int(msg.GetClientPid()) ||
		assertion.Request.AfterStop != afterStop {
		return ctx
	}
	assertion.Request = request
	return context.WithValue(
		ctx,
		assertionKey{},
		&clientStream{assertion: assertion, hub: stream.hub, generation: stream.generation},
	)
}

type assertionKey struct{}

// ConsumeAssertion implements ConsumeClient for the current relay RPC.
func ConsumeAssertion(ctx context.Context) (ClientAssertion, error) {
	stream, ok := ctx.Value(assertionKey{}).(*clientStream)
	if !ok || !stream.once.CompareAndSwap(false, true) || ctx.Err() != nil {
		return ClientAssertion{}, fleet.ErrStaleRuling
	}
	if stream.hub != nil && !stream.hub.consume(ctx, stream.assertion, stream.generation) {
		return ClientAssertion{}, fleet.ErrStaleRuling
	}
	return stream.assertion, nil
}

// The Status hint is only a grant selector. No evidence travels over HTTP.
func stripForward(req *http.Request, enabled bool) {
	if !enabled || req.URL.Path != enginev1connect.PoolsStatusProcedure || req.Method != http.MethodPost {
		stripClient(req.Header)
		return
	}
	const header = "Orrery-Client-Terminal"
	hints := req.Header.Values(header)
	stripClient(req.Header)
	if len(hints) == 1 && hints[0] != "" {
		req.Header.Set(header, hints[0])
	}
}
