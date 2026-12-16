package fleettransport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// ExecutorConfig contains private controller bindings, not project configuration.
// Owner hands off one already connected descriptor to the verified
// session helper. Only the destination owns the supervisor and its authority.
type ExecutorConfig struct {
	Work    WorkObserver
	Stage   StageTools
	SpotPin SSHResolver
	// Publish replaces the standalone append, including during reconciliation.
	Publish func(context.Context, fleet.Append, Report) error
	Hooks
	Journal                                      fleet.Journal
	Authority                                    Authority
	Destruction                                  DestructionVerifier
	BootstrapBusy                                Busy
	PrivateRoot, HelperExecutable, SSHExecutable string
	Owner                                        OwnerHandoff
	// LocalSession is the older in-process adapter, never an SSH fallback.
	LocalSession func(context.Context, Endpoint) (*os.File, error)
}

// NewExecutor binds the dormant Controller without admitting or retrying work.
func NewExecutor(cfg ExecutorConfig) (*JournalController, error) {
	binder := fleet.LocalBinder{}
	return newExecutor(cfg, binder, NewBuilder(SourceConfig{Binder: binder, Snapshots: fleet.LocalResolver{}}))
}

func newExecutor(cfg ExecutorConfig, binder fleet.Binder, builder Builder) (*JournalController, error) {
	if cfg.Journal == nil || cfg.Authority == nil || cfg.BootstrapBusy == nil ||
		!filepath.IsAbs(cfg.HelperExecutable) ||
		privateDirectory(cfg.PrivateRoot, false) != nil {
		return nil, errWorkAuthority
	}
	if cfg.Clock == nil {
		cfg.Clock = clock.System{}
	}
	links := NewLinker(
		LinkConfig{
			Hooks:            cfg.Hooks,
			Authority:        cfg.Authority,
			Bootstrap:        SessionBootstrap{Busy: cfg.BootstrapBusy},
			SSHExecutable:    cfg.SSHExecutable,
			SpotPin:          cfg.SpotPin,
			HelperExecutable: cfg.HelperExecutable,
		},
	)
	links.Owner = cfg.Owner
	if cfg.LocalSession != nil {
		if cfg.Owner != nil {
			return nil, errWorkAuthority
		}
		links.Owner = localSession(cfg.LocalSession)
	}
	state := intentFiles{cfg.PrivateRoot}
	journal := cfg.Journal
	if cfg.Publish != nil {
		journal = publishingJournal{journal, state, cfg.Publish}
	}
	return NewController(
		ControllerConfig{
			Work:        cfg.Work,
			Stage:       cfg.Stage,
			Bootstrap:   SessionBootstrap{Busy: cfg.BootstrapBusy},
			Hooks:       cfg.Hooks,
			Journal:     journal,
			Binder:      binder,
			Checker:     fleet.Constraints{},
			Authority:   cfg.Authority,
			Destruction: cfg.Destruction,
			State:       state,
			Builder:     builder,
			Links:       links,
			Returns:     NewResultStore(filepath.Join(cfg.PrivateRoot, "returns")),
		},
	), nil
}

type localSession func(context.Context, Endpoint) (*os.File, error)

func (s localSession) ConnectOwner(ctx context.Context, c OwnerConnection) (*os.File, error) {
	return s(ctx, c.Endpoint)
}

// Pending lists private keys for restart reconciliation, including tombstones.
// A listing never substitutes for ReadReceipt and a fresh journal read.
func (c *JournalController) Pending(ctx context.Context) ([]Key, error) {
	if !c.configured() {
		return nil, errUnsupportedWork
	}
	keys, err := c.cfg.State.List(ctx)
	if err != nil {
		return nil, errUnresolvedEffect
	}
	return keys, nil
}

// Keep private Go metadata separate from protobufs with oneofs and explicit
// presence (including zero exit status). Neither codec is exposed on the wire.
type intentRecord struct {
	Revision   uint64 `json:"revision"`
	Local      []byte `json:"local"`
	Request    []byte `json:"request"`
	Board      []byte `json:"board"`
	Ruling     []byte `json:"ruling"`
	Lease      []byte `json:"lease"`
	Attempt    []byte `json:"attempt"`
	Manifest   []byte `json:"manifest"`
	Fence      []byte `json:"fence"`
	Receipt    []byte `json:"receipt"`
	Collection []byte `json:"collection"`
	Cleanup    []byte `json:"cleanup"`
}

func (r *intentRecord) fields(in Intent) map[proto.Message]*[]byte {
	grant := in.Grant
	fields := map[proto.Message]*[]byte{
		grant.Request:        &r.Request,
		grant.Board:          &r.Board,
		grant.Ruling:         &r.Ruling,
		grant.Lease:          &r.Lease,
		grant.Attempt:        &r.Attempt,
		in.Plan.Fence:        &r.Fence,
		in.Plan.Manifest:     &r.Manifest,
		in.Report.Collection: &r.Collection,
		in.Report.Cleanup:    &r.Cleanup,
	}
	if in.Staged != nil {
		fields[in.Staged.Receipt] = &r.Receipt
	}
	return fields
}

func (r *intentRecord) encode(in Intent) error {
	if !proto.Equal(in.Plan.Fence, in.Report.Fence) ||
		in.Staged != nil && !proto.Equal(in.Plan.Fence, in.Staged.Fence) {
		return errResidue
	}
	for field, data := range r.fields(in) {
		b, err := proto.Marshal(field)
		if err != nil {
			return errResidue
		}
		*data = b
	}
	in.Grant = Grant{}
	in.Plan = Plan{}
	in.Report.Fence = nil
	in.Report.Collection = nil
	in.Report.Cleanup = nil
	if in.Staged != nil {
		staged := *in.Staged
		staged.Fence = nil
		staged.Receipt = nil
		in.Staged = &staged
	}
	var buf bytes.Buffer
	if gob.NewEncoder(&buf).Encode(in) != nil {
		return errResidue
	}
	r.Local = buf.Bytes()
	return nil
}

func (r *intentRecord) decode() (Intent, error) {
	var in Intent
	if r.Revision == 0 || gob.NewDecoder(bytes.NewReader(r.Local)).Decode(&in) != nil {
		return Intent{}, errResidue
	}
	in.Grant = Grant{
		Request: new(fv.FleetRequest),
		Board:   new(fv.FleetRecord),
		Ruling:  new(fv.FleetRecord),
		Lease:   new(fv.FleetRecord),
		Attempt: new(fv.FleetRecord),
	}
	in.Plan.Fence = new(wire.Fence)
	in.Plan.Manifest = new(wire.Manifest)
	if in.Staged != nil {
		in.Staged.Receipt = new(wire.Receipt)
	}
	if len(r.Collection) != 0 {
		in.Report.Collection = new(wire.CollectionAck)
	}
	if len(r.Cleanup) != 0 {
		in.Report.Cleanup = new(wire.CleanupReceipt)
	}
	for field, data := range r.fields(in) {
		if field.ProtoReflect().IsValid() && proto.Unmarshal(*data, field) != nil {
			return Intent{}, errResidue
		}
	}
	in.Report.Fence = proto.CloneOf(in.Plan.Fence)
	if in.Staged != nil {
		in.Staged.Fence = proto.CloneOf(in.Plan.Fence)
	}
	return in, nil
}

type intentFiles struct{ root string }

func (s intentFiles) path(k Key) string {
	return filepath.Join(
		s.root,
		fmt.Sprintf("intent-%x", sha256.Sum256([]byte(fmt.Sprintf("%q:%q", k.RequestID, k.AttemptID)))),
	)
}
func (s intentFiles) read(path string) (Intent, uint64, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	var rec intentRecord
	if err != nil || json.Unmarshal(data, &rec) != nil {
		return Intent{}, 0, errors.Join(errResidue, err)
	}
	in, err := rec.decode()
	if err != nil || s.path(ownerKey(in.Plan.Fence)) != path {
		return Intent{}, 0, errResidue
	}
	return in, rec.Revision, nil
}
func (s intentFiles) Load(_ context.Context, k Key) (Intent, uint64, error) { return s.read(s.path(k)) }
func (s intentFiles) List(context.Context) ([]Key, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, errResidue
	}
	var keys []Key
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "intent-") {
			continue
		}
		in, _, loadErr := s.read(filepath.Join(s.root, entry.Name()))
		if loadErr != nil {
			return nil, errResidue
		}
		keys = append(keys, ownerKey(in.Plan.Fence))
	}
	return keys, nil
}
func (s intentFiles) Save(ctx context.Context, key Key, expected uint64, next Intent) (uint64, error) {
	dir, err := os.Open(filepath.Clean(s.root))
	if err != nil {
		return 0, errResidue
	}
	defer dir.Close()
	if unix.Flock(int(dir.Fd()), unix.LOCK_EX) != nil {
		return 0, errResidue
	}
	prev, rev, err := s.Load(ctx, key)
	if err != nil && !errors.Is(err, os.ErrNotExist) || expected != rev || ownerKey(next.Plan.Fence) != key ||
		rev != 0 &&
			(!prev.Report.Residue || !proto.Equal(next.Plan.Fence, prev.Plan.Fence) && !promotesBuild(prev, next)) {
		return 0, errResidue
	}
	rec := intentRecord{Revision: rev + 1}
	if rec.encode(next) != nil || publishPrivate(dir, s.path(key), rec) != nil {
		return 0, errResidue
	}
	return rec.Revision, nil
}

// A trailing unterminated line is buffered until Accept checks the final
// hashes. Count those bytes on this connection only, never after restart.
func receivedCursor(sink Import) *wire.Cursor {
	cursor := sink.Cursor()
	if cursor == nil {
		return &wire.Cursor{}
	}
	if in, ok := sink.(*receiving); ok {
		in.mu.Lock()
		defer in.mu.Unlock()
		cursor.StdoutOffset += int64(len(in.channels[0].pending))
		cursor.StderrOffset += int64(len(in.channels[1].pending))
		cursor.DiagnosticOffset += int64(len(in.channels[2].pending))
	}
	return cursor
}

func (p privateResults) reclaimAbsent(ctx context.Context, fence *wire.Fence, journal fleet.Journal) error {
	id, err := messageDigest(fence)
	if err != nil {
		return errReturn
	}
	dir := filepath.Join(p.root, id)
	_, err = os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errReturn
	}
	if p.Reclaim(ctx, fence, journal) != nil {
		return errReturn
	}
	if err = os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errReturn
	}
	return nil
}

// Worker lives in the trusted destination owner, not in the disposable
// helper. All sessions on that destination share one ownership table.
type Worker struct {
	destination *Destination
	changes     *notifications
}

// NewWorker supplies real isolation, custody, verification and recovery.
func NewWorker(ctx context.Context, cfg WorkerConfig) (*Worker, error) {
	if _, err := identifyWorker(ctx, cfg.Authority); err != nil || privateDirectory(cfg.PrivateRoot, false) != nil {
		return nil, errWorkerAuthority
	}
	if cfg.Runtime == nil {
		cfg.Runtime = NewRuntime(cfg.Hooks)
	}
	cfg.Installer, cfg.Tools, cfg.Egress = NewInstaller(), NewTools(cfg.Hooks), NewEgress()
	owner := NewSupervisor(cfg)
	changes := &notifications{State: owner.State, changed: make(chan struct{})}
	owner.State = changes
	owner.Egress = notifyingEgress{owner.Egress, changes}
	if err := owner.Recover(ctx); err != nil {
		return nil, errResidue
	}
	return &Worker{owner, changes}, nil
}

// Serve binds only this stdio subscription to ctx. Closing the client must
// not stop an accepted launch or discard its uncollected return.
func (w *Worker) Serve(ctx context.Context, src io.Reader, dst io.Writer) error {
	return NewStdio(
		w.destination.Authority,
		&subscription{Destination: w.destination, changes: w.changes},
	).Serve(ctx, src, dst)
}

// Wake subscribers after a checkpoint or a guarded write. A notification is
// only a hint: always reread under the destination's ownership checks.
type notifications struct {
	State[Ownership]
	mu      sync.Mutex
	changed chan struct{}
}

func (n *notifications) signal() {
	n.mu.Lock()
	defer n.mu.Unlock()
	close(n.changed)
	n.changed = make(chan struct{})
}
func (n *notifications) watch() <-chan struct{} { n.mu.Lock(); defer n.mu.Unlock(); return n.changed }
func (n *notifications) Save(ctx context.Context, k Key, rev uint64, o Ownership) (uint64, error) {
	defer n.signal()
	next, err := n.State.Save(ctx, k, rev, o)
	if err != nil {
		return 0, fmt.Errorf("save ownership: %w", err)
	}
	return next, nil
}

type notifyingEgress struct {
	Egress
	changes *notifications
}

func (e notifyingEgress) Open(ctx context.Context, ws Workspace, root string) (Spool, error) {
	s, err := e.Egress.Open(ctx, ws, root)
	if err != nil {
		return nil, errReturn
	}
	return notifyingSpool{s, e.changes}, nil
}

type notifyingSpool struct {
	Spool
	changes *notifications
}
type notifyingWriter struct {
	io.Writer
	changes *notifications
}

func (w notifyingWriter) Write(b []byte) (int, error) {
	defer w.changes.signal()
	n, err := w.Writer.Write(b)
	if err != nil {
		return n, fmt.Errorf("write progress: %w", err)
	}
	return n, nil
}
func (s notifyingSpool) Streams() Streams {
	streams := s.Spool.Streams()
	streams.Stdout = notifyingWriter{streams.Stdout, s.changes}
	streams.Stderr = notifyingWriter{streams.Stderr, s.changes}
	streams.Diagnostic = notifyingWriter{streams.Diagnostic, s.changes}
	pulse := streams.Pulse
	streams.Pulse = func(ctx context.Context, p *fv.FleetReadings) error { defer s.changes.signal(); return pulse(ctx, p) }
	return streams
}

// A snapshot Handle alone cannot drive Execute: subscribe on launch and
// again from the controller's durable cursor after a live Inspect. A Resume
// after a receipt instead requests just the missing bytes, not another receipt.
type subscription struct {
	*Destination
	changes *notifications
	live    bool
}

func (s *subscription) snapshot(
	ctx context.Context,
	req *wire.Frame,
) (status *wire.Status, terminal *wire.Frame, err error) {
	err = s.Destination.Handle(ctx, req, func(frame *wire.Frame) error {
		if frame.GetStatus() != nil {
			status = frame.GetStatus()
		} else {
			terminal = frame
		}
		return nil
	})
	return status, terminal, err
}

// liveSnapshot is the status read of a live follow; see Destination.inspectLoaded.
func (s *subscription) liveSnapshot(
	ctx context.Context,
	req *wire.Frame,
) (status *wire.Status, terminal *wire.Frame, err error) {
	err = s.Destination.inspectLoaded(ctx, req, func(frame *wire.Frame) error {
		if frame.GetStatus() != nil {
			status = frame.GetStatus()
		} else {
			terminal = frame
		}
		return nil
	})
	return status, terminal, err
}

func (s *subscription) Handle(ctx context.Context, req *wire.Frame, send func(*wire.Frame) error) error {
	if cursor := req.GetResume(); cursor != nil {
		if s.live {
			s.live = false
			return s.followLive(ctx, req.Fence, cursor, send)
		}
		return s.replay(ctx, req.Fence, cursor, false, send)
	}
	if req.GetLaunch() == nil && req.GetCancel() == nil && req.GetInspect() == nil {
		return s.Destination.Handle(ctx, req, send)
	}
	status, terminal, err := s.snapshot(ctx, req)
	if err != nil {
		return err
	}
	if status == nil {
		return send(terminal)
	}
	if terminal.GetReceipt() != nil {
		if statusErr := sessionStatus(workerReply{req.Fence, send}, status); statusErr != nil {
			return statusErr
		}
		return send(terminal)
	}
	if req.GetLaunch() != nil {
		return s.follow(ctx, req.Fence, &wire.Cursor{}, send)
	}
	if req.GetCancel() != nil {
		return s.follow(ctx, req.Fence, nil, send)
	}
	s.live = activePhase(status.Phase)
	return sessionStatus(workerReply{req.Fence, send}, status)
}

func activePhase(phase wire.Phase) bool {
	return phase == wire.Phase_PHASE_RUNNING || phase == wire.Phase_PHASE_PROVISIONING ||
		phase == wire.Phase_PHASE_COLLECTING
}

func sessionStatus(reply workerReply, status *wire.Status) error {
	// Failed installation or cancellation can have disposed a never-started
	// workspace already. Ask for the idempotent Cleanup proof in the usual way.
	if status.Phase == wire.Phase_PHASE_CLEANED && status.ReceiptSha256 == "" {
		return reply.status(&wire.Status{Phase: wire.Phase_PHASE_NOT_STARTED, CancelRequested: status.CancelRequested})
	}
	return reply.status(status)
}

func (s *subscription) follow(
	ctx context.Context,
	fence *wire.Fence,
	cursor *wire.Cursor,
	send func(*wire.Frame) error,
) error {
	return s.track(ctx, fence, cursor, send, s.snapshot)
}

// followLive follows an attempt live. Its status is read only from a loaded
// attempt, so a live follow never reopens, restores or takes custody of one.
func (s *subscription) followLive(
	ctx context.Context,
	fence *wire.Fence,
	cursor *wire.Cursor,
	send func(*wire.Frame) error,
) error {
	return s.track(ctx, fence, cursor, send, s.liveSnapshot)
}

func (s *subscription) track(
	ctx context.Context,
	fence *wire.Fence,
	cursor *wire.Cursor,
	send func(*wire.Frame) error,
	read func(context.Context, *wire.Frame) (*wire.Status, *wire.Frame, error),
) error {
	reply := workerReply{fence, send}
	inspect := &wire.Frame{
		Version:   ProtocolVersion,
		Fence:     fence,
		Operation: &wire.Frame_Inspect{Inspect: &wire.Inspect{}},
	}
	var previous wire.Phase
	for {
		changed := s.changes.watch()
		status, terminal, err := read(ctx, inspect)
		if err != nil {
			return err
		}
		if status == nil {
			return send(terminal)
		}
		updateErr := s.update(ctx, reply, status, terminal, cursor, previous)
		if updateErr != nil && !errors.Is(updateErr, errLiveDeferred) {
			return updateErr
		}
		if updateErr == nil {
			previous = status.Phase
		}
		if terminal.GetReceipt() != nil {
			return send(terminal)
		}
		if !activePhase(status.Phase) {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ErrLinkLost
		}
	}
}

// errLiveDeferred ends one live update without a status or replay, because the
// attempt moved on after the snapshot. The follow waits for its next notification.
var errLiveDeferred = errors.New("live update deferred to a fresh snapshot")

func (s *subscription) update(
	ctx context.Context,
	reply workerReply,
	status *wire.Status,
	terminal *wire.Frame,
	cursor *wire.Cursor,
	previous wire.Phase,
) error {
	phase := status.Phase
	switch {
	case cursor != nil && phase == wire.Phase_PHASE_RUNNING && terminal.GetReceipt() == nil:
		// A running attempt's output is read-only, so a live follow never takes custody.
		deferred, err := s.Destination.observe(ctx, reply.fence, cursor, reply)
		if err != nil {
			return err
		}
		if deferred {
			return errLiveDeferred
		}
	case cursor != nil &&
		(phase == wire.Phase_PHASE_RUNNING || phase == wire.Phase_PHASE_COLLECTING || terminal.GetReceipt() != nil):
		if err := s.replay(ctx, reply.fence, cursor, true, reply.send); err != nil {
			return err
		}
	}
	// Cancel drains before replying. A live status would solicit a Resume
	// ahead of the pending disposition, racing the terminal replay.
	if phase != previous && (cursor != nil || !activePhase(phase)) {
		return sessionStatus(reply, status)
	}
	return nil
}

func (s *subscription) replay(
	ctx context.Context,
	fence *wire.Fence,
	cursor *wire.Cursor,
	live bool,
	send func(*wire.Frame) error,
) error {
	req := &wire.Frame{Version: ProtocolVersion, Fence: fence, Operation: &wire.Frame_Resume{Resume: cursor}}
	return s.Destination.Handle(ctx, req, func(frame *wire.Frame) error {
		if frame.GetStatus() != nil || !live && frame.GetPulse() != nil {
			return nil
		}
		if p := frame.GetProgress(); p != nil {
			end := p.Offset + int64(len(p.Redacted))
			switch p.Channel {
			case wire.Channel_CHANNEL_STDOUT:
				cursor.StdoutOffset = end
			case wire.Channel_CHANNEL_STDERR:
				cursor.StderrOffset = end
			case wire.Channel_CHANNEL_DIAGNOSTIC:
				cursor.DiagnosticOffset = end
			default:
				return ErrFrame
			}
		}
		return send(frame)
	})
}

// Never allow the standalone release or result writer alongside the broker.
type publishingJournal struct {
	fleet.Journal
	state   State[Intent]
	publish func(context.Context, fleet.Append, Report) error
}

func (j publishingJournal) AppendFleetRecords(ctx context.Context, batch fleet.Append) error {
	if len(batch.Records) != 2 || batch.Records[0].GetReadings() == nil || batch.Records[1].GetResult() == nil {
		return errStaleGrant
	}
	key := Key{RequestID: batch.RequestID, AttemptID: batch.Records[1].GetResult().AttemptId}
	in, _, err := j.state.Load(ctx, key)
	if err != nil || in.Staged == nil || !proto.Equal(in.Staged.Fence, in.Report.Fence) {
		return errReturnIntegrity
	}
	pair := (&exchange{Intent: in, key: key}).publication(batch.Records[0].Recorded)
	if !proto.Equal(pair[0], batch.Records[0]) || !proto.Equal(pair[1], batch.Records[1]) {
		return errReturnIntegrity
	}
	return j.publish(ctx, batch, in.Report)
}

// ReplayResult recovers even the prefix received before a disconnect. Read
// bounded windows from the committed sealed set, not a live progress cache.
func (c *JournalController) ReplayResult(ctx context.Context, key Key, out Observer) error {
	committed, err := c.ReadResult(ctx, key)
	returns, ok := c.cfg.Returns.(privateResults)
	if err != nil || !ok || out == nil {
		return errReturnIntegrity
	}
	dir, err := setDirectory(returns.root, committed.Fence, false)
	if err != nil {
		return errReturnIntegrity
	}
	defer dir.Close()
	receipt := committed.Receipt
	streams := []struct {
		name    string
		channel wire.Channel
		blob    *wire.Blob
	}{
		{stdoutName, wire.Channel_CHANNEL_STDOUT, receipt.Stdout},
		{stderrName, wire.Channel_CHANNEL_STDERR, receipt.Stderr},
		{diagnosticName, wire.Channel_CHANNEL_DIAGNOSTIC, receipt.Diagnostic},
	}
	for _, stream := range streams {
		info, statErr := dir.stat(stream.name)
		if statErr != nil || stream.blob == nil || info.Size != stream.blob.SizeBytes || info.Nlink != 1 ||
			info.Mode&unix.S_IFMT != unix.S_IFREG {
			return errReturnIntegrity
		}
		channel := guardedChannel{name: stream.name, stamp: info, size: info.Size, channel: stream.channel}
		if replayErr := channel.replayCommitted(ctx, dir, committed.Fence, stream.blob.Sha256, out); replayErr != nil {
			return replayErr
		}
	}
	return nil
}

func (c *guardedChannel) replayCommitted(
	ctx context.Context,
	dir outputDir,
	fence *wire.Fence,
	digest string,
	out Observer,
) error {
	// Verify before exposing even the first byte; window checks the same
	// inode, size and change stamp before and after every read on both passes.
	hasher := sha256.New()
	for _, emit := range []bool{false, true} {
		for off := int64(0); off < c.size; {
			data, err := c.window(dir, off, c.size)
			if err != nil || ctx.Err() != nil {
				return errReturnIntegrity
			}
			if emit {
				err = sendProgress(ctx, out, fence, c.channel, off, data)
			} else {
				_, err = hasher.Write(data)
			}
			if err != nil {
				return errReturnIntegrity
			}
			off += int64(len(data))
		}
		if fmt.Sprintf("%x", hasher.Sum(nil)) != digest {
			return errReturnIntegrity
		}
	}
	return nil
}
