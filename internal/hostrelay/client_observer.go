package hostrelay

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/joshsymonds/orrery/internal/fleet"
)

type clientAdmission struct {
	peer                           localPeer
	reading                        ClientReading
	done                           <-chan struct{}
	registered, confirmed, reoffer string
}

// Activate installs the authenticated outbound channel generation. Canceling
// the channel drops its admissions without affecting durable attempts.
func (o *ClientObserver) Activate(ctx context.Context, session ClientSession) error {
	if _, err := NewClientEvents(session); err != nil || ctx.Err() != nil {
		return fleet.ErrStaleRuling
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.channelDone = ctx.Done()
	o.session = session
	o.streams = make(map[string]*clientAdmission)
	context.AfterFunc(ctx, func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.session == session && o.channelDone == ctx.Done() {
			o.session = ClientSession{}
			o.streams = nil
		}
	})
	return nil
}

func (o *ClientObserver) remember(ctx context.Context, nonce string, socket localPeer, proc fleet.ClientProcess) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.streams == nil || o.streams[nonce] != nil {
		return
	}
	proc.Host, proc.Incarnation = o.session.Host, o.session.Incarnation
	selection := ClientAssociation{Session: o.session, Assertion: ClientAssertion{Connection: nonce, Peer: proc}}
	entry := &clientAdmission{peer: socket, reading: ClientReading{Association: selection}, done: ctx.Done()}
	o.streams[nonce] = entry
	context.AfterFunc(ctx, func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.streams[nonce] == entry {
			delete(o.streams, nonce)
		}
	})
}

// ReadClientPeer refreshes a same-user socket observation and its live cwd.
func ReadClientPeer(conn net.Conn, config string, measure MachineMeasure) (fleet.ClientProcess, string, string, error) {
	socket := hostPeer(conn)
	cwd, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(socket.pid), "cwd"))
	peer, ok := socket.observe(measure)
	if err != nil || !ok || !filepath.IsAbs(cwd) || !filepath.IsAbs(config) {
		return fleet.ClientProcess{}, "", "", fleet.ErrStaleRuling
	}
	return peer, cwd, config, nil
}

func (o *ClientObserver) current(ctx context.Context, cmd ClientCommand) (ClientReading, error) {
	entry := o.streams[cmd.Assertion.Connection]
	if entry == nil {
		return ClientReading{}, fleet.ErrStaleRuling
	}
	select {
	case <-entry.done:
		return ClientReading{}, fleet.ErrStaleRuling
	default:
	}
	peer, cwd, config, err := o.Edges.Peer(ctx, entry.peer.conn)
	peer.Host, peer.Incarnation = cmd.Session.Host, cmd.Session.Incarnation
	selection := ClientAssociation{Session: cmd.Session, Assertion: cmd.Assertion}
	result := ClientReading{Association: selection, Directory: cwd, Config: config}
	old := entry.reading.Association.Assertion
	if err != nil || peer != old.Peer || peer != cmd.Assertion.Peer || !result.Matches(selection) {
		return ClientReading{}, fleet.ErrStaleRuling
	}
	if cmd.Operation == ClientAssociate && old.ID == "" {
		entry.reading = result
		return result, nil
	}
	if cmd.Operation == ClientAssociate || result != entry.reading ||
		cmd.Attempt.Lease.Directory != "" && cwd != cmd.Attempt.Lease.Directory {
		return ClientReading{}, fleet.ErrStaleRuling
	}
	return result, nil
}

// Dispatch is for the authenticated node channel only. Local callers never
// receive this surface, including stop, registration and event redemption.
func (o *ClientObserver) Dispatch(ctx context.Context, cmd ClientCommand) (ClientReply, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if ctx.Err() != nil || cmd.Session != o.session || !cmd.Valid() {
		return ClientReply{}, fleet.ErrStaleRuling
	}
	select {
	case <-o.channelDone:
		return ClientReply{}, fleet.ErrStaleRuling
	default:
	}
	reply := ClientReply{Operation: cmd.Operation, Session: cmd.Session}
	if cmd.Assertion.ID != "" {
		reading, err := o.current(ctx, cmd)
		if err != nil {
			return ClientReply{}, err
		}
		if cmd.Operation == ClientAssociate || cmd.Operation == ClientCurrent {
			reply.Reading = reading
			return reply, nil
		}
	}
	record, err := o.record(ctx, cmd)
	reply.Record = record
	if err != nil || !cmd.accepts(reply) {
		return ClientReply{}, fleet.ErrStaleRuling
	}
	if cmd.Operation == ClientReoffer {
		o.streams[cmd.Assertion.Connection].reoffer = cmd.Assertion.Request.GrantID
	}
	return reply, nil
}

func (o *ClientObserver) register(ctx context.Context, cmd ClientCommand) (ClientRecord, error) {
	entry := o.streams[cmd.Assertion.Connection]
	grant := cmd.Attempt.Use.Attempt.GrantID
	record := ClientRecord{Attempt: cmd.Attempt, State: ClientReserved}
	if cmd.Operation == ClientConfirm {
		if entry.registered != grant {
			return ClientRecord{}, fleet.ErrStaleRuling
		}
		record.State = ClientStarted
	} else if entry.registered != "" || cmd.Assertion.Request.AfterStop && entry.reoffer != cmd.Assertion.Request.GrantID {
		return ClientRecord{}, fleet.ErrStaleRuling
	}
	if err := o.Edges.Save(ctx, record); err != nil {
		return ClientRecord{}, err
	}
	entry.registered = grant
	if record.State == ClientStarted {
		entry.confirmed = grant
	}
	return record, nil
}

func (o *ClientObserver) record(ctx context.Context, cmd ClientCommand) (ClientRecord, error) {
	selection := cmd.Attempt
	if cmd.Operation == ClientRegister || cmd.Operation == ClientConfirm {
		return o.register(ctx, cmd)
	}
	result, err := o.Edges.Inspect(ctx, selection)
	if err != nil || !result.Attempt.Matches(selection) || cmd.EventID != "" && cmd.EventID != result.EventID {
		return ClientRecord{}, fleet.ErrStaleRuling
	}
	switch cmd.Operation {
	case ClientInspect, ClientReclaim, ClientReoffer:
		return result, nil
	case ClientAssociate, ClientCurrent, ClientRegister, ClientConfirm:
		return ClientRecord{}, fleet.ErrStaleRuling
	case ClientStop:
		if !result.terminal() {
			if stopErr := o.Edges.Stop(ctx, result); stopErr != nil {
				return ClientRecord{}, stopErr
			}
			return o.Edges.Inspect(ctx, selection)
		}
	case ClientRedeem:
		if o.Edges.Redeem == nil {
			return ClientRecord{}, fleet.ErrStaleRuling
		}
		return result, o.Edges.Redeem(selection, result.EventID)
	case ClientAcknowledge:
		return result, o.Edges.Acknowledge(ctx, selection, cmd.EventID)
	}
	return result, nil
}

// ClientLocalRequest selects exactly one phase. BeforeReap supplies the
// original live binding only, never an exit status.
type ClientLocalRequest struct {
	Arm        *ClientHandoff `json:"arm,omitempty"`
	BeforeReap *ClientRecord  `json:"beforeReap,omitempty"`
}

func (o *ClientObserver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	var in ClientLocalRequest
	d := json.NewDecoder(req.Body)
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || (in.Arm == nil) == (in.BeforeReap == nil) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	result, err := o.local(req.Context(), in)
	if err != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if err = json.NewEncoder(w).Encode(result); err != nil {
		return
	}
}

func (o *ClientObserver) local(ctx context.Context, in ClientLocalRequest) (ClientRecord, error) {
	socket, ok := ctx.Value(localPeerKey{}).(localPeer)
	if !ok || o.Edges.Lookup == nil {
		return ClientRecord{}, fleet.ErrStaleRuling
	}
	var grant string
	if in.Arm != nil {
		grant = in.Arm.GrantID
	} else {
		grant = in.BeforeReap.Attempt.Use.Attempt.GrantID
	}
	result, err := o.Edges.Lookup(grant)
	if err != nil {
		return ClientRecord{}, err
	}
	peer, cwd, _, err := o.Edges.Peer(ctx, socket.conn)
	lease := result.Attempt.Lease
	peer.Host, peer.Incarnation = lease.Process.Host, lease.Process.Incarnation
	if err != nil || peer.Start != socket.start || peer != lease.Process || cwd != lease.Directory {
		return ClientRecord{}, fleet.ErrStaleRuling
	}
	if in.Arm != nil {
		return o.arm(ctx, result, *in.Arm)
	}
	return o.beforeReap(ctx, result, in.BeforeReap)
}

func (o *ClientObserver) beforeReap(
	ctx context.Context,
	result ClientRecord,
	live *ClientRecord,
) (ClientRecord, error) {
	if live.State != ClientLive || live.Child != result.Child || !live.Attempt.Matches(result.Attempt) ||
		live.EventID != "" ||
		live.ExitCode != 0 {
		return ClientRecord{}, fleet.ErrStaleRuling
	}
	if o.Edges.BeforeReap == nil {
		return ClientRecord{}, fleet.ErrStaleRuling
	}
	result, err := o.Edges.BeforeReap(ctx, result)
	if err != nil || !result.terminal() {
		return ClientRecord{}, fleet.ErrStaleRuling
	}
	return result, nil
}

func (o *ClientObserver) arm(ctx context.Context, record ClientRecord, handoff ClientHandoff) (ClientRecord, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if record.State != ClientStarted {
		return ClientRecord{}, fleet.ErrStaleRuling
	}
	record.State, record.Child = ClientLive, handoff.Child
	if !handoff.Bound(record) {
		return ClientRecord{}, fleet.ErrStaleRuling
	}
	for _, entry := range o.streams {
		if entry.confirmed != handoff.GrantID {
			continue
		}
		select {
		case <-entry.done:
			return ClientRecord{}, fleet.ErrStaleRuling
		case <-o.channelDone:
			return ClientRecord{}, fleet.ErrStaleRuling
		default:
		}
		_, err := o.Edges.Watch(ctx, record.Attempt, handoff)
		return record, err
	}
	return ClientRecord{}, fleet.ErrStaleRuling
}

// Keep the private wire and on-disk names independent of the broker's Use.
type clientUse struct {
	Snapshot   fleet.SnapshotRef    `json:"snapshot"`
	DecisionID string               `json:"decisionId"`
	Version    fleet.RequestVersion `json:"version"`
	Attempt    fleet.AttemptFence   `json:"attempt"`
	Placement  fleet.Placement      `json:"placement"`
}

type encodedAttempt struct {
	Lease fleet.ClientLease `json:"lease"`
	Use   clientUse         `json:"use"`
}

// MarshalJSON encodes only durable selectors.
func (a ClientAttempt) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(encodedAttempt{a.Lease, clientUse(a.Use)})
	if err != nil {
		return nil, fleet.ErrStaleRuling
	}
	return data, nil
}

// UnmarshalJSON reads the same selectors for inspection and local binding.
func (a *ClientAttempt) UnmarshalJSON(data []byte) error {
	var encoded encodedAttempt
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&encoded) != nil {
		return fleet.ErrStaleRuling
	}
	*a = ClientAttempt{Lease: encoded.Lease, Use: fleet.Use(encoded.Use)}
	return nil
}
