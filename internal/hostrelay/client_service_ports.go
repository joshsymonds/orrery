package hostrelay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"path/filepath"
	"slices"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ClientProtocol is negotiated anew on every node-initiated exchange.
const ClientProtocol = 1

// ClientLocalPath terminates at sessions.sock, even without an observer.
const ClientLocalPath = clientPath + "/local"

// ClientSession comes from authenticated transport state, never a caller header.
type ClientSession struct {
	Version                       int
	Generation, Host, Incarnation string
}

func (s ClientSession) accepts(peer fleet.ClientProcess) bool {
	return s.Version == ClientProtocol && s.Generation != "" && s.Host != "" && s.Host == peer.Host &&
		s.Incarnation != "" && s.Incarnation == peer.Incarnation
}

// ClientAssociation is ephemeral. Connection is the Acquire challenge shared
// with the node. ID is assigned by the controller on verified consumption.
type ClientAssociation struct {
	Session   ClientSession
	Assertion ClientAssertion
}

// ClientReading must be sampled again for each Current call.
type ClientReading struct {
	Association       ClientAssociation
	Directory, Config string
}

// Matches checks an authenticated reply against the consumed association.
func (r ClientReading) Matches(expected ClientAssociation) bool {
	a := expected.Assertion
	lease := fleet.ClientLease{Process: a.Peer, Directory: r.Directory, Work: a.Request.Work}
	return r.Association == expected && expected.Session.accepts(a.Peer) && a.ID != "" && a.Connection != "" &&
		(!a.Request.AfterStop || a.Request.GrantID != "") && validLease(lease) && filepath.IsAbs(r.Config)
}

func validLease(l fleet.ClientLease) bool {
	digest, err := hex.DecodeString(l.Work)
	return l.Valid() && filepath.IsAbs(l.Directory) && err == nil && len(digest) == sha256.Size
}

// ClientAttempt contains only durable selectors. Neither the admission nor
// the service callbacks cross the custody storage boundary.
type ClientAttempt struct {
	Lease fleet.ClientLease `json:"lease"`
	Use   fleet.Use         `json:"use"`
}

// Matches compares independent journal and node values, including member order.
func (a ClientAttempt) Matches(expected ClientAttempt) bool {
	u, v := a.Use, expected.Use
	x, y := u.Attempt, v.Attempt

	return validLease(a.Lease) && a.Lease == expected.Lease && u.DecisionID != "" && u.DecisionID == v.DecisionID &&
		u.Snapshot.ID != "" && u.Snapshot == v.Snapshot && u.Version == v.Version && u.Version.RequestID == x.RequestID &&
		sameAttempt(x, y, a.Lease.Process) && samePlacement(u.Placement, v.Placement, x)
}

func sameAttempt(x, y fleet.AttemptFence, peer fleet.ClientProcess) bool {
	return x.RequestID != "" && x.RequestID == y.RequestID && x.GrantID != "" && x.GrantID == y.GrantID &&
		x.AttemptID != "" && x.AttemptID == y.AttemptID && x.LeaseID != "" && x.LeaseID == y.LeaseID &&
		x.HolderID != "" && x.HolderID == y.HolderID && x.Machine.GetMachineId() == peer.MachineID &&
		x.Machine.GetIncarnation() == peer.Incarnation && proto.Equal(x.Machine, y.Machine)
}

func samePlacement(p, q fleet.Placement, x fleet.AttemptFence) bool {
	return p.HolderID == x.HolderID && q.HolderID == x.HolderID && p.RouteID != "" && p.RouteID == q.RouteID &&
		proto.Equal(p.Destination, x.Machine) && proto.Equal(p.Destination, q.Destination) &&
		len(p.DeviceIDs) == 0 && len(q.DeviceIDs) == 0 && slices.Equal(p.Members, q.Members)
}

// ClientChild identifies the separately observed child and its process group.
type ClientChild struct {
	PID   int   `json:"pid"`
	Group int   `json:"group"`
	Start int64 `json:"start"`
}

// ClientOperation restricts the exchange to client observation and custody.
type ClientOperation string

// Client operations on the private node channel.
const (
	ClientAssociate   ClientOperation = "associate"
	ClientCurrent     ClientOperation = "current"
	ClientRegister    ClientOperation = "reserve"
	ClientConfirm     ClientOperation = "started"
	ClientStop        ClientOperation = "stop"
	ClientReclaim     ClientOperation = "reclaim"
	ClientReoffer     ClientOperation = "after-stop"
	ClientInspect     ClientOperation = "inspect"
	ClientRedeem      ClientOperation = "terminal"
	ClientAcknowledge ClientOperation = "ack"
)

// ClientCommand carries an association only for admission-bound operations.
// Inspect, stop and acknowledgement work from durable selectors alone.
type ClientCommand struct {
	Session   ClientSession
	Operation ClientOperation
	Assertion ClientAssertion
	Attempt   ClientAttempt
	EventID   string
}

// ClientRecord is the retained node observation. Empty state is uncertain.
type ClientRecord struct {
	Attempt  ClientAttempt     `json:"attempt"`
	Child    ClientChild       `json:"child"`
	State    ClientRecordState `json:"state"`
	EventID  string            `json:"eventId"`
	ExitCode int               `json:"exitCode"`
}

// ClientRecordState distinguishes an inert reservation from confirmed use.
type ClientRecordState string

// States retained by the node across relay reconnects.
const (
	ClientReserved ClientRecordState = "reserved"
	ClientStarted  ClientRecordState = "started"
	ClientLive     ClientRecordState = "live"
	ClientExited   ClientRecordState = "exited"
	ClientStopped  ClientRecordState = "stopped"
)

// ClientReply is checked against the outstanding authenticated operation.
type ClientReply struct {
	Session   ClientSession
	Operation ClientOperation
	Reading   ClientReading
	Record    ClientRecord
}

// Confirmed requires a separate post-consumption response. The controller
// may send ClientConfirm only after independently reading durable Started.
func (r ClientReply) Confirmed(session ClientSession, expected ClientAttempt) bool {
	return r.Session == session && session.accepts(expected.Lease.Process) && r.Operation == ClientConfirm &&
		r.Record.State == ClientStarted && r.Record.Attempt.Matches(expected)
}

// ClientEvents belongs to one authenticated generation. Inspection of a
// retained record does not consume a second terminal event.
type ClientEvents struct {
	session  ClientSession
	consumed sync.Map
}

// NewClientEvents opens a redemption set for a negotiated session.
func NewClientEvents(session ClientSession) (*ClientEvents, error) {
	if session.Version != ClientProtocol || session.Generation == "" || session.Host == "" ||
		session.Incarnation == "" {
		return nil, fleet.ErrRulingsUnavailable
	}
	return &ClientEvents{session: session}, nil
}

// Redeem compares with independent custody and the registered child before
// consuming a verified terminal reply. It never accepts an Acquire assertion.
func (e *ClientEvents) Redeem(reply ClientReply, expected ClientAttempt, child ClientChild) error {
	r := reply.Record
	if e == nil || reply.Session != e.session || !e.session.accepts(expected.Lease.Process) ||
		reply.Operation != ClientRedeem || !r.Attempt.Matches(expected) || r.Child != child || !r.terminal() {
		return fleet.ErrStaleRuling
	}
	if _, used := e.consumed.LoadOrStore(r.EventID, struct{}{}); used {
		return fleet.ErrStaleRuling
	}
	return nil
}

// ClientHandoff is local only. The CLI supplies selectors, never exit evidence.
type ClientHandoff struct {
	Version   int    `json:"version"`
	GrantID   string `json:"grantId"`
	RequestID string `json:"requestId"`
	Work      string `json:"work"`
	// Request is transient and stays on the Unix socket. Recompute Work before arming.
	Request *v1.AcquireRequest `json:"request"`
	Members []fleet.Member     `json:"members"`
	Child   ClientChild        `json:"child"`
}

// ClientObserverEdges are node-owned. Watch must arm independent exit
// observation before the local start barrier can open.
type ClientObserverEdges struct {
	BeforeReap  func(context.Context, ClientRecord) (ClientRecord, error)
	Lookup      func(string) (ClientRecord, error)
	Redeem      func(ClientAttempt, string) error
	Peer        func(context.Context, net.Conn) (fleet.ClientProcess, string, string, error)
	Watch       func(context.Context, ClientAttempt, ClientHandoff) (<-chan ClientRecord, error)
	Stop        func(context.Context, ClientRecord) error
	Inspect     func(context.Context, ClientAttempt) (ClientRecord, error)
	Save        func(context.Context, ClientRecord) error
	Acknowledge func(context.Context, ClientAttempt, string) error
}

// ClientObserver holds complete dependencies without starting a watcher.
type ClientObserver struct {
	Edges       ClientObserverEdges
	mu          sync.Mutex
	session     ClientSession
	channelDone <-chan struct{}
	streams     map[string]*clientAdmission
}

// NewClientObserver refuses partial kernel or persistence support.
func NewClientObserver(edges ClientObserverEdges) (*ClientObserver, error) {
	if edges.Peer == nil || edges.Watch == nil || edges.Stop == nil || edges.Inspect == nil || edges.Save == nil ||
		edges.Acknowledge == nil {
		return nil, fleet.ErrRulingsUnavailable
	}
	return &ClientObserver{Edges: edges}, nil
}

// ClientExchangeEdges are installed before Relay.Serve. CurrentSession is
// a nonblocking lookup. Ready schedules inspection after connect or new evidence.
type ClientExchangeEdges struct {
	CurrentSession func(string) (ClientSession, bool)
	Call           func(context.Context, ClientCommand) (ClientReply, error)
	Ready          func(ClientSession)
}

// ClientExchange is the controller end of the node-initiated channel.
type ClientExchange struct {
	edges       ClientExchangeEdges
	association func(ClientAssertion) (ClientAssociation, error)
}

// NewClientExchange does not dial or wait for a node.
func NewClientExchange(edges ClientExchangeEdges) (*ClientExchange, error) {
	x := &ClientExchange{edges: edges}
	if !x.Complete() {
		return nil, fleet.ErrRulingsUnavailable
	}
	return x, nil
}

// Complete also rejects an uninitialized exchange supplied by value.
func (x *ClientExchange) Complete() bool {
	return x != nil && x.edges.CurrentSession != nil && x.edges.Call != nil && x.edges.Ready != nil
}

// Connected notifies recovery only for the currently authenticated generation.
func (x *ClientExchange) Connected(s ClientSession) error {
	if !x.current(s) {
		return fleet.ErrRulingsUnavailable
	}
	x.edges.Ready(s)
	return nil
}

func (x *ClientExchange) current(s ClientSession) bool {
	if !x.Complete() || s.Version != ClientProtocol || s.Generation == "" || s.Host == "" || s.Incarnation == "" {
		return false
	}
	live, ok := x.edges.CurrentSession(s.Host)
	return ok && live == s
}

// Call fences reconnects on both sides of a request. No automatic retry.
func (x *ClientExchange) Call(ctx context.Context, command ClientCommand) (ClientReply, error) {
	if ctx.Err() != nil || !x.current(command.Session) {
		return ClientReply{}, fleet.ErrRulingsUnavailable
	}
	if !command.Valid() {
		return ClientReply{}, fleet.ErrStaleRuling
	}
	reply, err := x.edges.Call(ctx, command)
	if err != nil || ctx.Err() != nil || !x.current(command.Session) || reply.Session != command.Session ||
		reply.Operation != command.Operation ||
		!command.accepts(reply) {
		return ClientReply{}, fleet.ErrStaleRuling
	}
	return reply, nil
}

// Bound checks the local reply. The node independently verifies argv against
// the work digest and parentage against the authenticated Unix peer.
func (h ClientHandoff) Bound(r ClientRecord) bool {
	a := r.Attempt
	return h.Valid() && h.Work == a.Lease.Work && int(h.Request.GetClientPid()) == a.Lease.Process.PID &&
		h.GrantID == a.Use.Attempt.GrantID && h.RequestID == a.Use.Attempt.RequestID &&
		slices.Equal(h.Members, a.Use.Placement.Members) && r.State == ClientLive &&
		h.Child == r.Child && a.Matches(a)
}

// Valid binds the exact local argv and selectors before contacting the watcher.
func (h ClientHandoff) Valid() bool {
	request, err := SelectClient(h.Request, false)
	return err == nil && h.Version == ClientProtocol && request.Work == h.Work && h.GrantID != "" &&
		h.RequestID != "" &&
		h.Child.valid()
}

func (c ClientChild) valid() bool { return c.PID > 0 && c.Start > 0 && c.Group > 0 }

// ClientNodeChannel is opened outbound using the ordinary relay dialer.
// Serve validates commands against the negotiated generation before dispatch.
type ClientNodeChannel struct {
	Dial  func(context.Context) (net.Conn, error)
	Serve func(context.Context, net.Conn, *ClientObserver) error
}

// NewClientNodeChannel requires both outbound connection and authenticated service.
func NewClientNodeChannel(
	dial func(context.Context) (net.Conn, error),
	serve func(context.Context, net.Conn, *ClientObserver) error,
) (*ClientNodeChannel, error) {
	if dial == nil || serve == nil {
		return nil, fleet.ErrRulingsUnavailable
	}
	return &ClientNodeChannel{Dial: dial, Serve: serve}, nil
}

// Valid checks selectors before dispatch. Authentication and durable state
// checks are independent obligations of the receiving service.
func (c ClientCommand) Valid() bool {
	assertion := c.Assertion
	switch c.Operation {
	case ClientAssociate, ClientCurrent:
		return c.Session.accepts(assertion.Peer) && assertion.Connection != "" && assertion.ID != "" &&
			assertion.Request.Work != "" &&
			(!assertion.Request.AfterStop || assertion.Request.GrantID != "")
	case ClientRegister, ClientConfirm, ClientReclaim, ClientReoffer:
		return c.bound()
	case ClientStop, ClientInspect, ClientRedeem, ClientAcknowledge:
		return c.Session.accepts(c.Attempt.Lease.Process) && c.Attempt.Matches(c.Attempt) &&
			assertion == (ClientAssertion{}) && (c.Operation != ClientAcknowledge || c.EventID != "")
	default:
		return false
	}
}

func (c ClientCommand) bound() bool {
	assertion := c.Assertion
	if !c.Session.accepts(assertion.Peer) || assertion.ID == "" || assertion.Connection == "" ||
		!c.Attempt.Matches(c.Attempt) ||
		assertion.Peer != c.Attempt.Lease.Process ||
		assertion.Request.Work != c.Attempt.Lease.Work {
		return false
	}
	id := c.Attempt.Use.Attempt.GrantID
	if c.Operation == ClientReclaim || c.Operation == ClientReoffer {
		return assertion.Request.GrantID == id && assertion.Request.AfterStop == (c.Operation == ClientReoffer)
	}
	return assertion.Request.GrantID == "" && !assertion.Request.AfterStop ||
		assertion.Request.AfterStop && assertion.Request.GrantID != "" && assertion.Request.GrantID != id
}

func (c ClientCommand) accepts(reply ClientReply) bool {
	if c.Operation == ClientAssociate || c.Operation == ClientCurrent {
		return reply.Reading.Matches(ClientAssociation{Session: c.Session, Assertion: c.Assertion})
	}
	record := reply.Record
	if !record.Attempt.Matches(c.Attempt) || c.EventID != "" && c.EventID != record.EventID {
		return false
	}
	switch c.Operation {
	case ClientRegister:
		return record.State == ClientReserved
	case ClientConfirm:
		return reply.Confirmed(c.Session, c.Attempt)
	case ClientReclaim:
		return record.State == ClientLive && record.Child.valid()
	case ClientReoffer:
		return record.State == ClientStopped && record.terminal()
	case ClientRedeem, ClientAcknowledge:
		return record.terminal()
	case ClientInspect, ClientStop:
		return true
	default:
		return false
	}
}

func (reply ClientRecord) terminal() bool {
	return reply.Child.valid() && reply.EventID != "" && (reply.State == ClientExited || reply.State == ClientStopped)
}
