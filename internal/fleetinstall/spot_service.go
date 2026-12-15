package fleetinstall

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

const spotReady = "ready"

// SpotOwner is a private service lifetime. Subscriptions share the existing
// owner socket. Only a bootstrap can establish the journal verifier.
type SpotOwner struct {
	// Recovered publishes the local authority only after bootstrap succeeds.
	Recovered   func(ft.DestinationAuthority)
	binding     ft.SpotBinding
	live        ft.SpotProof
	reads       chan *subscription
	ready       chan struct{}
	destination Destination
}

type subscription struct {
	*os.File
	done chan struct{}
	once sync.Once
}

func (s *subscription) Close() error {
	s.once.Do(func() { close(s.done) })
	return nil // the owner socket loop closes the descriptor after the handoff
}

func (s *SpotOwner) accept(ctx context.Context) (ft.SpotSession, error) {
	select {
	case <-ctx.Done():
		return ft.SpotSession{}, errSpot
	case sub := <-s.reads:
		return ft.SpotSession{ReadWriteCloser: sub, Proof: s.live}, nil
	}
}

func (s *SpotOwner) handoff(ctx context.Context, export bool, file *os.File) {
	select {
	case <-s.ready:
	case <-ctx.Done():
		return
	}
	current, ok := s.live.Current()
	if !ok || current.SessionID() != s.binding.SessionID() {
		return
	}
	if export {
		var session [64]byte
		if _, err := io.ReadFull(file, session[:]); err != nil || string(session[:]) != current.SessionID() {
			return
		}
		if err := s.destination.ReceiveSpotExport(ctx, current, file); err != nil {
			return
		}
		return
	}
	sub := &subscription{File: file, done: make(chan struct{})}
	select {
	case s.reads <- sub:
	case <-ctx.Done():
		return
	}
	<-sub.done
}

// RunSpotOwner acknowledges only after recovery. Its parent detaches SSH stdio
// after the acknowledgement. Subsequent reads cannot install or rotate a key.
func RunSpotOwner(
	ctx context.Context,
	local LocalServices,
	binding ft.SpotBinding,
	live ft.SpotProof,
	in io.Reader,
	out io.Writer,
) error {
	return new(SpotOwner).run(ctx, local, binding, live, in, out)
}

func (s *SpotOwner) run(
	ctx context.Context,
	local LocalServices,
	binding ft.SpotBinding,
	live ft.SpotProof,
	in io.Reader,
	out io.Writer,
) error {
	if !binding.Valid() || live.Current == nil || live.Revoked == nil {
		return errSpot
	}
	*s = SpotOwner{
		Recovered: s.Recovered,
		binding:   binding.Snapshot(),
		live:      live,
		reads:     make(chan *subscription),
		ready:     make(chan struct{}),
	}
	session := ft.SpotDestination{Binding: s.binding, Live: live, Accept: s.accept, Handoff: s.handoff}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	session.Released = cancel
	var err error
	s.destination, err = BootstrapSpot(child, local, session, in, out)
	if err != nil {
		return err
	}
	close(s.ready)
	if s.Recovered != nil {
		s.Recovered(s.destination.Authority)
	}
	select {
	case <-child.Done():
		return nil
	case <-live.Revoked:
		return errSpot
	}
}

// SpotSubscription connects the two literal private commands to the recovered
// owner. A read never forwards an operation selector from stdin.
func SpotSubscription(ctx context.Context, root string, export bool, in io.Reader, out io.Writer) (result error) {
	dir, openErr := os.Open(filepath.Clean(filepath.Join(root, "owner")))
	if openErr != nil {
		return errSpot
	}
	defer func() { result = errors.Join(result, dir.Close()) }()
	path := fmt.Sprintf("/proc/self/fd/%d/session", dir.Fd())
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return errSpot
	}
	closed := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { closed <- conn.Close() })
	defer func() {
		if stop() {
			result = errors.Join(result, conn.Close())
		} else {
			result = errors.Join(result, ctx.Err(), <-closed)
		}
	}()
	if export {
		return forwardSpotExport(conn, in, out)
	}
	if _, err = io.WriteString(conn, "RDS1"); err != nil {
		return errSpot
	}
	var request, reply json.RawMessage
	if json.NewDecoder(io.LimitReader(conn, ft.MaxFrameBytes)).Decode(&request) != nil ||
		json.NewEncoder(out).Encode(request) != nil ||
		json.NewDecoder(in).Decode(&reply) != nil ||
		json.NewEncoder(conn).Encode(reply) != nil {
		return errSpot
	}
	var ack [1]byte
	if _, err = io.ReadFull(conn, ack[:]); err != nil || ack[0] != 1 {
		return errSpot
	}
	if n, writeErr := out.Write(ack[:]); writeErr != nil || n != 1 {
		return errSpot
	}
	return nil
}

// Both ends use the same measured release. Reject records from other
// installation protocols before interpreting their local types.
const spotProtocol = "orrery-spot-install/2"

type spotEnvelope struct {
	Protocol string `json:"protocol"`
	Record   any    `json:"record"`
}

// SpotRecord is published by the authenticated origin before invoking the
// bootstrap. The journal and export commands have no installation input.
type SpotRecord struct {
	Launch        LaunchPin       `json:"launch"`
	RequestSHA256 string          `json:"requestSha256"`
	Release       RuntimeRelease  `json:"release"`
	Deployment    Deployment      `json:"deployment"`
	Binding       ft.SpotBinding  `json:"binding"`
	Origin        fleet.Authority `json:"origin"`
	Installed     DeploymentID    `json:"installed"`
	Claim         *SpotClaim      `json:"claim"`
}

// SpotClaim contains occurrence evidence. All paths used by the owner and
// device mappings come from the destination.
type SpotClaim struct {
	Transfer      *TransferFacts    `json:"transfer,omitempty"`
	Projection    CommandProjection `json:"projection"`
	Candidate     fleet.Candidate   `json:"candidate"`
	ClosureSHA256 string            `json:"closureSha256"`
	TrustDomain   string            `json:"trustDomain"`
}

func (r SpotRecord) valid() bool {
	binding := r.Binding
	if !r.validLaunch() || !r.validPeer() || !lowerHex(r.RequestSHA256, digestLength) {
		return false
	}
	if r.Claim == nil {
		return binding.Fence == nil && len(binding.Verifier) == 0 && binding.Approval == ""
	}
	return binding.SignedApproval() && r.commitment() == binding.Approval
}

func (r SpotRecord) validLaunch() bool {
	pin, binding, peer := r.Launch, r.Binding, r.Deployment.Expected
	return operationID.MatchString(pin.Operation) && pin.Instance != "" && pin.Region != "" &&
		launcherName.MatchString(pin.Name) && pin.Key != "" && pin.Key == binding.HostKey &&
		pin.Name == binding.Worker.Name && peer.Incarnation == pin.Region+"/"+pin.Instance &&
		binding.Worker.Machine.GetIncarnation() == peer.Incarnation && peer.SSHHost == binding.Host && peer.Name == pin.Name
}

func (r SpotRecord) validPeer() bool {
	peer, binding := r.Deployment.Expected, r.Binding
	return peer.eligible(binding.Worker.Name) && peer.Class != "" && peer.Class == binding.Worker.LaunchedClass &&
		!peer.Node && !peer.Local && !peer.OriginPC && peer.ServiceIdentity == binding.DestinationService &&
		fleetinventory.Pinned(
			binding.Worker,
		) && binding.Worker.Worker && !binding.Worker.Controller && !binding.Worker.OriginPC && r.validOrigin()
}

func (r SpotRecord) validOrigin() bool {
	controller := r.Binding.Controller
	return controller.Controller && !controller.Worker && fleetinventory.Pinned(controller) &&
		fleetinventory.Pinned(
			r.Origin,
		) && r.Origin.OriginPC && !r.Origin.Controller && proto.Equal(r.Origin.Machine, r.Binding.Origin)
}

func (r SpotRecord) local(
	ctx context.Context,
	root string,
	now clock.Clock,
	command func(context.Context, hostexec.CommandCall) ([]byte, error),
	current func() bool,
) (LocalServices, error) {
	if !r.valid() || !current() {
		return LocalServices{}, errSpot
	}
	deployment := r.Deployment
	release := r.Release
	release.Output = filepath.Join(root, "runtime")
	verify := func(call context.Context) (Runtime, error) {
		runtime, err := release.measure(call)
		if err != nil || !current() || !proto.Equal(runtime.Pins.Helper, deployment.Pins.Helper) ||
			!proto.Equal(runtime.Pins.Runner, deployment.Pins.Runner) {
			return Runtime{}, errSpot
		}
		return runtime, nil
	}
	probe := spotProbe(command)
	reader := ServiceReader{
		Root:       root,
		Now:        now.Now,
		Controller: r.Binding.Controller.Name,
		Deployment: func(name string) (Deployment, error) {
			if name != deployment.Expected.Name || !current() {
				return Deployment{}, errSpot
			}
			return deployment, nil
		},
		Authenticate: func() (ServicePeer, bool) { return deployment.Expected, current() },
		ServiceRead:  probe,
		Observe:      probe,
		Runtime: func(call context.Context) (fleet.ExecutionPins, error) {
			_, err := verify(call)
			return deployment.Pins, err
		},
	}
	measured, bindErr := reader.Bind(ctx, deployment.Expected.Name)
	if bindErr != nil {
		return LocalServices{}, bindErr
	}
	host, ok := measured.Peer()
	if !ok || !fleetinventory.SameBinding(host, r.Binding.Worker) {
		return LocalServices{}, errSpot
	}
	local := LocalServices{Root: root, Clock: now, Measure: measured, Probe: measured}
	if r.Claim != nil {
		return r.localSite(local, measured, verify)
	}
	return local, nil
}

func (r SpotRecord) site(
	measured *MeasuredService,
	cache string,
	runtime Runtime,
	observation fleet.Observation,
) (SiteWork, error) {
	claim := r.Claim
	projection := claim.Projection
	if !r.valid() || !proto.Equal(projection.Pins.Runner, runtime.Pins.Runner) {
		return SiteWork{}, errSpot
	}
	ep := measured.endpoint
	candidate := claim.Candidate
	candidate.Inventory.Facts.Machines = []fleet.Observation{observation}
	limits, err := r.destinationLimits(ep.Host)
	if err != nil {
		return SiteWork{}, err
	}
	return SiteWork{
		spot:      &r,
		Origin:    r.Origin,
		Candidate: candidate,
		Local: LocalPolicy{Limits: limits, Devices: ep.Policy.Devices, Tool: ft.ToolConfig{
			Entry:         projection.Pins.ToolEntry,
			LockSHA256:    projection.Pins.LockSha256,
			ClosureSHA256: claim.ClosureSHA256,
			Runner:        runtime.Pins.Runner,
			TrustDomain:   claim.TrustDomain,
			CacheRoot:     cache,
			Provisioner:   runtime.Provisioner,
		}},
		Endpoint: ft.Endpoint{
			Worker:      ep.Host,
			SSHHost:     ep.SSHHost,
			Helper:      runtime.Pins.Helper,
			Observation: observation,
			Reach:       fleet.Reach{Route: r.Binding.Route, Origin: r.Binding.Origin, Destination: ep.Host.Machine},
		},
	}, nil
}

// The agentless owner has no project cache, private inputs or edit mapping.
// Only attempt-local objects on the measured toolchain can be materialized.
func (r SpotRecord) destinationLimits(host fleet.Authority) (Limits, error) {
	profile := r.Claim.Candidate.Profile
	if profile.Toolchain.Cache != fleet.CacheAttempt ||
		len(profile.Inputs.SiteBound)+len(profile.Inputs.Portable) != 0 ||
		len(r.Claim.Candidate.Inputs) != 0 || profile.Locality != fleet.LocalityPortable ||
		!r.Claim.validSelection() ||
		!slices.ContainsFunc(
			r.Deployment.Tools,
			func(pin fleetinventory.ToolPin) bool { return pin.Chain == profile.Toolchain },
		) {
		return Limits{}, errSpot
	}
	limits := Limits{
		Devices: host.DeviceIDs,
		Outputs: profile.Outputs,
	}
	for _, pin := range r.Claim.Projection.Scope.Objects {
		switch pin.Use {
		case ToolMaterial:
			limits.Tools = append(limits.Tools, pin.Path)
		case ft.Code:
			limits.Code = append(limits.Code, pin.Path)
		case ft.Comparison:
			if pin.Kind == blobKind {
				limits.Comparison = append(limits.Comparison, pin.Path)
			} else {
				limits.Metadata = append(limits.Metadata, pin.OID)
			}
		default:
			return Limits{}, errSpot
		}
	}
	if !r.Claim.Projection.Scope.permitted(limits) {
		return Limits{}, errSpot
	}
	return limits, nil
}

// Site.Current supplies the grant from the live, signed journal read. The
// detached seal binds the controller's canonical bytes to that same session.
func (r SpotRecord) verifiedWork(ctx context.Context, grant ft.Grant, site SiteWork) (Work, error) {
	binding := r.Binding
	verifier := ScopeVerifier{
		Installed: func(context.Context) (DeploymentCommitment, error) {
			return r.installation(r.Installed), nil
		},
		Journal: func(_ context.Context, key ft.Key) (ft.Grant, []byte, error) {
			if !r.valid() || key.RequestID != binding.Fence.RequestId || key.AttemptID != binding.Fence.AttemptId ||
				!liveSpotGrant(grant, binding) || ft.BindSpotGrant(&binding, grant) != nil {
				return ft.Grant{}, nil, ErrApprovalStale
			}
			return grant, []byte(binding.Approval), nil
		},
	}
	verified, err := verifier.verify(ctx, r.Claim.Projection, func(signed, data []byte) bool {
		return string(signed) == r.scopeCommitment(data)
	})
	if err != nil {
		return Work{}, err
	}
	projection, err := verified.Projection()
	if err != nil || !projection.Scope.permitted(site.Local.Limits) {
		return Work{}, errSpot
	}
	pins := projection.Pins
	bindingWork := fleet.Binding{
		RequestID: projection.Fence.RequestId,
		Origin:    projection.Origin,
		Policy:    pins.Policy,
		Runner:    pins.Runner,
		Checkout:  fleet.Checkout{Host: r.Origin.Name, Comparison: projection.Comparison},
		Selection: fleet.Selection{Repository: projection.ProjectSHA256, CodeCommit: pins.CodeRevision.Commit},
	}
	return Work{Job: Job{Binding: bindingWork, Scope: projection.Scope, ClosureSHA256: r.Claim.ClosureSHA256},
		Rule:    Rule{Profile: pins.Profile, Argv: projection.Argv, Limits: site.Local.Limits},
		Profile: site.Candidate.Profile, Request: grant.Request}, nil
}

// OwnerCommand is the release entry point. Read and export cannot parse or
// publish installation records. A changed record withdraws the current proof.
func OwnerCommand(
	ctx context.Context,
	root, mode string,
	now clock.Clock,
	command func(context.Context, hostexec.CommandCall) ([]byte, error),
	in io.Reader,
	out io.Writer,
) error {
	return new(SpotOwner).Command(ctx, root, mode, now, command, in, out)
}

// Command serves one restricted owner command. Only bootstrap invokes Recovered.
func (s *SpotOwner) Command(
	ctx context.Context,
	root, mode string,
	now clock.Clock,
	command func(context.Context, hostexec.CommandCall) ([]byte, error),
	in io.Reader,
	out io.Writer,
) error {
	switch mode {
	case "read", "export":
		return SpotSubscription(ctx, root, mode == "export", in, out)
	case spotReady, "bootstrap":
	default:
		return errSpot
	}
	data, err := privateSpotRecord(root)
	var record SpotRecord
	if err != nil || !decodeSpotRecord(data, mode == spotReady, &record) {
		return errSpot
	}
	current := func() bool {
		live, readErr := privateSpotRecord(root)
		return readErr == nil && bytes.Equal(data, live) && ctx.Err() == nil
	}
	local, err := record.local(ctx, root, now, command, current)
	if err != nil {
		return err
	}
	if mode == spotReady {
		status, readyErr := ft.SpotReadiness(
			ctx,
			root,
			ft.DestinationAuthority{Clock: now, Sample: local.Measure.Sample},
			record.Binding.Worker,
			record.Deployment.Pins,
		)
		if readyErr != nil || !current() || ft.WriteSpotReadiness(out, status) != nil {
			return errSpot
		}
		return nil
	}
	proof := ft.SpotProof{
		Revoked: ctx.Done(),
		Current: func() (ft.SpotBinding, bool) { return record.Binding.Snapshot(), current() },
	}
	return s.run(ctx, local, record.Binding, proof, in, out)
}

func decodeSpotRecord(data []byte, ready bool, record *SpotRecord) bool {
	envelope := spotEnvelope{Record: record}
	return json.Unmarshal(data, &envelope) == nil && envelope.Protocol == spotProtocol &&
		envelope.Record == record && record.valid() && ready == (record.Claim == nil)
}

func privateSpotRecord(root string) ([]byte, error) {
	path := filepath.Join(root, "installation")
	for _, entry := range []string{root, path} {
		info, err := os.Lstat(entry)
		if err != nil {
			return nil, errSpot
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int(stat.Uid) != os.Geteuid() || info.Mode().Perm()&0077 != 0 ||
			entry == root && !info.IsDir() || entry == path && !info.Mode().IsRegular() {
			return nil, errSpot
		}
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, errSpot
	}
	return data, nil
}

// Provision copies only the verified release subset and scoped evidence.
// The caller must rederive the record from the authenticated installation
// before every connection. No origin path is used by the receiving command.
func (r SpotRecord) Provision(ctx context.Context, client ft.SpotSSH) (fleet.OwnerStatus, error) {
	var none fleet.OwnerStatus
	if !r.valid() || client.SpotPin == nil {
		return none, errSpot
	}
	release := r.Release
	runtime, err := release.measure(ctx)
	if err != nil || !proto.Equal(runtime.Pins.Helper, r.Deployment.Pins.Helper) ||
		!proto.Equal(runtime.Pins.Runner, r.Deployment.Pins.Runner) {
		return none, errSpot
	}
	var payload bytes.Buffer
	add := func(data []byte) {
		fmt.Fprintf(&payload, "%d %s\n", len(data), sum(data))
		payload.Write(data)
	}
	for _, name := range []string{"bin/orrery-fleet-worker", "libexec/orrery/bwrap", "share/orrery/commit", "share/orrery/fleet-runtime", "libexec/orrery/orrery-fleet-owner-bootstrap"} {
		path := filepath.Join(release.Output, name)
		if !immutableFile(path, !strings.HasPrefix(name, "share/")) {
			return none, errSpot
		}
		data, readErr := os.ReadFile(filepath.Clean(path))
		if readErr != nil {
			return none, errSpot
		}
		if name == "libexec/orrery/orrery-fleet-owner-bootstrap" &&
			!runtimeDigest(filepath.Join(release.Output, "libexec/orrery/orrery-fleet-owner-read"), sum(data), true) {
			return none, errSpot
		}
		add(data)
	}
	r.Release.Output = ""
	data, err := json.Marshal(spotEnvelope{Protocol: spotProtocol, Record: r})
	if err != nil {
		return none, errSpot
	}
	add(data)
	client.Binding = r.Binding.Snapshot()
	status, installErr := client.InstallSpotRelease(ctx, &payload, r.Claim == nil)
	if installErr != nil {
		return none, fmt.Errorf("install measured spot release: %w", installErr)
	}
	return status, nil
}

// SpotApproval is read privately on the authorized origin. Only the selected
// rule and the occurrence scope cross SSH. The controller commits to this
// projection before issuing the public verifier.
type SpotApproval struct {
	Ports     ApprovalPorts
	Policy    PolicyDeployment
	Work      Work
	Local     LocalPolicy
	Candidate fleet.Candidate
}

// Authorize joins independent durable evidence to the full installed policy.
func (r SpotRecord) Authorize(ctx context.Context, approval SpotApproval) (SpotRecord, error) {
	binding, work := r.Binding, approval.Work
	var inputs spotInputs
	evidence, err := approval.observe(ctx, &r.Binding, &inputs)
	if err != nil {
		return SpotRecord{}, err
	}
	evidence.Route = binding.Route
	if !r.matchesOccurrence(evidence, work) {
		return SpotRecord{}, ErrApprovalStale
	}
	projectKey, rule, err := approval.validateWork(r)
	if err != nil {
		return SpotRecord{}, err
	}
	candidate, err := r.selection(approval.Candidate)
	if err != nil {
		return SpotRecord{}, err
	}
	if !approval.supported(rule, evidence) || !r.approvedEvidence(evidence) {
		return SpotRecord{}, ErrApprovalStale
	}
	r.Installed = evidence.Deployment
	r.Claim = &SpotClaim{
		Projection: CommandProjection{
			Protocol:      ScopeProtocol,
			Installation:  r.installation(evidence.Deployment),
			ProjectSHA256: projectKey,
			JobSHA256:     evidence.JobSHA256,
			RequestSHA256: evidence.RequestSHA256,
			Origin:        binding.Origin,
			Pins:          work.Request.Pins,
			Comparison:    work.Binding.Checkout.Comparison,
			Builder:       evidence.Builder,
			Argv:          work.Request.Argv,
			Scope:         evidence.Scope,
			Route:         binding.Route,
			Fence:         binding.Fence,
		},
		Candidate: candidate, ClosureSHA256: work.ClosureSHA256, TrustDomain: approval.Local.Tool.TrustDomain,
	}
	if r.Claim.Projection.Comparison == "" {
		r.Claim.Projection.Comparison = noComparison
	}
	if transferErr := r.selectTransfer(ctx, approval, rule, inputs.job); transferErr != nil {
		return SpotRecord{}, transferErr
	}
	if !r.Claim.matchesIntent(inputs.intent) {
		return SpotRecord{}, ErrApprovalStale
	}
	if _, err = r.destinationLimits(binding.Worker); err != nil {
		return SpotRecord{}, err
	}
	pin := r.commitment()
	if pin == "" || binding.Approval != "" && binding.Approval != pin {
		return SpotRecord{}, ErrApprovalStale
	}
	r.Binding.Approval = pin
	return r, nil
}

type spotInputs struct {
	job    Occurrence
	intent ft.Intent
}

func (approval SpotApproval) observe(
	ctx context.Context,
	binding *ft.SpotBinding,
	inputs *spotInputs,
) (OccurrenceEvidence, error) {
	work := approval.Work
	if approval.Ports.Intent == nil || approval.Ports.Scope == nil || binding.Fence == nil ||
		binding.Worker.Machine == nil {
		return OccurrenceEvidence{}, ErrApprovalAbsent
	}
	intent, err := approval.Ports.Intent(
		ctx,
		ft.Key{RequestID: binding.Fence.RequestId, AttemptID: binding.Fence.AttemptId},
	)
	if err != nil || !approval.active(intent, binding) {
		return OccurrenceEvidence{}, ErrApprovalStale
	}
	inputs.intent = intent
	ports := approval.Ports
	ports.Scoped = true
	ports.Scope = func(call context.Context, request *fv.FleetRequest, occurrence Occurrence) (Scope, error) {
		if !proto.Equal(request, work.Request) || occurrence.Checkout != work.Binding.Checkout ||
			!slices.Equal(occurrence.Edits, work.Binding.Selection.Edits) ||
			!slices.Equal(occurrence.Files, work.Binding.Files) {
			return Scope{}, ErrApprovalStale
		}
		inputs.job = occurrence
		return approval.Ports.Scope(call, request, occurrence)
	}
	return ports.Observe(ctx, binding.Fence.GetRequestId())
}

func (r SpotRecord) approvedEvidence(evidence OccurrenceEvidence) bool {
	deployment, binding := evidence.Deployment, r.Binding
	return evidence.Protocol == ApprovalProtocol &&
		deployment.Commit == r.Release.Commit &&
		deployment.DescriptorSHA256 == r.Release.DescriptorSHA256 &&
		deployment.Generation != "" &&
		lowerHex(deployment.PolicySHA256, digestLength) &&
		evidence.Owner == binding.DestinationService &&
		evidence.Journal == binding.ControlService &&
		evidence.RequestID == binding.Fence.GetRequestId() &&
		evidence.RequestSHA256 == r.RequestSHA256 &&
		lowerHex(evidence.JobSHA256, digestLength) &&
		evidence.Route == binding.Route
}

func (r SpotRecord) installation(id DeploymentID) DeploymentCommitment {
	return DeploymentCommitment{Protocol: DeploymentProtocol, Deployment: id, WorkPolicy: r.Deployment.Pins.Policy,
		Capabilities: r.Deployment.Pins.Capabilities, Destination: r.Binding.Worker.Machine}
}

// Legacy spot jobs support literal portable words only. Never rewrite shell text or
// forward controller environment, assignments or absolute paths.
var spotWord = regexp.MustCompile(`^[a-zA-Z0-9_+.-][a-zA-Z0-9_+./-]*$`)

func literalSpot(rule Rule) bool {
	for _, arg := range rule.Argv {
		if !spotWord.MatchString(arg) || !logicalPath(arg) {
			return false
		}
	}
	out := rule.Limits.Outputs
	return rule.Report == "" && len(out.Paths) == 0 && out.MaxBytes == 0 && out.Return == fleet.DeliveryDeny &&
		out.Dump == fleet.DeliveryDeny
}

func (approval SpotApproval) supported(rule Rule, evidence OccurrenceEvidence) bool {
	local := approval.Local
	return len(local.Limits.Site) == 0 && !local.Limits.ProjectCache && len(local.Limits.Redactions) == 0 &&
		len(rule.Limits.Redactions) == 0 && len(local.Tool.Environment) == 0 &&
		len(approval.Work.Binding.Selection.Edits) == 0 &&
		len(approval.Work.Source.Edits) == 0 && len(approval.Work.Source.Portable) == 0 &&
		evidence.Scope.permitted(local.Limits) && evidence.Scope.permitted(rule.Limits)
}

func (r SpotRecord) commitment() string {
	claim, binding := r.Claim, r.Binding
	projection, candidate := claim.Projection, claim.Candidate
	data, err := projection.Canonical()
	if err != nil || !claim.validSelection() || projection.Installation.Deployment != r.Installed ||
		r.Installed.Commit != r.Release.Commit ||
		r.Installed.DescriptorSHA256 != r.Release.DescriptorSHA256 ||
		projection.RequestSHA256 != r.RequestSHA256 ||
		!proto.Equal(projection.Fence, binding.Fence) ||
		projection.Route != binding.Route ||
		candidate.Route != binding.Route ||
		candidate.RequestID != projection.Fence.RequestId ||
		!proto.Equal(candidate.Destination, binding.Worker.Machine) ||
		!proto.Equal(candidate.Origin, binding.Origin) ||
		projection.Pins.ToolEntry != lockedToolEntry ||
		!lowerHex(claim.ClosureSHA256, digestLength) {
		return ""
	}
	return r.scopeCommitment(data)
}

func (r SpotRecord) scopeCommitment(data []byte) string {
	claim := r.Claim
	if claim.Transfer != nil {
		transcript, err := (TransferOccurrence{Protocol: TransferProtocol, Command: claim.Projection, Facts: *claim.Transfer}).Canonical()
		if err != nil {
			return ""
		}
		data = transcript
	}
	payload, err := encodeScope([]any{
		sum(data),
		r.Installed,
		r.Launch,
		r.Deployment,
		r.Origin,
		claim.Candidate,
		claim.ClosureSHA256,
		claim.TrustDomain,
	})
	if err != nil {
		return ""
	}
	return sum(payload)
}

// Never serialize the unfiltered controller inventory. Preserve competing
// charges for this worker by refusing a selection with unresolved conflicts.
func (r SpotRecord) selection(candidate fleet.Candidate) (fleet.Candidate, error) {
	inv, binding := candidate.Inventory, r.Binding
	if inv.StoreUnavailable || !withinOutputs(candidate.Profile.Outputs, inv.OutputCap) ||
		!proto.Equal(inv.Policy, r.Deployment.Pins.Policy) {
		return fleet.Candidate{}, ErrApprovalStale
	}
	for _, record := range inv.Facts.Leases {
		l := record.GetLease()
		if l == nil ||
			!l.Released && l.Machine.GetMachineId() == binding.Worker.Machine.MachineId &&
				record.RecordId != binding.Fence.LeaseId {
			return fleet.Candidate{}, ErrApprovalStale
		}
	}
	classes, providers := r.reach(inv)
	if len(classes) == 0 {
		return fleet.Candidate{}, ErrApprovalStale
	}
	hosts := []fleet.Authority{r.Origin, binding.Worker}
	if classes[0].Launcher != r.Origin.Name {
		hosts = append(hosts, fleet.Authority{Name: classes[0].Launcher})
	}
	reach := fleet.Reach{Origin: binding.Origin, Destination: binding.Worker.Machine, Route: binding.Route}
	if !slices.ContainsFunc(inv.Routes, func(v fleet.Reach) bool {
		return v.Route == reach.Route && proto.Equal(v.Origin, binding.Origin) &&
			proto.Equal(v.Destination, binding.Worker.Machine)
	}) {
		return fleet.Candidate{}, ErrApprovalStale
	}
	candidate.RouteID = ""
	candidate.Inventory = fleet.Inventory{
		Hosts:     hosts,
		Policy:    inv.Policy,
		Known:     spotCatalog(candidate.Profile),
		OutputCap: candidate.Profile.Outputs,
		Classes:   classes,
		Routes:    []fleet.Reach{reach},
		Facts:     fleet.Facts{Origin: inv.Facts.Origin, Providers: providers},
	}
	return candidate, nil
}

func spotCatalog(profile fleet.Profile) fleet.Catalog {
	capabilities := profile.Capabilities
	known := fleet.Catalog{
		Platforms: []string{capabilities.Platform},
		Tools:     capabilities.Tools,
		Entries:   []string{profile.Toolchain.Entry},
	}
	if capabilities.GPU != "" {
		known.GPUs = []string{capabilities.GPU}
	}
	if capabilities.ICD != "" {
		known.ICDs = []string{capabilities.ICD}
	}
	if capabilities.Fork != "" {
		known.Forks = []string{capabilities.Fork}
	}
	return known
}

// NewSpotJournal runs only in the controller. Derive the public binding
// from its own installed evidence before opening any delegated read.
func NewSpotJournal(ctx context.Context, record SpotRecord, approval SpotApproval) (*ft.SpotSigner, error) {
	approved, err := record.Authorize(ctx, approval)
	if err != nil {
		return nil, err
	}
	signer, signErr := ft.NewSpotSigner(approved.Binding)
	if signErr != nil {
		return nil, fmt.Errorf("create controller journal session: %w", signErr)
	}
	return signer, nil
}

func forwardSpotExport(conn io.ReadWriter, in io.Reader, out io.Writer) error {
	var err error

	if _, err = io.WriteString(conn, "EXP1"); err != nil {
		return errSpot
	}
	// The export client waits for a reply before sending a possible archive.
	// Forward exactly the session and, only on a cache miss, the tar stream.
	if _, err = io.CopyN(conn, in, digestLength); err != nil {
		return errSpot
	}
	var reply exportReply
	decoder := json.NewDecoder(conn)
	if decoder.Decode(&reply) != nil || json.NewEncoder(out).Encode(reply) != nil {
		return errSpot
	}
	if reply.Need {
		archive := tar.NewReader(io.TeeReader(in, conn))
		for {
			_, err = archive.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return errSpot
			}
		}
		if decoder.Decode(&reply) != nil || reply.Need || json.NewEncoder(out).Encode(reply) != nil {
			return errSpot
		}
	}
	return nil
}

func (approval SpotApproval) active(intent ft.Intent, binding *ft.SpotBinding) bool {
	work := approval.Work
	manifest := intent.Plan.Manifest
	if manifest == nil || manifest.Pins == nil || intent.CancelRequested ||
		!slices.Equal(intent.Binding.Files, work.Binding.Files) ||
		!proto.Equal(manifest.Gate, work.Source.Gate) ||
		!proto.Equal(manifest.Pins, work.Request.GetPins()) ||
		!proto.Equal(manifest.Origin, binding.Origin) ||
		!slices.Equal(manifest.Argv, work.Request.GetArgv()) ||
		manifest.GetTool().GetClosureSha256() != work.ClosureSHA256 ||
		!proto.Equal(intent.Plan.Fence, binding.Fence) ||
		!liveSpotGrant(intent.Grant, *binding) ||
		intent.Route != binding.Route ||
		!proto.Equal(intent.Grant.Request, work.Request) ||
		!slices.Equal(intent.Grant.Lease.GetLease().GetDeviceIds(), approval.Candidate.DeviceIDs) {
		return false
	}
	return ft.BindSpotGrant(binding, intent.Grant) == nil
}

func liveSpotGrant(grant ft.Grant, b ft.SpotBinding) bool {
	lease, fence := grant.Lease.GetLease(), b.Fence
	ruling := grant.Ruling.GetRuling()
	if ruling.GetDecision() != fv.FleetDecision_FLEET_DECISION_GRANT || ruling.BoardId != fence.BoardId ||
		ruling.BoardGeneration != fence.GetBoardGeneration() {
		return false
	}
	return ft.MatchesGrant(fence, grant) && lease != nil && !lease.Released &&
		lease.RulingId == fence.RulingId && lease.GrantId == fence.GrantId &&
		lease.HolderId == fence.HolderId && proto.Equal(lease.Machine, fence.Machine)
}

func (approval SpotApproval) validateWork(record SpotRecord) (string, Rule, error) {
	work, binding := approval.Work, record.Binding
	project, err := approval.Policy.Project(record.Origin, work.Binding.Selection.Repository)
	if err != nil {
		return "", Rule{}, err
	}
	rule, err := project.Select(work.Binding.Argv)
	if err != nil || !approval.Policy.bound(record.Origin, work.Binding, project, rule) {
		return "", Rule{}, ErrApprovalStale
	}
	verified, err := approval.Policy.resolveProfile(work.Job, project, rule, work.Resolution, work.Request)
	if err != nil || work.Resolution.Manifest == nil ||
		!reflect.DeepEqual(verified.Profile, approval.Candidate.Profile) ||
		!slices.Contains(verified.Profile.Routes, binding.Route) {
		return "", Rule{}, ErrApprovalStale
	}
	policy, err := verified.Policy(binding.Worker, approval.Local)
	if err != nil {
		return "", Rule{}, err
	}
	return policy.Tool.Project, rule, nil
}

func (r SpotRecord) reach(inv fleet.Inventory) ([]fleet.Class, []fleet.Provider) {
	binding := r.Binding
	var classes []fleet.Class
	for _, class := range inv.Classes {
		if class.Name == binding.Route.Class && slices.Contains(class.Reach, r.Origin.Name) {
			class.Reach = []string{r.Origin.Name}
			class.Hosts = nil
			classes = append(classes, class)
		}
	}
	var providers []fleet.Provider
	for _, provider := range inv.Facts.Providers {
		if provider.Class == binding.Route.Class {
			providers = append(providers, provider)
		}
	}
	if len(classes) != 1 || len(providers) != 1 || len(providers[0].Instances) != 1 || classes[0].Launcher == "" ||
		providers[0].Launcher != classes[0].Launcher ||
		!proto.Equal(providers[0].Instances[0].Machine, binding.Worker.Machine) ||
		!slices.ContainsFunc(
			inv.Hosts,
			func(h fleet.Authority) bool { return h.Name == classes[0].Launcher && h.LaunchedClass == "" },
		) {
		return nil, nil
	}
	return classes, providers
}

func spotProbe(
	command func(context.Context, hostexec.CommandCall) ([]byte, error),
) func(context.Context, hostexec.CommandCall) ([]byte, error) {
	return func(call context.Context, cmd hostexec.CommandCall) ([]byte, error) {
		for _, mode := range []string{"installation", "inventory", "devices", "counters"} {
			want, ok := fleetinventory.FixedProbe(mode)
			if ok && cmd.Dir == want.Dir && slices.Equal(cmd.Argv, want.Argv) {
				return command(call, want)
			}
		}
		return nil, errSpot
	}
}

func (r SpotRecord) matchesOccurrence(evidence OccurrenceEvidence, work Work) bool {
	binding := r.Binding
	digest, err := RequestSHA256(work.Request)
	if err != nil ||
		digest != evidence.RequestSHA256 ||
		digest != r.RequestSHA256 ||
		!reflect.DeepEqual(work.Scope, evidence.Scope) ||
		!proto.Equal(
			work.Request.Origin,
			binding.Origin,
		) ||
		!proto.Equal(work.Request.Pins.GetPolicy(), r.Deployment.Pins.Policy) ||
		!proto.Equal(work.Request.Pins.GetCapabilities(), r.Deployment.Pins.Capabilities) {
		return false
	}
	return true
}

func (r SpotRecord) localSite(
	local LocalServices,
	measured *MeasuredService,
	verify func(context.Context) (Runtime, error),
) (LocalServices, error) {
	cache := filepath.Join(local.Root, "exports")
	if mkdirErr := os.MkdirAll(cache, 0700); mkdirErr != nil {
		return LocalServices{}, fmt.Errorf("create private export cache: %w", mkdirErr)
	}
	site := Site{Read: func(call context.Context, id string, route fleet.Route) (SiteWork, error) {
		runtime, err := verify(call)
		if err != nil || id != r.Binding.Fence.RequestId || route != r.Binding.Route {
			return SiteWork{}, errSpot
		}
		sample, err := measured.Sample(call)
		if err != nil {
			return SiteWork{}, err
		}
		return r.site(measured, cache, runtime, sample.Observation)
	}}
	local.Site = spotSite{site, r.Claim}
	return local, nil
}

// The controller and the authenticated origin each reopen the accepted
// release. Only the selected facts enter the signed owner installation.
func (r SpotRecord) selectTransfer(ctx context.Context, approval SpotApproval, rule Rule, job Occurrence) error {
	claim := r.Claim
	cmd := claim.Projection
	if len(job.Limits.Redactions) != 0 || len(job.Source.Edits)+len(job.Source.Portable) != 0 ||
		!proto.Equal(job.Source.Gate, approval.Work.Source.Gate) || rule.Report != job.Source.Gate.GetReport() {
		return ErrApprovalStale
	}
	tools, err := r.spotTools(ctx, approval.Ports.Startup, rule)
	if err != nil {
		return fmt.Errorf("spot release transfer permission unavailable: %w", err)
	}
	if literalSpot(rule) && len(tools.Transfer) == 0 {
		return nil
	}
	if !cmd.Scope.permitted(job.Limits) || job.Limits.ProjectCache || len(job.Limits.Site) != 0 {
		return fmt.Errorf("spot job disclosure permission unavailable: %w", ErrApprovalAbsent)
	}
	install := TransferInstallation{Tools: tools, Catalog: approval.Policy.Catalog}
	facts, err := install.Select(
		cmd,
		TransferJob{Profile: claim.Candidate.Profile, Report: rule.Report, Occurrence: job},
	)
	if err != nil {
		return fmt.Errorf("spot release selection unavailable: %w", err)
	}
	if facts.Redaction != RedactionNone {
		return fmt.Errorf("spot owner has no private redaction patterns: %w", ErrApprovalAbsent)
	}
	claim.Transfer = &facts
	return nil
}

// A single-line runtime descriptor predates the disclosure record. Only
// that format or an authenticated tool-only release permits the legacy path.
func (r SpotRecord) spotTools(ctx context.Context, startup StartupSources, rule Rule) (ToolManifest, error) {
	reader := RuntimeReader{
		Release:    startup.Release,
		Deployment: func(context.Context) (string, error) { return r.Release.Output, nil },
	}
	runtime, err := reader.Verify(ctx, r.Release.Commit)
	if err != nil || !proto.Equal(runtime.Pins.Helper, r.Deployment.Pins.Helper) ||
		!proto.Equal(runtime.Pins.Runner, r.Deployment.Pins.Runner) {
		return ToolManifest{}, errRuntime
	}
	if literalSpot(rule) {
		data, readErr := os.ReadFile(filepath.Join(r.Release.Output, "share/orrery/fleet-runtime"))
		if readErr != nil || sum(data) != r.Release.DescriptorSHA256 {
			return ToolManifest{}, errRuntime
		}
		if bytes.Count(data, []byte("\n")) == 1 {
			return ToolManifest{}, nil
		}
	}
	return reader.ReleasedTools(ctx, r.Release.Commit, r.Claim.Projection.Pins)
}

// Recheck the signed selection against the measured toolchain and the
// owner's narrower capabilities. A report is the sole non-dump return.
func (c *SpotClaim) validSelection() bool {
	profile, cmd := c.Candidate.Profile, c.Projection
	if !slices.Equal(profile.Argv, cmd.Argv) || !sameSpotOutputs(profile.Outputs, cmd.Scope.Outputs) {
		return false
	}
	if c.Transfer == nil {
		return len(c.Candidate.Outputs) == 0 &&
			literalSpot(Rule{Argv: profile.Argv, Limits: Limits{Outputs: profile.Outputs}})
	}
	facts := c.Transfer
	digest, err := component("transfer-profile-v1", profile)
	if err != nil || digest.Sha256 != facts.ProfileSHA256 ||
		!reflect.DeepEqual(facts.Capabilities, profile.Capabilities) ||
		facts.Redaction != RedactionNone ||
		!facts.valid(profile.Outputs) ||
		!slices.Contains(profile.Routes, cmd.Route) ||
		profile.Toolchain.Lock != cmd.Pins.GetLockPath() ||
		profile.Toolchain.LockSHA256 != cmd.Pins.GetLockSha256() ||
		profile.Toolchain.Entry != cmd.Pins.GetToolEntry() ||
		!c.validRoles() {
		return false
	}
	return slices.ContainsFunc(cmd.Scope.Objects, func(pin ObjectPin) bool { return pin.Use == ToolMaterial })
}

func sameSpotOutputs(a, b fleet.Outputs) bool {
	return slices.Equal(a.Paths, b.Paths) && a.MaxBytes == b.MaxBytes && a.Return == b.Return && a.Dump == b.Dump
}

func (c *SpotClaim) validRoles() bool {
	out := c.Candidate.Profile.Outputs
	if len(out.Paths) == 0 {
		return len(c.Candidate.Outputs) == 0 && out.Return == fleet.DeliveryDeny && out.Dump == fleet.DeliveryDeny
	}
	if out.Return != fleet.DeliveryReturn || out.MaxBytes <= 0 {
		return false
	}
	seen := make(map[string]bool)
	for _, item := range c.Candidate.Outputs {
		if seen[item.Path] || !c.validArtifact(item) {
			return false
		}
		seen[item.Path] = true
	}
	for _, name := range out.Paths {
		if name != c.Transfer.Report && (!seen[name] || out.Dump != fleet.DeliveryReturn) {
			return false
		}
	}
	return true
}

func (c *SpotClaim) validArtifact(item fleet.Artifact) bool {
	out := c.Candidate.Profile.Outputs
	return slices.Contains(out.Paths, item.Path) && item.Regular && item.Delivery == fleet.DeliveryReturn &&
		item.Dump == (item.Path != c.Transfer.Report) && item.Bytes >= 0 && item.Bytes <= out.MaxBytes
}

const (
	commitKind = "commit"
	treeKind   = "tree"
)

// Join the immutable manifest to the per-use object pins before SSH.
// Git metadata is deduplicated on the wire, never in the approval.
func spotObjects(manifest *wire.Manifest, scope Scope, base string) bool {
	if base == noComparison {
		if manifest.Comparison != nil {
			return false
		}
		base = ""
	} else if len(manifest.Comparison.GetObjects()) == 0 {
		return false
	}
	if manifest.Comparison.GetBase().GetCommit() != base || manifest.Comparison.GetMergeBaseCommit() != base {
		return false
	}
	pins := make(map[ObjectPin]bool)
	lock := false
	for _, file := range manifest.Code {
		name := path.Join(manifest.Tree, file.GetPath())
		if name == manifest.Pins.LockPath {
			lock = file.GetContent().GetSha256() == manifest.Pins.LockSha256
		}
		pins[ObjectPin{ft.Code, manifest.Pins.CodeRevision.GetCommit(), name, file.GetGitOid(), blobKind, file.GetContent().GetSha256(), file.GetMode()}] = false
	}
	for _, file := range manifest.Comparison.GetBaseFiles() {
		use := ft.Comparison
		if base == manifest.Pins.CodeRevision.GetCommit() {
			use = ft.Code
		}
		pins[ObjectPin{use, base, path.Join(manifest.Tree, file.GetPath()), file.GetGitOid(), blobKind, file.GetContent().GetSha256(), file.GetMode()}] = false
	}
	for _, obj := range manifest.Comparison.GetObjects() {
		kind := map[wire.GitKind]string{
			wire.GitKind_GIT_KIND_COMMIT:      commitKind,
			wire.GitKind_GIT_KIND_TREE:        treeKind,
			wire.GitKind_GIT_KIND_UNSPECIFIED: "",
			wire.GitKind_GIT_KIND_BLOB:        "",
		}[obj.GetKind()]
		if kind == "" {
			return false
		}
		pins[ObjectPin{Use: ft.Comparison, OID: obj.GetOid(), Kind: kind, SHA256: obj.GetContent().GetSha256()}] = false
	}
	return lock && coveredSpotObjects(pins, scope.Objects)
}

func coveredSpotObjects(pins map[ObjectPin]bool, objects []ObjectPin) bool {
	for _, pin := range objects {
		if pin.Use == ToolMaterial {
			continue
		}
		if pin.Use == ft.Comparison && pin.Kind != blobKind {
			if pin.Kind == commitKind && pin.Commit != pin.OID {
				return false
			}
			pin.Commit, pin.Path = "", ""
		}
		if _, ok := pins[pin]; !ok {
			return false
		}
		pins[pin] = true
	}
	for _, approved := range pins {
		if !approved {
			return false
		}
	}
	return true
}

// spotSite joins each authenticated journal read (including inspection,
// collection and reconnect) to the selection installed at bootstrap.
type spotSite struct {
	Site
	claim *SpotClaim
}

func (s spotSite) checkedEvidence(read ft.EvidenceSource) ft.EvidenceSource {
	return func(ctx context.Context, key ft.Key) (ft.OwnerEvidence, error) {
		evidence, err := read(ctx, key)
		if err != nil || !s.claim.matchesIntent(evidence.Intent) {
			return ft.OwnerEvidence{}, ErrApprovalStale
		}
		return evidence, nil
	}
}

func (c *SpotClaim) matchesIntent(in ft.Intent) bool {
	manifest, cmd := in.Plan.Manifest, c.Projection
	digest, err := ft.ManifestSHA256(manifest)
	if err != nil || manifest == nil || !proto.Equal(cmd.Fence, in.Plan.Fence) ||
		digest != cmd.Fence.GetManifestSha256() ||
		!proto.Equal(manifest.Pins, cmd.Pins) ||
		!slices.Equal(manifest.Argv, cmd.Argv) ||
		manifest.Tree != c.Candidate.Profile.Tree ||
		manifest.GetTool().GetCache() != wire.Cache_CACHE_ATTEMPT ||
		manifest.OriginOnly ||
		len(manifest.Edits)+len(manifest.SiteInputIds)+len(manifest.PortableInputs) != 0 ||
		len(manifest.Gate.GetReleaseCheck()) != 0 ||
		!ft.SpotOutputs(in.Plan, in.Binding, c.Candidate) {
		return false
	}
	if c.Transfer == nil {
		return manifest.Gate.GetReport() == ""
	}
	return manifest.Gate.GetReport() == c.Transfer.Report && spotObjects(manifest, cmd.Scope, cmd.Comparison)
}
