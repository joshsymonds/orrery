package fleettransport

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// ManagedIntent reopens the executor's private record for the precise fence.
// The caller must still check the ruling and the live route against the journal.
func ManagedIntent(root string) func(context.Context, *wire.Fence) (Intent, error) {
	return func(ctx context.Context, fence *wire.Fence) (Intent, error) {
		if ctx.Err() != nil || !completeFence(fence) || privateDirectory(root, false) != nil {
			return Intent{}, errWorkAuthority
		}
		key := ownerKey(fence)
		in, revision, err := (intentFiles{root}).Load(ctx, key)
		if err != nil || revision == 0 || !proto.Equal(in.Plan.Fence, fence) || !matchesGrant(in.Grant, fence) {
			return Intent{}, errWorkAuthority
		}
		return in, nil
	}
}

// BindingBuilder resolves authenticated source for this exact binding on
// every use. Never reuse a checkout or builder from a different occurrence.
type BindingBuilder func(context.Context, fleet.Binding) (Builder, error)

// NewManagedExecutor uses the installation binder throughout the controller
// lifecycle and selects the source independently for each build.
func NewManagedExecutor(cfg ExecutorConfig, binder fleet.Binder, source BindingBuilder) (*JournalController, error) {
	if binder == nil || source == nil || cfg.Owner == nil || cfg.LocalSession != nil {
		return nil, errWorkAuthority
	}
	return newExecutor(cfg, binder, source.PerExecution())
}

// BuildFunc adapts a source build function to Builder with its sealed blob view.
type BuildFunc[B Blobs] func(context.Context, Execution, Access) (Plan, B, error)

// Build delegates to the adapted source function.
func (build BuildFunc[B]) Build(ctx context.Context, exec Execution, access Access) (Plan, B, error) {
	return build(ctx, exec, access)
}

// PerExecution keeps the selected builder local to this execution, including
// when multiple origins have the same repository path.
func (selectBuilder BindingBuilder) PerExecution() BuildFunc[Blobs] {
	return func(ctx context.Context, exec Execution, access Access) (Plan, Blobs, error) {
		if selectBuilder == nil || exec.Source.BaseCommit != exec.Binding.Checkout.Comparison {
			return Plan{}, nil, errSource
		}
		builder, err := selectBuilder(ctx, exec.Binding)
		if err != nil {
			return Plan{}, nil, fmt.Errorf("select origin source: %w", err)
		}
		if builder == nil {
			return Plan{}, nil, errSource
		}
		plan, blobs, err := builder.Build(ctx, exec, access)
		if err != nil {
			return plan, blobs, fmt.Errorf("build origin source: %w", err)
		}
		return plan, blobs, nil
	}
}

// EvidenceStream is an already authenticated private service exchange on
// existing reach. Peer comes from the transport, never from the payload.
// Close must interrupt pending I/O. Each stream carries exactly one read.
type EvidenceStream interface {
	io.ReadWriteCloser
	Peer() (fleet.Authority, bool)
}

// Keep the private intent codec (including gob and absolute paths) off the
// connection. Record bodies are protobuf oneofs and must round trip losslessly.
type evidenceReply struct {
	Selection      *selectionMessage   `json:"selection,omitempty"`
	ApprovalDigest string              `json:"approvalDigest,omitempty"`
	Signature      []byte              `json:"signature,omitempty"`
	Challenge      []byte              `json:"challenge"`
	Binding        string              `json:"binding"`
	Class          string              `json:"class"`
	Route          string              `json:"route"`
	Files          []string            `json:"files"`
	Cancel         bool                `json:"cancel"`
	ReceiptHash    string              `json:"receiptHash"`
	StagedHash     string              `json:"stagedHash"`
	Evidence       []*fv.FleetEvidence `json:"evidence"`
	Pins           []*fv.FleetPins     `json:"pins"`
	Messages       [][]byte            `json:"messages"`
	// Reviewed is absent for ordinary work, so legacy replies are unchanged.
	Reviewed *reviewedEvidence `json:"reviewed,omitempty"`
	// Proof is absent unless a signed spot reply projects a current approval.
	Proof *activityProofReply `json:"proof,omitempty"`
}

func evidenceMessages(in Intent) []proto.Message {
	return []proto.Message{
		in.Grant.Request,
		in.Grant.Board,
		in.Grant.Ruling,
		in.Grant.Lease,
		in.Grant.Attempt,
		in.Plan.Fence,
		in.Plan.Manifest,
	}
}

func replyFor(read OwnerEvidence, challenge []byte) (evidenceReply, error) {
	in := read.Intent
	projection, present, err := projectionOf(read.Proof)
	if err != nil {
		return evidenceReply{}, err
	}
	reply := evidenceReply{
		ApprovalDigest: read.ApprovalDigest,
		Challenge:      challenge,
		Binding:        read.Binding,
		Route:          in.Route.Name, Class: in.Route.Class,
		Files:       in.Binding.Files,
		Cancel:      in.CancelRequested,
		ReceiptHash: in.Report.Status.GetReceiptSha256(),
		Pins:        read.Pins,
	}
	if present {
		reply.Proof = &projection
	}
	if read.Selection != nil {
		data, selErr := selectionFor(*read.Selection)
		if selErr != nil {
			return evidenceReply{}, selErr
		}
		reply.Selection = data
	}
	switch {
	case read.Reviewed == nil && read.ReviewedRevision == "":
	case read.Reviewed == nil || read.ReviewedRevision == "":
		return evidenceReply{}, errWorkerAuthority
	default:
		evidence, revErr := newReviewedEvidence(*read.Reviewed, read.ReviewedRevision)
		if revErr != nil {
			return evidenceReply{}, revErr
		}
		reply.Reviewed = evidence
	}
	messages := evidenceMessages(in)
	if in.Staged != nil {
		reply.StagedHash = in.Staged.ReceiptSHA256
		reply.Evidence = in.Staged.Evidence
		messages = append(messages, in.Staged.Receipt)
	}
	for _, record := range read.History.Records {
		messages = append(messages, record)
	}
	for _, msg := range messages {
		data, marshalErr := proto.Marshal(msg)
		if marshalErr != nil {
			return evidenceReply{}, errWorkerAuthority
		}
		reply.Messages = append(reply.Messages, data)
	}
	return reply, nil
}

func (r evidenceReply) read(key Key) (OwnerEvidence, error) {
	in := Intent{
		Grant: Grant{
			new(fv.FleetRequest),
			new(fv.FleetRecord),
			new(fv.FleetRecord),
			new(fv.FleetRecord),
			new(fv.FleetRecord),
		},
		Plan:            Plan{Fence: new(wire.Fence), Manifest: new(wire.Manifest)},
		Route:           fleet.Route{Name: r.Route, Class: r.Class},
		CancelRequested: r.Cancel,
		Binding:         fleet.Binding{Files: r.Files},
		Report:          Report{Status: &wire.Status{ReceiptSha256: r.ReceiptHash}},
	}
	messages := evidenceMessages(in)
	if r.StagedHash != "" {
		in.Staged = &Staged{
			Fence:         in.Plan.Fence,
			Receipt:       new(wire.Receipt),
			ReceiptSHA256: r.StagedHash,
			Evidence:      r.Evidence,
		}
		messages = append(messages, in.Staged.Receipt)
	}
	if len(r.Messages) <= len(messages) {
		return OwnerEvidence{}, errWorkerAuthority
	}
	history := fleet.History{Request: in.Grant.Request}
	for len(messages) < len(r.Messages) {
		record := new(fv.FleetRecord)
		history.Records = append(history.Records, record)
		messages = append(messages, record)
	}
	for i, msg := range messages {
		if proto.Unmarshal(r.Messages[i], msg) != nil {
			return OwnerEvidence{}, errWorkerAuthority
		}
	}
	if ownerKey(in.Plan.Fence) != key {
		return OwnerEvidence{}, errWorkerAuthority
	}
	reviewed, revision, err := r.Reviewed.admit(in)
	if err != nil {
		return OwnerEvidence{}, err
	}
	decoded, present, err := r.Proof.proof()
	if err != nil {
		return OwnerEvidence{}, err
	}
	var proof *ActivityProof
	if present {
		proof = &decoded
	}
	var selection *FixedSelection
	if r.Selection != nil {
		value, selErr := r.Selection.read()
		if selErr != nil {
			return OwnerEvidence{}, selErr
		}
		selection = &value
	}
	return OwnerEvidence{
		Selection:        selection,
		ApprovalDigest:   r.ApprovalDigest,
		Binding:          r.Binding,
		Intent:           in,
		History:          history,
		Pins:             r.Pins,
		Reviewed:         reviewed,
		ReviewedRevision: revision,
		Proof:            proof,
	}, nil
}

type evidenceRequest struct {
	Request   string `json:"request"`
	Attempt   string `json:"attempt"`
	Challenge []byte `json:"challenge"`
}

func closeEvidence(ctx context.Context, stream EvidenceStream, result *error) func() {
	var closeErr error
	closeStream := sync.OnceFunc(func() { closeErr = stream.Close() })
	stop := context.AfterFunc(ctx, closeStream)
	return func() {
		stop()
		closeStream()
		if closeErr != nil {
			*result = errWorkerAuthority
		}
	}
}

// ServeOwnerRead answers one private request from the destination bound to
// this connection. It does not accept work, journal mutations or policy.
func (c *JournalController) ServeOwnerRead(ctx context.Context, stream EvidenceStream) (result error) {
	return c.serveOwnerRead(ctx, stream, nil)
}

func (c *JournalController) serveOwnerRead(
	ctx context.Context,
	stream EvidenceStream,
	signer *SpotSigner,
) (result error) {
	if stream == nil {
		return errWorkerAuthority
	}
	defer closeEvidence(ctx, stream, &result)()
	var request evidenceRequest
	if json.NewDecoder(io.LimitReader(stream, MaxFrameBytes)).Decode(&request) != nil ||
		len(request.Challenge) != sha256.Size {
		return errWorkerAuthority
	}
	source := c.OwnerSource(stream.Peer)
	if spot, isSpot := stream.(*spotStream); isSpot {
		if signer == nil {
			return errWorkerAuthority
		}
		source = c.ownerSource(stream.Peer, spot)
	}
	key := Key{request.Request, request.Attempt}
	read, err := source(ctx, key)
	if err != nil {
		return errWorkerAuthority
	}
	if signer != nil {
		// Only the signed spot reply carries the trusted approval projection.
		proof, granted, projErr := c.projectProof(ctx, key, signer.binding, read.Intent, c.cfg.Clock.Now())
		if projErr != nil {
			return errWorkerAuthority
		}
		read.Proof = nil
		if granted {
			read.Proof = &proof
		}
	}
	reply, err := replyFor(read, request.Challenge)
	if err != nil {
		return errWorkerAuthority
	}
	if signer != nil {
		data, signErr := signer.binding.transcript(reply)
		if signErr != nil {
			return errWorkerAuthority
		}
		reply.Signature = ed25519.Sign(signer.key, data)
	}
	if json.NewEncoder(stream).Encode(reply) != nil {
		return errWorkerAuthority
	}
	return nil
}

func validController(host fleet.Authority) bool {
	return host.Controller && !host.Worker && host.Name != "" && host.Mapping != "" && host.BootID != "" &&
		host.Machine.GetMachineId() != "" && host.Machine.GetIncarnation() != ""
}

// ControllerSource reads on a private controller-authenticated stream for
// each check. A lost, redirected or replayed response confers no authority.
func ControllerSource(
	controller fleet.Authority,
	connect func(context.Context) (EvidenceStream, error),
) EvidenceSource {
	controller = controller.Snapshot()
	return func(ctx context.Context, key Key) (read OwnerEvidence, result error) {
		if !validController(controller) || connect == nil ||
			ctx.Err() != nil {
			return OwnerEvidence{}, errWorkerAuthority
		}
		stream, err := connect(ctx)
		if err != nil || stream == nil {
			return OwnerEvidence{}, errWorkerAuthority
		}
		defer closeEvidence(ctx, stream, &result)()
		peer, ok := stream.Peer()
		request := evidenceRequest{key.RequestID, key.AttemptID, make([]byte, sha256.Size)}
		if !ok || !sameOwner(controller, peer) {
			return OwnerEvidence{}, errWorkerAuthority
		}
		if _, err = rand.Read(request.Challenge); err != nil || json.NewEncoder(stream).Encode(request) != nil {
			return OwnerEvidence{}, errWorkerAuthority
		}
		var reply evidenceReply
		if json.NewDecoder(stream).Decode(&reply) != nil || !bytes.Equal(reply.Challenge, request.Challenge) {
			return OwnerEvidence{}, errWorkerAuthority
		}
		peer, ok = stream.Peer()
		if !ok || !sameOwner(controller, peer) || ctx.Err() != nil {
			return OwnerEvidence{}, errWorkerAuthority
		}
		return reply.accept(ctx, stream, key)
	}
}

func (r evidenceReply) accept(ctx context.Context, stream EvidenceStream, key Key) (OwnerEvidence, error) {
	spot, isSpot := stream.(*spotStream)
	if r.Proof != nil && !isSpot {
		// Only a signed spot reply can carry an approval projection.
		return OwnerEvidence{}, errWorkerAuthority
	}
	read, err := r.read(key)
	if err != nil {
		return OwnerEvidence{}, errWorkerAuthority
	}
	if isSpot {
		if spot.controllerSide || !spot.binding.verifies(r) || !spot.binding.matches(read.Intent) {
			return OwnerEvidence{}, errWorkerAuthority
		}
		if _, err = spot.Write([]byte{1}); err != nil || ctx.Err() != nil {
			return OwnerEvidence{}, errWorkerAuthority
		}
	}
	return read, nil
}

// StageTools runs under bootstrap custody. It must retain custody through
// handoff and leave uncertain effects for owner reconciliation on failure.
// Only the owner resolves the installed generation to local paths.
type StageTools func(context.Context, Intent, Access) error

// CreateAndStage is the creating exchange's alternative to its first save.
// The caller has authorized the plan and checked predecessors. A failed
// create (including a lost reply) never confers permission to stage.
// Recovery uses State.Load and cannot recreate an existing attempt.
func CreateAndStage(
	ctx context.Context,
	state State[Intent],
	current Authority,
	in Intent,
	stage StageTools,
) (uint64, error) {
	if state == nil || current == nil || stage == nil || ctx.Err() != nil || !in.stageable() {
		return 0, errWorkAuthority
	}
	fence := in.Plan.Fence
	key := ownerKey(fence)
	rev, err := state.Save(ctx, key, 0, in)
	if err != nil || rev == 0 {
		return 0, errUnresolvedEffect
	}
	return rev, stageSaved(ctx, state, current, in, rev, stage)
}

func stageSaved(
	ctx context.Context,
	state State[Intent],
	current Authority,
	in Intent,
	rev uint64,
	stage StageTools,
) error {
	fence := in.Plan.Fence
	if intentErr := checkStageIntent(ctx, state, ownerKey(fence), rev, fence); intentErr != nil {
		return intentErr
	}
	access, err := current.Current(ctx, in.Grant, in.Route)
	if err != nil || !boundWorker(access, in.Grant, in.Route, fence) || ctx.Err() != nil {
		return errUnresolvedEffect
	}
	// The owner checks its local approval even to acquire the bootstrap
	// marker. Only the creating writer can send it, before that first check.
	if access.Policy.Approve != nil {
		if err = access.Policy.Approve(ctx, in); err != nil {
			return fmt.Errorf("%w: approve site: %w", errUnresolvedEffect, err)
		}
		if checkErr := checkStageIntent(ctx, state, ownerKey(fence), rev, fence); checkErr != nil {
			return checkErr
		}
	}
	if err = stage(ctx, in, access); err != nil {
		return fmt.Errorf("%w: stage tools: %w", errUnresolvedEffect, err)
	}
	if ctx.Err() != nil {
		return errUnresolvedEffect
	}
	return nil
}

func (in Intent) stageable() bool {
	fence := in.Plan.Fence
	digest, err := ManifestSHA256(in.Plan.Manifest)
	return err == nil && digest == fence.GetManifestSha256() && !in.CancelRequested &&
		MatchesGrant(fence, in.Grant) && in.Binding.RequestID == fence.GetRequestId() &&
		in.Grant.Ruling.GetRuling().GetDecision() == fv.FleetDecision_FLEET_DECISION_GRANT &&
		in.Report.Residue && in.Report.EffectUncertain && proto.Equal(in.Report.Fence, fence)
}

func checkStageIntent(ctx context.Context, state State[Intent], key Key, rev uint64, fence *wire.Fence) error {
	saved, version, err := state.Load(ctx, key)
	if err != nil || version != rev || !saved.stageable() || !proto.Equal(saved.Plan.Fence, fence) || ctx.Err() != nil {
		return errUnresolvedEffect
	}
	return nil
}

type selectionMessage struct {
	Profile  json.RawMessage  `json:"profile"`
	Catalog  json.RawMessage  `json:"catalog"`
	Origin   *fv.FleetMachine `json:"origin"`
	SSHHost  string           `json:"sshHost"`
	Observed time.Time        `json:"observed"`
	Until    time.Time        `json:"until"`
}

func selectionFor(selection FixedSelection) (*selectionMessage, error) {
	if !selection.Freshness.Authenticated {
		return nil, errWorkerAuthority
	}
	profile, err := encodeCommitment(selection.Profile)
	if err != nil {
		return nil, err
	}
	catalog, err := encodeCommitment(selection.Catalog)
	if err != nil {
		return nil, err
	}
	return &selectionMessage{
		Profile:  profile,
		Catalog:  catalog,
		Origin:   selection.Origin,
		SSHHost:  selection.SSHHost,
		Observed: selection.Freshness.ObservedAt,
		Until:    selection.Freshness.ValidUntil,
	}, nil
}

func (msg selectionMessage) read() (FixedSelection, error) {
	profile, err := readSelection[fleet.Profile](msg.Profile)
	if err != nil {
		return FixedSelection{}, err
	}
	catalog, err := readSelection[fleet.Catalog](msg.Catalog)
	if err != nil {
		return FixedSelection{}, err
	}
	return FixedSelection{
		Profile:   profile,
		Catalog:   catalog,
		Origin:    msg.Origin,
		SSHHost:   msg.SSHHost,
		Freshness: fleet.Freshness{Authenticated: true, ObservedAt: msg.Observed, ValidUntil: msg.Until},
	}, nil
}

// encodeCommitment returns the canonical bytes of a profile, catalog, or journal
// pair commitment. Each shape keeps its exact field order and nil slices, so the
// saved digests do not change.
func encodeCommitment[T fleet.Profile | fleet.Catalog | JournalPair](value T) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, errWorkerAuthority
	}
	return data, nil
}

// readSelection decodes a profile or catalog and refuses any bytes that are not
// its canonical encoding, rejecting additional or duplicated selection fields.
func readSelection[T fleet.Profile | fleet.Catalog](data []byte) (T, error) {
	var selection T
	if err := json.Unmarshal(data, &selection); err != nil {
		return selection, errWorkerAuthority
	}
	canonical, err := encodeCommitment(selection)
	if err != nil || !bytes.Equal(data, canonical) {
		return selection, errWorkerAuthority
	}
	return selection, nil
}
