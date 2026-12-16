package fleettransport

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// A synchronous peer makes the cut points exact, including a competing
// journal write *inside* Append, after the controller's last ownership read.
type controllerRig struct {
	clock.Clock
	fleet.Binder
	*store.Store
	Controller
	t                                         *testing.T
	path                                      string
	cfg                                       ControllerConfig
	exec                                      Execution
	access                                    Access
	key                                       Key
	state                                     map[Key]Intent
	rev                                       map[Key]uint64
	beforeAppend                              func()
	lostReply, unreadable, offline            bool
	badBinding, badStage, badCleanup          bool
	dropLaunch, dropAck, bootstrapLeft        bool
	reclaims                                  int
	stdout                                    string
	connects, launches, cancels, seals, opens int
	proof                                     Destruction
	outcome                                   fv.FleetOutcome
	ack                                       *wire.CollectionAck
}

func (r *controllerRig) Now() time.Time { return time.Unix(1000, 0).UTC() }

func (r *controllerRig) stamp() *timestamppb.Timestamp { return timestamppb.New(r.Now()) }

func (r *controllerRig) fresh() fleet.Freshness {
	return fleet.Freshness{Authenticated: true, ObservedAt: r.Now(), ValidUntil: r.Now().Add(time.Hour)}
}

func (r *controllerRig) check(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *controllerRig) restart() {
	if r.Store != nil {
		r.check(r.Store.Close())
	}
	var err error
	r.Store, err = store.Open(r.t.Context(), r.path, storetest.NoSync())
	r.check(err)
	r.unreadable = false
	r.Controller = NewController(r.cfg)
}

func newControllerRig(t *testing.T) *controllerRig {
	t.Helper()
	r := &controllerRig{
		t:       t,
		path:    filepath.Join(t.TempDir(), "journal.db"),
		key:     Key{"request", "attempt"},
		state:   make(map[Key]Intent),
		rev:     make(map[Key]uint64),
		outcome: fv.FleetOutcome_FLEET_OUTCOME_FAILED,
	}
	r.cfg = ControllerConfig{
		Hooks:       Hooks{Clock: r},
		Journal:     r,
		Binder:      r,
		Checker:     fleet.Constraints{},
		Authority:   r,
		State:       r,
		Links:       r,
		Returns:     r,
		Destruction: r,
		Builder:     r,
	}
	storetest.Seed(t, r.path)
	r.restart()
	t.Cleanup(func() { r.check(r.Store.Close()) })
	origin := &fv.FleetMachine{MachineId: "origin", Incarnation: "o1"}
	worker := &fv.FleetMachine{MachineId: "worker", Incarnation: "w1"}
	digest := strings.Repeat("a", 64)
	component := &fv.FleetComponent{Version: "1", Sha256: digest}
	rev := &fv.FleetRevision{Commit: "code", Tree: "tree", Blob: "declaration", Sha256: digest}
	req := &fv.FleetRequest{
		RequestId: r.key.RequestID,
		Arrived:   r.stamp(),
		Origin:    origin,
		Argv:      []string{"check"},
		Keys: []*fv.FleetWorkKey{
			{Kind: fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND, Repository: "paper", WorkId: "occurrence"},
		},
		Pins: &fv.FleetPins{
			CodeRevision:       rev,
			Declaration:        rev,
			DeclarationVersion: fleet.Version,
			Profile:            "check",
			Source:             fv.FleetSource_FLEET_SOURCE_PROJECT,
			Runner:             component,
			Policy:             component,
			Capabilities:       component,
			ToolEntry:          "tools",
			LockSha256:         digest,
			LockPath:           "lock",
		},
	}
	r.check(r.SaveFleetRequest(t.Context(), req))
	grant := Grant{
		Request: req,
		Board: &fv.FleetRecord{
			RecordId: "board",
			Body:     &fv.FleetRecord_Board{Board: &fv.FleetBoard{Generation: 9, RequestIds: []string{req.RequestId}}},
		},
		Ruling: r.ruling("grant-ruling", fv.FleetDecision_FLEET_DECISION_GRANT),
		Lease: &fv.FleetRecord{
			RecordId: "lease",
			Body: &fv.FleetRecord_Lease{
				Lease: &fv.FleetLease{
					RulingId:      "grant-ruling",
					GrantId:       "g",
					HolderId:      "owner",
					Machine:       worker,
					ExclusiveHost: true,
				},
			},
		},
		Attempt: &fv.FleetRecord{
			RecordId: r.key.AttemptID,
			Body: &fv.FleetRecord_Attempt{
				Attempt: &fv.FleetAttempt{LeaseId: "lease", GrantId: "g", HolderId: "owner", Machine: worker},
			},
		},
	}
	r.appendRecords(grant.Board, grant.Ruling, grant.Lease, grant.Attempt)
	route := fleet.Route{Class: "fixed", Name: "bound"}
	r.exec = Execution{Grant: grant, Binding: fleet.Binding{RequestID: req.RequestId, Policy: component}, Route: route}
	tools := fleet.Toolchain{Entry: "tools", Lock: "lock", LockSHA256: digest, Cache: fleet.CacheAttempt}
	outputs := fleet.Outputs{
		Return:   fleet.DeliveryReturn,
		Dump:     fleet.DeliveryDeny,
		Paths:    []string{"report"},
		MaxBytes: 8,
	}
	profile := fleet.Profile{
		Tree:         ".",
		Argv:         req.Argv,
		Routes:       []fleet.Route{route},
		Locality:     fleet.LocalityPortable,
		Toolchain:    tools,
		Exclusive:    fleet.Exclusive{Host: true},
		Capabilities: fleet.Capabilities{Platform: "linux"},
		Outputs:      outputs,
	}
	inventory := fleet.Inventory{
		Policy:    component,
		OutputCap: outputs,
		Known:     fleet.Catalog{Platforms: []string{"linux"}, Entries: []string{"tools"}},
		Facts: fleet.Facts{
			AsOf:   r.Now(),
			Origin: fleet.Observation{Host: "pc", Machine: origin, Freshness: r.fresh()},
			Machines: []fleet.Observation{
				{
					Host:       "box",
					Machine:    worker,
					Freshness:  r.fresh(),
					Platform:   "linux",
					Toolchains: []fleet.Toolchain{tools},
				},
			},
			Leases: []*fv.FleetRecord{grant.Lease},
		},
		Hosts: []fleet.Authority{
			{Name: "pc", Machine: origin, OriginPC: true},
			{Name: "box", Machine: worker, Worker: true},
		},
		Classes: []fleet.Class{{Name: "fixed", Hosts: []string{"box"}, Reach: []string{"pc"}}},
		Routes:  []fleet.Reach{{Route: route, Origin: origin, Destination: worker}},
	}
	r.access = Access{
		Candidate: fleet.Candidate{
			Profile:     profile,
			Origin:      origin,
			Destination: worker,
			Inventory:   inventory,
			Route:       route,
		},
		Policy: Policy{
			Tool:    ToolConfig{ClosureSHA256: digest, Runner: component, Entry: "tools", LockSHA256: digest},
			Outputs: outputs,
		},
	}
	return r
}

func (r *controllerRig) ruling(id string, decision fv.FleetDecision) *fv.FleetRecord {
	return &fv.FleetRecord{
		RecordId: id,
		Body: &fv.FleetRecord_Ruling{
			Ruling: &fv.FleetRuling{BoardId: "board", BoardGeneration: 9, Decision: decision},
		},
	}
}

func (r *controllerRig) history(ctx context.Context) fleet.History {
	h, err := r.Store.ReadFleetHistory(ctx, r.key.RequestID)
	r.check(err)
	return h
}

func (r *controllerRig) appendRecords(records ...*fv.FleetRecord) {
	for _, rec := range records {
		rec.RequestId = r.key.RequestID
		rec.Recorded = r.stamp()
	}
	r.check(
		r.Store.AppendFleetRecords(
			r.t.Context(),
			fleet.Append{
				RequestID:        r.key.RequestID,
				ExpectedSequence: int64(len(r.history(r.t.Context()).Records)),
				Records:          records,
			},
		),
	)
}

func (r *controllerRig) AppendFleetRecords(ctx context.Context, batch fleet.Append) error {
	if hook := r.beforeAppend; hook != nil {
		r.beforeAppend = nil
		hook()
	}
	if err := r.Store.AppendFleetRecords(ctx, batch); err != nil {
		return err
	}
	if r.lostReply {
		r.lostReply = false
		r.unreadable = true
		return io.ErrUnexpectedEOF
	}
	return nil
}

func (r *controllerRig) ReadFleetHistory(ctx context.Context, id string) (fleet.History, error) {
	if r.unreadable {
		return fleet.History{}, io.ErrUnexpectedEOF
	}
	return r.Store.ReadFleetHistory(ctx, id)
}

func (r *controllerRig) Current(context.Context, Grant, fleet.Route) (Access, error) {
	return r.access, nil
}

func (r *controllerRig) Revalidate(_ context.Context, b fleet.Binding, request *fv.FleetRequest) error {
	if r.badBinding || !proto.Equal(b.Policy, request.Pins.Policy) {
		return errors.New("private details")
	}
	return nil
}

func (r *controllerRig) VerifyDestroyed(context.Context, *fv.FleetMachine) (Destruction, error) {
	return r.proof, nil
}

func (r *controllerRig) Load(_ context.Context, k Key) (Intent, uint64, error) {
	return r.state[k], r.rev[k], nil
}

func (r *controllerRig) Save(_ context.Context, k Key, expected uint64, in Intent) (uint64, error) {
	if r.rev[k] != expected {
		return 0, errors.New("conflict")
	}
	r.rev[k]++
	r.state[k] = in
	return r.rev[k], nil
}

func (r *controllerRig) List(context.Context) ([]Key, error) {
	keys := make([]Key, 0, len(r.state))
	for k := range r.state {
		keys = append(keys, k)
	}
	return keys, nil
}

type rigBlobs struct{}

func (rigBlobs) Open(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("src")), nil
}

func (rigBlobs) Close() error { return nil }

func rigHash(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

func (r *controllerRig) Build(_ context.Context, in Execution, access Access) (Plan, Blobs, error) {
	req := in.Grant.Request
	manifest := &wire.Manifest{
		Pins:                req.Pins,
		Origin:              req.Origin,
		Argv:                req.Argv,
		Tree:                ".",
		InstalledTreeSha256: rigHash("tree"),
		Tool: &wire.Tool{
			ClosureSha256: access.Policy.Tool.ClosureSHA256,
			Cache:         wire.Cache_CACHE_ATTEMPT,
		},
		Code: []*wire.File{{Path: "file", Content: &wire.Blob{Sha256: rigHash("src"), SizeBytes: 3}}},
		Outputs: &wire.OutputPolicy{
			MaxBytes: proto.Int64(8),
			Files:    wire.Delivery_DELIVERY_RETURN,
			Dumps:    wire.Delivery_DELIVERY_DENY,
			Outputs:  []*wire.Output{{Path: "report", Required: true, Delivery: wire.Delivery_DELIVERY_RETURN}},
		},
	}
	digest, err := ManifestSHA256(manifest)
	r.check(err)
	return Plan{Manifest: manifest, Fence: controllerFence(in.Grant, digest)}, rigBlobs{}, nil
}

type rigLink struct {
	r        *controllerRig
	plan     Plan
	frames   []*wire.Frame
	uploaded bool
}

func (r *controllerRig) Connect(_ context.Context, _ Grant, _ fleet.Route, plan Plan) (Link, error) {
	r.connects++
	k := Key{plan.Fence.RequestId, plan.Fence.AttemptId}
	if !proto.Equal(r.state[k].Plan.Fence, plan.Fence) || !r.state[k].Report.Residue {
		r.t.Fatal("connect preceded durable intent")
	}
	if r.offline {
		return nil, io.ErrClosedPipe
	}
	return &rigLink{r: r, plan: plan}, nil
}

func (r *controllerRig) Cleanup(context.Context, Grant, fleet.Route, *wire.Fence) error {
	if r.bootstrapLeft {
		return io.ErrClosedPipe
	}
	return nil
}

func (l *rigLink) Close() error { return nil }

func (l *rigLink) Receive(context.Context) (*wire.Frame, error) {
	if len(l.frames) == 0 {
		return nil, io.EOF
	}
	frame := l.frames[0]
	l.frames = l.frames[1:]
	return frame, nil
}

func (l *rigLink) Send(_ context.Context, f *wire.Frame) error {
	r := l.r
	if !proto.Equal(f.Fence, l.plan.Fence) {
		r.t.Fatal("wrong operation fence")
	}
	reply := &wire.Frame{Version: ProtocolVersion, Fence: proto.CloneOf(f.Fence)}
	switch {
	case f.GetPrepare() != nil:
		reply.Operation = &wire.Frame_Status{Status: &wire.Status{Phase: wire.Phase_PHASE_STAGING}}
	case f.GetUpload() != nil:
		l.uploaded = l.uploaded || string(f.GetUpload().Data) == "src"
		return nil
	case f.GetLaunch() != nil:
		if !l.uploaded {
			r.t.Fatal("launch before source transfer")
		}
		r.launches++
		if r.dropLaunch {
			return nil
		}
		reply.Operation = &wire.Frame_Receipt{Receipt: l.receipt()}
	case f.GetInspect() != nil:
		reply.Operation = &wire.Frame_Receipt{Receipt: l.receipt()}
	case f.GetCancel() != nil:
		r.cancels++
		if r.launches == 0 {
			reply.Operation = &wire.Frame_Status{
				Status: &wire.Status{Phase: wire.Phase_PHASE_NOT_STARTED, CancelRequested: true},
			}
		} else {
			reply.Operation = &wire.Frame_Receipt{Receipt: l.receipt()}
		}
	case f.GetResume() != nil:
		if f.GetResume().StdoutOffset != 2 || r.stdout != "ab" {
			r.t.Fatal("wrong durable offset")
		}
		reply.Operation = &wire.Frame_Progress{
			Progress: &wire.Progress{Channel: wire.Channel_CHANNEL_STDOUT, Offset: 2, Redacted: []byte("c")},
		}
	case f.GetCollect() != nil:
		reply.Operation = &wire.Frame_Download{
			Download: &wire.Chunk{Sha256: f.GetCollect().Sha256, Data: []byte("answer")},
		}
	case f.GetAcknowledge() != nil:
		if r.ack != nil && !proto.Equal(r.ack, f.GetAcknowledge()) {
			r.t.Fatal("disposition changed")
		}
		r.ack = proto.CloneOf(f.GetAcknowledge())
		if r.dropAck {
			return nil
		}
		reply.Operation = &wire.Frame_Collected{Collected: r.ack}
	case f.GetCleanup() != nil:
		reply.Operation = &wire.Frame_Cleaned{
			Cleaned: &wire.CleanupReceipt{
				CleanupId:        "clean",
				ScopeEmpty:       true,
				WorkspaceRemoved: true,
				SpoolRemoved:     true,
				BusyReleased:     !r.badCleanup,
				Collection:       r.ack,
				Completed:        r.stamp(),
			},
		}
	default:
		r.t.Fatalf("unexpected operation %T", f.Operation)
	}
	l.frames = append(l.frames, reply)
	return nil
}

func (l *rigLink) receipt() *wire.Receipt {
	f := l.plan.Fence
	result := &fv.FleetResult{LeaseId: f.LeaseId, Machine: f.Machine, AttemptId: f.AttemptId, Outcome: l.r.outcome}
	if result.Outcome == fv.FleetOutcome_FLEET_OUTCOME_FAILED {
		result.ExitStatus = proto.Int32(75)
	} else {
		result.EffectUncertain = true
	}
	var stdout *wire.Blob
	if l.r.stdout != "" {
		stdout = &wire.Blob{SizeBytes: 3, Sha256: rigHash("abc")}
	}
	return &wire.Receipt{
		Stdout:              stdout,
		Result:              result,
		Readings:            &fv.FleetReadings{Machine: f.Machine, AttemptId: f.AttemptId, CpuUsec: proto.Int64(19)},
		InstalledTreeSha256: l.plan.Manifest.InstalledTreeSha256,
		ClosureSha256:       l.plan.Manifest.Tool.ClosureSha256,
		Artifacts: []*wire.Artifact{
			{
				Output:   l.plan.Manifest.Outputs.Outputs[0],
				Evidence: &fv.FleetEvidence{ArtifactId: "report", SizeBytes: 6, Sha256: rigHash("answer")},
			},
		},
	}
}

type rigImport struct {
	Observer
	r     *controllerRig
	stage Staged
	data  string
}

func (r *controllerRig) Begin(_ context.Context, plan Plan, _ Policy, observer Observer) (Import, error) {
	return &rigImport{Observer: observer, r: r, stage: Staged{Fence: plan.Fence}}, nil
}

func (r *controllerRig) Open(_ context.Context, c Committed, id string) (io.ReadCloser, error) {
	r.opens++
	if id != "report" || c.Result == nil || c.Readings == nil {
		return nil, io.ErrUnexpectedEOF
	}
	return io.NopCloser(strings.NewReader("answer")), nil
}

func (r *controllerRig) Reclaim(_ context.Context, fence *wire.Fence, _ fleet.Journal) error {
	if r.ack.GetDiscard() == nil || !proto.Equal(fence, r.state[r.key].Plan.Fence) {
		r.t.Fatal("unsafe reclamation")
	}
	r.reclaims++
	return nil
}

func (i *rigImport) Cursor() *wire.Cursor { return &wire.Cursor{StdoutOffset: int64(len(i.r.stdout))} }

func (i *rigImport) Progress(_ context.Context, fence *wire.Fence, progress *wire.Progress) error {
	if !proto.Equal(fence, i.stage.Fence) || progress.Offset != int64(len(i.r.stdout)) {
		return io.ErrUnexpectedEOF
	}
	i.r.stdout += string(progress.Redacted)
	return nil
}

func (i *rigImport) Accept(_ context.Context, receipt *wire.Receipt) error {
	i.stage.Receipt = receipt
	i.stage.Evidence = []*fv.FleetEvidence{receipt.Artifacts[0].Evidence}
	var err error
	i.stage.ReceiptSHA256, err = ReceiptSHA256(i.stage.Fence, receipt)
	return err
}

func (i *rigImport) WriteChunk(_ context.Context, chunk *wire.Chunk) error {
	i.data += string(chunk.Data)
	return nil
}

func (i *rigImport) Seal(context.Context) (Staged, error) {
	i.r.seals++
	if i.data != "answer" {
		return Staged{}, io.ErrUnexpectedEOF
	}
	if i.r.badStage {
		i.stage.ReceiptSHA256 = rigHash("wrong")
	}
	return i.stage, nil
}

func (i *rigImport) Close() error { return nil }

func (r *controllerRig) audit(ctx context.Context, want int, attempt, lease string, released, residue bool) {
	r.t.Helper()
	var current, active *fv.FleetRecord
	results, samples := 0, 0
	for _, record := range r.history(ctx).Records {
		switch {
		case record.GetLease() != nil:
			current = record
		case record.GetAttempt() != nil:
			active = record
		case record.GetResult() != nil:
			results++
		case record.GetReadings() != nil:
			samples++
		}
	}
	owner := current.GetLease()
	r.t.Logf(
		"accepted=%d readings=%d attempt=%s lease=%s holder=%s incarnation=%s released=%t residue=%t launches=%d",
		results,
		samples,
		active.RecordId,
		current.RecordId,
		owner.HolderId,
		owner.Machine.Incarnation,
		owner.Released,
		r.state[r.key].Report.Residue,
		r.launches,
	)
	if results != want || samples != want || active.RecordId != attempt || current.RecordId != lease ||
		owner.Released != released ||
		owner.HolderId != "owner" ||
		owner.Machine.Incarnation != "w1" ||
		r.state[r.key].Report.Residue != residue {
		r.t.Fatal("unexpected journal ownership, acceptance or residue")
	}
	if !r.unreadable {
		_, err := r.ReadResult(ctx, r.key)
		if (err == nil) != (want == 1) {
			r.t.Fatalf("caller visibility mismatch: %v", err)
		}
	}
}

func (r *controllerRig) release() Release {
	r.appendRecords(r.ruling("release", fv.FleetDecision_FLEET_DECISION_RELEASE))
	return Release{
		Fence:            r.state[r.key].Plan.Fence,
		RulingID:         "release",
		LeaseRecordID:    "released",
		ExpectedSequence: int64(len(r.history(r.t.Context()).Records)),
	}
}

func (r *controllerRig) replaceAttempt() {
	next := proto.CloneOf(r.exec.Grant.Attempt)
	next.SupersedesRecordId = next.RecordId
	next.RecordId = "new-attempt"
	r.appendRecords(next)
	r.exec.Grant.Attempt = next
}

func (r *controllerRig) replaceLease() {
	next := proto.CloneOf(r.exec.Grant.Lease)
	next.SupersedesRecordId = next.RecordId
	next.RecordId = "new-lease"
	r.appendRecords(next)
}

func TestFleetR7_Fencing(t *testing.T) {
	t.Run("authority-changes-after-seal", func(t *testing.T) {
		r := newControllerRig(t)
		ctx := t.Context()
		r.cfg.Barrier = func(_ context.Context, _ Key, at Boundary) error {
			if at == BeforeCommit {
				r.badBinding = true
			}
			return nil
		}
		r.restart()
		report, err := r.Execute(ctx, r.exec)
		if err == nil || report.Reason != wire.Reason_REASON_AUTHORITY || r.seals != 1 || r.ack != nil {
			t.Fatal("published after binding changed")
		}
		r.audit(ctx, 0, "attempt", "lease", false, true)
		r.cfg.Barrier = nil
		r.badBinding = false
		r.restart()
		_, err = r.Reconcile(ctx, r.key, nil)
		r.check(err)
		if r.seals != 1 || r.launches != 1 {
			t.Fatal("re-imported duplicate receipt")
		}
		r.audit(ctx, 1, "attempt", "lease", false, false)
	})
	t.Run("commit-lost-reply-and-duplicate", func(t *testing.T) {
		r := newControllerRig(t)
		ctx := t.Context()
		r.audit(t.Context(), 0, "attempt", "lease", false, false)
		r.lostReply = true
		r.beforeAppend = func() {
			r.audit(ctx, 0, "attempt", "lease", false, true)
			if _, err := r.OpenResult(ctx, r.key, "report"); err == nil || r.opens != 0 {
				t.Fatal("staging leaked")
			}
		}
		if _, err := r.Execute(ctx, r.exec); err == nil || r.ack != nil {
			t.Fatal("acknowledged uncertain commit")
		}
		r.audit(t.Context(), 1, "attempt", "lease", false, true)
		r.restart()
		report, err := r.Reconcile(ctx, r.key, nil)
		r.check(err)
		result, err := r.ReadResult(ctx, r.key)
		r.check(err)
		if result.Result.GetResult().GetExitStatus() != 75 || result.Readings.GetReadings().GetCpuUsec() != 19 ||
			report.EffectUncertain ||
			report.ResultID != r.ack.GetCommittedResultId() {
			t.Fatal("lost ordinary exit or exact disposition")
		}
		file, err := r.OpenResult(ctx, r.key, "report")
		r.check(err)
		data, err := io.ReadAll(file)
		r.check(err)
		r.check(file.Close())
		if string(data) != "answer" {
			t.Fatal("wrong committed bytes")
		}
		if _, err = r.OpenResult(ctx, r.key, "unknown"); err == nil || r.opens != 1 {
			t.Fatal("uncommitted artifact opened")
		}
		if _, err = r.Execute(ctx, r.exec); err == nil {
			t.Fatal("executed twice")
		}
		_, err = r.Reconcile(ctx, r.key, nil)
		r.check(err)
		if r.launches != 1 || r.seals != 1 {
			t.Fatal("double execution or import")
		}
		r.audit(t.Context(), 1, "attempt", "lease", false, false)
		if _, err = r.Settle(
			ctx,
			Release{Fence: report.Fence, RulingID: "grant-ruling", LeaseRecordID: "bad", ExpectedSequence: 6},
		); err == nil {
			t.Fatal("grant released lease")
		}
		release := r.release()
		wrong := release
		wrong.Fence = proto.CloneOf(release.Fence)
		wrong.Fence.Machine.Incarnation = "w2"
		if _, err = r.Settle(ctx, wrong); err == nil {
			t.Fatal("wrong incarnation released")
		}
		staleRelease := release
		staleRelease.ExpectedSequence--
		if _, err = r.Settle(ctx, staleRelease); err == nil {
			t.Fatal("ignored expected release sequence")
		}
		r.audit(ctx, 1, "attempt", "lease", false, false)
		r.lostReply = true
		if _, err = r.Settle(ctx, release); err == nil {
			t.Fatal("unverified release")
		}
		r.restart()
		done, err := r.Settle(ctx, release)
		r.check(err)
		if !done.Released {
			t.Fatal("release lost")
		}
		r.audit(t.Context(), 1, "attempt", "released", true, false)
	})
	t.Run("attempt-races-append", func(t *testing.T) {
		r := newControllerRig(t)
		r.beforeAppend = r.replaceAttempt
		if _, err := r.Execute(t.Context(), r.exec); err == nil || r.ack != nil {
			t.Fatal("late result accepted")
		}
		r.audit(t.Context(), 0, "new-attempt", "lease", false, true)
		r.dropAck = true
		if _, err := r.Reconcile(t.Context(), r.key, nil); err == nil || r.reclaims != 0 {
			t.Fatal("reclaimed before discard confirmation")
		}
		r.dropAck = false
		r.restart()
		_, err := r.Reconcile(t.Context(), r.key, nil)
		r.check(err)
		if r.ack.GetDiscard() == nil || r.reclaims != 1 || r.cancels != 1 {
			t.Fatal("late return not explicitly discarded")
		}
		r.audit(t.Context(), 0, "new-attempt", "lease", false, false)
		if _, err = r.Settle(t.Context(), r.release()); err == nil {
			t.Fatal("released successor attempt")
		}
	})
	t.Run("lease-races-release", func(t *testing.T) {
		r := newControllerRig(t)
		_, err := r.Execute(t.Context(), r.exec)
		r.check(err)
		release := r.release()
		r.beforeAppend = func() {
			r.appendRecords(r.ruling("next-grant", fv.FleetDecision_FLEET_DECISION_GRANT))
			next := proto.CloneOf(r.exec.Grant.Lease)
			next.GetLease().RulingId = "next-grant"
			next.SupersedesRecordId = next.RecordId
			next.RecordId = "new-lease"
			r.appendRecords(next)
		}
		if _, err = r.Settle(t.Context(), release); err == nil {
			t.Fatal("released new lease")
		}
		r.audit(t.Context(), 1, "attempt", "new-lease", false, false)
	})
	for _, kind := range []string{"pins", "binding", "lease", "attempt", "reservation", "route", "device", "ruling", "unsupported"} {
		t.Run(kind, func(t *testing.T) {
			r := newControllerRig(t)
			input := r.exec
			switch kind {
			case "pins":
				input.Grant.Request = proto.CloneOf(input.Grant.Request)
				input.Grant.Request.Pins.LockSha256 = rigHash("wrong")
			case "binding":
				r.badBinding = true
			case "lease":
				r.replaceLease()
			case "attempt":
				r.replaceAttempt()
			case "reservation":
				other := proto.CloneOf(input.Grant.Lease)
				other.RecordId = "unrelated"
				r.access.Candidate.Inventory.Facts.Leases = append(r.access.Candidate.Inventory.Facts.Leases, other)
			case "route":
				r.access.Candidate.Route.Name = "other"
			case "device":
				r.access.Candidate.DeviceIDs = []string{"not-granted"}
			case "ruling":
				r.appendRecords(r.ruling("wait", fv.FleetDecision_FLEET_DECISION_HOLD))
			case "unsupported":
				r.cfg.Builder = nil
				r.restart()
			}
			report, err := r.Execute(t.Context(), input)
			if err == nil || report.Reason == 0 || r.connects != 0 || len(r.state) != 0 ||
				strings.Contains(err.Error(), "private") {
				t.Fatal("invalid admission or unsafe refusal")
			}
		})
	}
	t.Run("wrong-staging-identity", func(t *testing.T) {
		r := newControllerRig(t)
		r.badStage = true
		if _, err := r.Execute(t.Context(), r.exec); err == nil || r.ack != nil {
			t.Fatal("bad seal published")
		}
		r.audit(t.Context(), 0, "attempt", "lease", false, true)
	})
}

func TestFleetR7_Reconcile(t *testing.T) {
	t.Run("resume-sealed-stream", func(t *testing.T) {
		r := newControllerRig(t)
		ctx := t.Context()
		r.dropLaunch = true
		if _, err := r.Execute(ctx, r.exec); err == nil {
			t.Fatal("expected link loss")
		}
		r.restart()
		r.stdout = "ab"
		_, err := r.Reconcile(ctx, r.key, nil)
		r.check(err)
		if r.stdout != "abc" || r.launches != 1 {
			t.Fatal("did not resume from verified offset")
		}
		r.audit(ctx, 1, "attempt", "lease", false, false)
	})
	t.Run("cancel-before-launch", func(t *testing.T) {
		r := newControllerRig(t)
		ctx := t.Context()
		r.cfg.Barrier = func(ctx context.Context, key Key, at Boundary) error {
			if at == BeforeLaunch {
				_, err := r.Cancel(ctx, key)
				r.check(err)
			}
			return nil
		}
		r.restart()
		if _, err := r.Execute(ctx, r.exec); err == nil || r.launches != 0 || r.cancels != 1 {
			t.Fatal("late launch after cancellation")
		}
		r.restart()
		report, err := r.ReadReceipt(ctx, r.key)
		r.check(err)
		if report.Cleanup == nil || report.EffectUncertain {
			t.Fatal("never-started cleanup not persisted")
		}
		r.audit(t.Context(), 0, "attempt", "lease", false, false)
	})
	t.Run("interrupted-lost-ack-cleanup", func(t *testing.T) {
		r := newControllerRig(t)
		ctx := t.Context()
		r.dropLaunch = true
		reply, err := r.Execute(ctx, r.exec)
		if err == nil || !reply.LinkLost || !reply.EffectUncertain {
			t.Fatal("disconnect became command outcome")
		}
		r.audit(t.Context(), 0, "attempt", "lease", false, true)
		r.offline = true
		if _, err = r.Cancel(ctx, r.key); err == nil || !r.state[r.key].CancelRequested {
			t.Fatal("lost cancel")
		}
		r.restart()
		r.offline = false
		r.dropAck = true
		r.outcome = fv.FleetOutcome_FLEET_OUTCOME_INTERRUPTED
		if _, err = r.Reconcile(ctx, r.key, nil); err == nil || r.cancels != 1 || r.ack == nil {
			t.Fatal("cancel did not collect interrupted attempt")
		}
		r.audit(t.Context(), 1, "attempt", "lease", false, true)
		r.restart()
		r.dropAck = false
		r.badCleanup = true
		if _, err = r.Reconcile(ctx, r.key, nil); err == nil {
			t.Fatal("incomplete cleanup accepted")
		}
		r.audit(t.Context(), 1, "attempt", "lease", false, true)
		r.badCleanup = false
		r.bootstrapLeft = true
		if _, err = r.Reconcile(ctx, r.key, nil); err == nil || r.state[r.key].Report.Cleanup == nil {
			t.Fatal("bootstrap residue lost")
		}
		release := r.release()
		if _, err = r.Settle(ctx, release); err == nil {
			t.Fatal("released with bootstrap residue")
		}
		r.audit(t.Context(), 1, "attempt", "lease", false, true)
		r.restart()
		r.bootstrapLeft = false
		connects := r.connects
		report, err := r.Reconcile(ctx, r.key, nil)
		r.check(err)
		if !report.EffectUncertain || r.connects != connects || r.launches != 1 || r.seals != 1 {
			t.Fatal("replayed effects")
		}
		_, err = r.Settle(ctx, release)
		r.check(err)
		r.audit(t.Context(), 1, "attempt", "released", true, false)
	})
	t.Run("superseded-residue-and-destruction", func(t *testing.T) {
		r := newControllerRig(t)
		ctx := t.Context()
		r.dropLaunch = true
		if _, err := r.Execute(ctx, r.exec); err == nil {
			t.Fatal("missing disconnect")
		}
		r.replaceAttempt()
		r.restart()
		r.offline = true
		machine := r.exec.Grant.Lease.GetLease().Machine
		r.proof = Destruction{
			Machine:   proto.CloneOf(machine),
			Freshness: r.fresh(),
			Evidence:  &fv.FleetEvidence{ArtifactId: "provider", Sha256: rigHash("proof"), SizeBytes: 5},
		}
		r.proof.Machine.Incarnation = "replacement"
		if _, err := r.Reconcile(ctx, r.key, nil); err == nil {
			t.Fatal("wrong incarnation cleared residue")
		}
		r.proof.Machine = machine
		r.proof.Freshness.ValidUntil = r.Now()
		if _, err := r.Reconcile(ctx, r.key, nil); err == nil {
			t.Fatal("stale evidence cleared residue")
		}
		r.audit(t.Context(), 0, "new-attempt", "lease", false, true)
		if _, err := r.Execute(ctx, r.exec); err == nil || len(r.state) != 1 {
			t.Fatal("ran successor before reconciliation")
		}
		r.proof.Freshness = r.fresh()
		report, err := r.Reconcile(ctx, r.key, nil)
		r.check(err)
		if report.Destroyed == nil || !report.EffectUncertain || report.Released {
			t.Fatal("destruction confused with effect or release")
		}
		r.restart()
		r.audit(t.Context(), 0, "new-attempt", "lease", false, false)
		r.offline = false
		r.dropLaunch = false
		r.ack = nil
		next, err := r.Execute(ctx, r.exec)
		r.check(err)
		if next.ResultID == "" || r.launches != 2 {
			t.Fatal("fresh Warden attempt failed")
		}
		if _, err = r.ReadResult(ctx, r.key); err == nil {
			t.Fatal("successor exposed as old result")
		}
		t.Logf(
			"after independent destruction: successor accepted=1 original accepted=0 lease=lease released=%t",
			next.Released,
		)
	})
}

// Broker stand-in on the opposite side of the publication port. A reply can
// be lost even after the entire batch is durable; refuse any separate append.
type joinedPeer struct {
	*controllerRig
	publishes, disposals int
	blocked              bool
}

func (p *joinedPeer) CheckWork(context.Context, *wire.Fence) error {
	if p.blocked {
		return fleet.ErrStaleRuling
	}
	return nil
}
func (p *joinedPeer) CheckCancel(context.Context, *wire.Fence, *fleet.AttemptClaim) error {
	return fleet.ErrStaleRuling
}
func (p *joinedPeer) Unstarted(context.Context, Key) bool { return false }
func (p *joinedPeer) ObserveFleet(_ context.Context, report Report) error {
	if report.Disposed() {
		p.disposals++
	}
	return nil
}
func (p *joinedPeer) PublishFleet(ctx context.Context, report Report, pair Committed, seq int64) error {
	p.publishes++
	if !report.Residue || seq != 4 || p.ack != nil {
		p.t.Fatal("wrong publication boundary")
	}
	release := proto.CloneOf(p.exec.Grant.Lease)
	release.SupersedesRecordId, release.RecordId = "lease", "released"
	release.GetLease().RulingId, release.GetLease().Released = "end", true
	ruling := p.ruling("end", fv.FleetDecision_FLEET_DECISION_RELEASE)
	ruling.Recorded, ruling.RequestId = p.stamp(), p.key.RequestID
	p.check(
		p.Store.AppendFleetRecords(
			ctx,
			fleet.Append{
				RequestID:        p.key.RequestID,
				ExpectedSequence: seq,
				Records:          []*fv.FleetRecord{pair.Readings, pair.Result, ruling, release},
			},
		),
	)
	p.unreadable = true
	return io.ErrUnexpectedEOF
}

func (p *joinedPeer) bind(t *testing.T) {
	t.Helper()
	controller, ok := p.Controller.(*JournalController)
	if !ok {
		t.Fatal("missing journal controller")
	}
	p.check(controller.BindCompletion(p))
}

func TestFleetR9_AttemptSettlement(t *testing.T) {
	t.Run("restart after joined commit before acknowledgement", func(t *testing.T) {
		ctx := t.Context()
		r := newControllerRig(t)
		port := &joinedPeer{controllerRig: r}
		r.beforeAppend = func() { t.Fatal("independent transport append") }
		port.bind(t)
		if _, err := r.Execute(ctx, r.exec); err == nil || r.ack != nil || r.launches != 1 || port.publishes != 1 {
			t.Fatal("lost reply acknowledged", err)
		}
		r.restart()
		port.bind(t)
		result, err := r.ReadResult(ctx, r.key)
		r.check(err)
		report, err := r.Cancel(ctx, r.key)
		r.check(err)
		if !report.Released || report.Residue || r.ack.GetCommittedResultId() != result.Result.RecordId ||
			r.launches != 1 ||
			r.cancels != 0 ||
			port.publishes != 1 ||
			port.disposals != 1 {
			t.Fatal("terminal subscription raced cancellation", report)
		}
	})
	t.Run("claim at launch barrier fences effect", func(t *testing.T) {
		r := newControllerRig(t)
		port := &joinedPeer{controllerRig: r}
		r.cfg.Barrier = func(_ context.Context, _ Key, at Boundary) error {
			if at == BeforeLaunch {
				port.blocked = true
			}
			return nil
		}
		r.restart()
		port.bind(t)
		if _, err := r.Execute(
			t.Context(),
			r.exec,
		); err == nil || !port.blocked || r.launches != 0 ||
			!r.state[r.key].Report.Residue {
			t.Fatal("unfenced launch or dropped staging charge")
		}
	})
}
