package fleettransport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http/httputil"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/fleet"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

const activitySession = "activity-session"

// activityPeer is the authenticated destination the controller believes it
// is talking to. Changing it simulates a peer that changed under the call.
type activityPeer struct {
	mu   sync.Mutex
	host fleet.Authority
}

func (p *activityPeer) get() (fleet.Authority, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.host, true
}

func (p *activityPeer) set(host fleet.Authority) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.host = host
}

func activityHost(boot string) fleet.Authority {
	return fleet.Authority{
		Name:          "worker",
		Mapping:       "private",
		BootID:        boot,
		Worker:        true,
		LaunchedClass: "spot",
	}
}

// runControl delivers one owner control body to the real control handler over
// a unix socket, exactly as the owner route does after the OWN1 prefix.
func runControl(t *testing.T, service *OwnerService, body []byte) []byte {
	t.Helper()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	session := os.NewFile(uintptr(pair[0]), "session")
	peer := os.NewFile(uintptr(pair[1]), "peer")
	defer func() { _ = peer.Close() }()
	if _, err := peer.Write(body); err != nil {
		t.Fatal(err)
	}
	service.control(t.Context(), session)
	checkReturn(t, session.Close())
	reply, err := io.ReadAll(peer)
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

// activityEdge is the synthetic origin stream. It serves the real remote
// control command: the request is delivered to OwnerService.control and the
// reply travels back chunked. lose drops the reply after the destination has
// applied the call. served runs after the call was applied.
type activityEdge struct {
	service *OwnerService
	lose    atomic.Bool
	served  func()
	opened  atomic.Int32
}

func (e *activityEdge) open(ctx context.Context, req SSHRequest) (io.ReadWriteCloser, error) {
	if req.Command != remoteControl || req.Session != activitySession {
		return nil, errRoute
	}
	e.opened.Add(1)
	client, server := net.Pipe()
	go e.serve(ctx, server)
	return client, nil
}

func (e *activityEdge) serve(ctx context.Context, stream net.Conn) {
	defer func() { _ = stream.Close() }()
	raw, err := io.ReadAll(httputil.NewChunkedReader(stream))
	if err != nil || !bytes.HasPrefix(raw, []byte(ownerPrefix)) {
		return
	}
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return
	}
	session := os.NewFile(uintptr(pair[0]), "session")
	peer := os.NewFile(uintptr(pair[1]), "peer")
	defer func() { _ = peer.Close() }()
	if _, err := peer.Write(raw[len(ownerPrefix):]); err != nil {
		return
	}
	e.service.control(ctx, session)
	_ = session.Close()
	if e.served != nil {
		e.served()
	}
	if e.lose.Load() {
		return
	}
	reply, err := io.ReadAll(peer)
	if err != nil {
		return
	}
	writer := httputil.NewChunkedWriter(stream)
	_, _ = writer.Write(reply)
	_ = writer.Close()
}

type activityRig struct {
	edge   *activityEdge
	peer   *activityPeer
	owner  *ActivityOwner
	client SSHActivity
	host   fleet.Authority
}

func newActivityRig(t *testing.T) *activityRig {
	t.Helper()
	host := activityHost("boot-a")
	owner := newActivityOwner(
		t,
		t.TempDir(),
		"boot",
		7,
		&fixedInventory{view: soleView(activityWant())},
	)
	service := &OwnerService{session: activitySession, host: host, activity: owner}
	edge := &activityEdge{service: service}
	peer := &activityPeer{host: host}
	keyFile := filepath.Join(t.TempDir(), "spot-key")
	checkReturn(t, os.WriteFile(keyFile, []byte("orrery-spot ssh-ed25519 AAAA\n"), 0o600))
	owned := SSHOwner{
		SpotPin: func(context.Context, string, fleet.Authority) (SSHKey, error) {
			return SSHKey{File: keyFile, Key: "ssh-ed25519 AAAA", Session: activitySession,
				Origin: &OriginSSH{Open: edge.open}}, nil
		},
		Host:              "synthetic.invalid",
		AuthenticatedPeer: peer.get,
	}
	return &activityRig{
		edge:   edge,
		peer:   peer,
		owner:  owner,
		client: SSHActivity{Owner: owned},
		host:   host,
	}
}

func (r *activityRig) controller(t *testing.T, decision ActivityDecisionSource) ActivityExclusion {
	t.Helper()
	exclusion, err := NewControllerActivity(r.client, decision)
	if err != nil {
		t.Fatal(err)
	}
	return exclusion
}

func approvedDecision(_ context.Context, lease ActivityLease) (ScopedDecision, error) {
	return ScopedDecision{Lease: lease, Decision: ActivityDecision{
		OperatorID: "operator",
		ApprovalID: "approval",
		Ready:      true,
		Generation: 3,
	}}, nil
}

// The exact acquire, recover, read and release exchange runs through the real
// SSHOwner control path and clears only when the controller releases the lease.
func TestActivityControlExchangeHoldsExactLeaseUntilRelease(t *testing.T) {
	ctx := t.Context()
	rig := newActivityRig(t)
	exclusion := rig.controller(t, approvedDecision)

	lease, err := exclusion.Acquire(ctx, activityWant())
	if err != nil || !lease.Complete() || lease.Identity != activityWant() {
		t.Fatalf("acquire = %+v, %v", lease, err)
	}
	recovered, held, err := exclusion.Recover(ctx, activityWant())
	if err != nil || !held || recovered != lease {
		t.Fatalf("recover = %+v, %v, %v; want %+v", recovered, held, err, lease)
	}
	reading, err := exclusion.Read(ctx, lease)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := reading.Check(lease, activityNow()); err != nil {
		t.Fatalf("reading under the held lease must check: %v", err)
	}
	if reading.Decision.ApprovalID != "approval" || !reading.Decision.Ready {
		t.Fatalf("decision = %+v; want the controller's decision", reading.Decision)
	}
	if err := exclusion.Release(ctx, lease); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, held, err := exclusion.Recover(ctx, activityWant()); err != nil || held {
		t.Fatalf("after release recover = %v, %v; want not held", held, err)
	}
}

// A lost reply leaves the destination holding exclusion. The controller must
// not treat the lost acquire as released, and recovery returns the same lease.
func TestActivityControlExchangeRecoversAfterLostReply(t *testing.T) {
	ctx := t.Context()
	rig := newActivityRig(t)
	exclusion := rig.controller(t, approvedDecision)
	rig.edge.lose.Store(true)

	lease, err := exclusion.Acquire(ctx, activityWant())
	if !errors.Is(err, ErrActivityLost) || lease.Complete() {
		t.Fatalf("lost acquire = %+v, %v; want ErrActivityLost and no lease", lease, err)
	}
	durable, held, err := rig.owner.Recover(ctx, activityWant())
	if err != nil || !held {
		t.Fatalf("destination must still hold the exclusion: %v, %v", held, err)
	}
	rig.edge.lose.Store(false)
	recovered, held, err := exclusion.Recover(ctx, activityWant())
	if err != nil || !held || recovered != durable {
		t.Fatalf("recover after lost reply = %+v, %v, %v; want %+v", recovered, held, err, durable)
	}
	checkReturn(t, exclusion.Release(ctx, recovered))
}

// A reply that arrives from a changed peer is not authenticated for the peer
// the controller holds, so it yields no lease even though the destination
// applied the acquire.
func TestActivityControlExchangeRefusesChangedPeer(t *testing.T) {
	ctx := t.Context()
	rig := newActivityRig(t)
	exclusion := rig.controller(t, approvedDecision)
	rig.edge.served = func() { rig.peer.set(activityHost("boot-b")) }

	lease, err := exclusion.Acquire(ctx, activityWant())
	if !errors.Is(err, ErrActivityLost) || lease.Complete() {
		t.Fatalf("changed-peer acquire = %+v, %v; want ErrActivityLost and no lease", lease, err)
	}
	rig.edge.served = nil
	rig.peer.set(rig.host)
	recovered, held, err := exclusion.Recover(ctx, activityWant())
	if err != nil || !held || recovered.Identity != activityWant() {
		t.Fatalf("recover with the original peer = %+v, %v, %v", recovered, held, err)
	}
	checkReturn(t, exclusion.Release(ctx, recovered))
}

// The controller never takes the operator decision from the destination. A
// missing or failing decision source refuses without any exchange.
func TestActivityControllerAdapterRefusesMissingOrFailingDecision(t *testing.T) {
	ctx := t.Context()
	rig := newActivityRig(t)
	if _, err := NewControllerActivity(rig.client, nil); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("missing decision source = %v; want refused", err)
	}
	exclusion := rig.controller(t, approvedDecision)
	lease, err := exclusion.Acquire(ctx, activityWant())
	if err != nil {
		t.Fatal(err)
	}
	before := rig.edge.opened.Load()
	failing := rig.controller(t, func(context.Context, ActivityLease) (ScopedDecision, error) {
		return ScopedDecision{}, errors.New("decision unavailable")
	})
	if _, err := failing.Read(ctx, lease); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("failing decision read = %v; want refused", err)
	}
	empty := rig.controller(t, func(context.Context, ActivityLease) (ScopedDecision, error) {
		return ScopedDecision{}, nil
	})
	if _, err := empty.Read(ctx, lease); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("empty decision read = %v; want refused", err)
	}
	if rig.edge.opened.Load() != before {
		t.Fatalf(
			"a refused decision must not reach the destination; exchanges = %d",
			rig.edge.opened.Load()-before,
		)
	}
	checkReturn(t, exclusion.Release(ctx, lease))
}

// The destination refuses whatever is not exactly one of the four operations:
// missing activity, a mismatched session, mixed operations, a foreign lease.
func TestActivityControlRefusesOutsideExactVocabulary(t *testing.T) {
	ctx := t.Context()
	rig := newActivityRig(t)
	lease, err := rig.owner.Acquire(ctx, activityWant())
	checkReturn(t, err)
	foreign := lease
	foreign.Identity.AttemptID = "other"
	acquire := &activityCall{Op: activityOpAcquire, Identity: wireIdent(activityWant())}
	read := &activityCall{Op: activityOpRead, Lease: wireOf(lease)}
	cases := map[string]ownerCall{
		"session mismatch":   {Session: "other", Activity: read},
		"mixed with acquire": {Session: activitySession, Acquire: "id", Activity: read},
		"mixed with release": {Session: activitySession, Release: "id", Activity: read},
		"mixed with fence": {
			Session:  activitySession,
			Fence:    &wire.Fence{RequestId: "request"},
			Activity: read,
		},
		"read with identity": {
			Session: activitySession,
			Activity: &activityCall{
				Op:       activityOpRead,
				Identity: wireIdent(activityWant()),
				Lease:    wireOf(lease),
			},
		},
		"unknown operation": {
			Session:  activitySession,
			Activity: &activityCall{Op: "transfer", Lease: wireOf(lease)},
		},
		"acquire with lease": {
			Session: activitySession,
			Activity: &activityCall{
				Op:       activityOpAcquire,
				Identity: wireIdent(activityWant()),
				Lease:    wireOf(lease),
			},
		},
		"acquire without ids": {
			Session:  activitySession,
			Activity: &activityCall{Op: activityOpAcquire},
		},
	}
	for name, call := range cases {
		body, err := json.Marshal(call)
		checkReturn(t, err)
		if reply := runControl(t, rig.edge.service, body); len(reply) != 0 {
			t.Fatalf("%s: destination replied %q; want refusal", name, reply)
		}
	}
	// A foreign lease is answered with a refused code, never with a lease.
	body, err := json.Marshal(
		ownerCall{
			Session:  activitySession,
			Activity: &activityCall{Op: activityOpRelease, Lease: wireOf(foreign)},
		},
	)
	checkReturn(t, err)
	var reply activityReply
	checkReturn(t, json.Unmarshal(runControl(t, rig.edge.service, body), &reply))
	if reply.Code != activityCodeRefused || reply.Lease != nil {
		t.Fatalf("foreign release reply = %+v; want refused code", reply)
	}
	// Refused acquires of a held exclusion never publish a second lease.
	body, err = json.Marshal(ownerCall{Session: activitySession, Activity: acquire})
	checkReturn(t, err)
	checkReturn(t, json.Unmarshal(runControl(t, rig.edge.service, body), &reply))
	if reply.Code != activityCodeRefused || reply.Lease != nil {
		t.Fatalf("second acquire reply = %+v; want refused code", reply)
	}
	checkReturn(t, rig.owner.Release(ctx, lease))
}

// Without a destination activity owner the control path refuses every call.
func TestActivityControlWithoutOwnerRefuses(t *testing.T) {
	rig := newActivityRig(t)
	rig.edge.service.activity = nil
	body, err := json.Marshal(ownerCall{Session: activitySession,
		Activity: &activityCall{Op: activityOpRecover, Identity: wireIdent(activityWant())}})
	checkReturn(t, err)
	if reply := runControl(t, rig.edge.service, body); len(reply) != 0 {
		t.Fatalf("destination without activity replied %q; want refusal", reply)
	}
}

// Complete and CollectionClear are separate facts on the wire. A reading that
// is complete but shows a collection in progress must keep both facts apart.
func TestActivityControlExchangeKeepsCollectionStateApart(t *testing.T) {
	ctx := t.Context()
	rig := newActivityRig(t)
	exclusion := rig.controller(t, approvedDecision)
	lease, err := exclusion.Acquire(ctx, activityWant())
	checkReturn(t, err)
	busy := soleView(activityWant())
	busy.CollectionClear = false
	rig.owner.inventory = &fixedInventory{view: busy}
	reading, err := exclusion.Read(ctx, lease)
	if err != nil || !reading.Complete || reading.CollectionClear {
		t.Fatalf("reading = %+v, %v; want complete with collection not clear", reading, err)
	}
	checkReturn(t, exclusion.Release(ctx, lease))
}

func wireIdent(id ActivityIdentity) *wireIdentity {
	w := toWireIdentity(id)
	return &w
}

func wireOf(l ActivityLease) *wireLease {
	w := toWireLease(l)
	return &w
}

// A decision taken for another lease, even one differing only in generation, is
// never attached to the held lease. The refusal happens before any exchange.
func TestActivityControllerAdapterRefusesDecisionForOtherLease(t *testing.T) {
	ctx := t.Context()
	rig := newActivityRig(t)
	exclusion := rig.controller(t, approvedDecision)
	lease, err := exclusion.Acquire(ctx, activityWant())
	checkReturn(t, err)
	before := rig.edge.opened.Load()
	other := rig.controller(t, func(_ context.Context, l ActivityLease) (ScopedDecision, error) {
		l.Generation++
		return approvedDecision(ctx, l)
	})
	if _, err := other.Read(ctx, lease); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("decision for another lease = %v; want refused", err)
	}
	if rig.edge.opened.Load() != before {
		t.Fatalf("a decision for another lease reached the destination")
	}
	checkReturn(t, exclusion.Release(ctx, lease))
}
