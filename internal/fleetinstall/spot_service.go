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
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

const spotReady = "ready"

// SpotOwner is a private service lifetime. Subscriptions share the existing
// owner socket. Only a bootstrap can establish the journal verifier.
type SpotOwner struct {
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
	if !binding.Valid() || live.Current == nil || live.Revoked == nil {
		return errSpot
	}
	owner := &SpotOwner{
		binding: binding.Snapshot(),
		live:    live,
		reads:   make(chan *subscription),
		ready:   make(chan struct{}),
	}
	session := ft.SpotDestination{Binding: owner.binding, Live: live, Accept: owner.accept, Handoff: owner.handoff}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	session.Released = cancel
	var err error
	owner.destination, err = BootstrapSpot(child, local, session, in, out)
	if err != nil {
		return err
	}
	close(owner.ready)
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
const spotProtocol = "orrery-spot-install/1"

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
	Claim         *SpotClaim      `json:"claim"`
}

// SpotClaim contains occurrence evidence. All paths used by the owner and
// device mappings come from the destination.
type SpotClaim struct {
	Evidence   OccurrenceEvidence `json:"evidence"`
	Project    Project            `json:"project"`
	Catalog    fleet.Catalog      `json:"catalog"`
	Job        Job                `json:"job"`
	Resolution fleet.Resolution   `json:"resolution"`
	Candidate  fleet.Candidate    `json:"candidate"`
	Limits     Limits             `json:"limits"`
	Tool       ft.ToolConfig      `json:"tool"`
	Reach      fleet.Reach        `json:"reach"`
}

func (r SpotRecord) valid() bool {
	binding := r.Binding
	if !r.validLaunch() || !r.validPeer() || !lowerHex(r.RequestSHA256, digestLength) {
		return false
	}
	if r.Claim == nil {
		return binding.Fence == nil && len(binding.Verifier) == 0 && binding.Approval == ""
	}
	return binding.Valid() && binding.Approval != "" && r.commitment() == binding.Approval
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
	deployment := PolicyDeployment{Projects: []Project{claim.Project}, Catalog: claim.Catalog}
	job := claim.Job
	request, _, err := claim.Resolution.BindApprovedProfile(job.Binding)
	if err != nil {
		return SiteWork{}, errSpot
	}
	digest, err := RequestSHA256(request)
	if err != nil || digest != r.RequestSHA256 || !proto.Equal(request.Origin, r.Binding.Origin) ||
		!proto.Equal(
			job.Binding.Runner,
			runtime.Pins.Runner,
		) || !proto.Equal(job.Binding.Policy, r.Deployment.Pins.Policy) ||
		!proto.Equal(
			job.Binding.Capabilities,
			r.Deployment.Pins.Capabilities,
		) || job.ClosureSHA256 != claim.Tool.ClosureSHA256 ||
		len(
			job.Source.Edits,
		) != 0 || len(job.Source.Portable) != 0 || len(claim.Limits.Site) != 0 || len(claim.Tool.Environment) != 0 {
		return SiteWork{}, errSpot
	}
	tool := ft.ToolConfig{
		Entry:         claim.Tool.Entry,
		LockSHA256:    claim.Tool.LockSHA256,
		ClosureSHA256: job.ClosureSHA256,
		Runner:        runtime.Pins.Runner,
		TrustDomain:   claim.Tool.TrustDomain,
		CacheRoot:     cache,
		Provisioner:   runtime.Provisioner,
	}
	ep := measured.endpoint
	candidate := claim.Candidate
	candidate.Inventory.Facts.Machines = []fleet.Observation{observation}
	return SiteWork{
		scopedPolicy: r.Deployment.Pins.Policy,
		Deployment:   deployment,
		Origin:       r.Origin,
		Job:          job,
		Resolution:   claim.Resolution,
		Candidate:    candidate,
		Local:        LocalPolicy{Limits: claim.Limits, Devices: ep.Policy.Devices, Tool: tool},
		Endpoint: ft.Endpoint{
			Worker:      ep.Host,
			SSHHost:     ep.SSHHost,
			Helper:      runtime.Pins.Helper,
			Observation: observation,
			Reach:       claim.Reach,
		},
	}, nil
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
	return RunSpotOwner(ctx, local, record.Binding, proof, in, out)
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
	if approval.Ports.Intent == nil || binding.Fence == nil || binding.Worker.Machine == nil {
		return SpotRecord{}, ErrApprovalAbsent
	}
	if !approval.active(ctx, binding) {
		return SpotRecord{}, ErrApprovalStale
	}
	evidence, err := approval.Ports.Observe(ctx, binding.Fence.GetRequestId())
	if err != nil {
		return SpotRecord{}, err
	}
	evidence.Route = binding.Route
	if !r.matchesOccurrence(evidence, work) {
		return SpotRecord{}, ErrApprovalStale
	}
	project, rule, err := approval.validateWork(r)
	if err != nil {
		return SpotRecord{}, err
	}
	candidate, err := r.selection(approval.Candidate)
	if err != nil {
		return SpotRecord{}, err
	}
	project.Rules = []Rule{rule}
	tool := approval.Local.Tool
	job := Job{Binding: work.Binding, Scope: evidence.Scope, ClosureSHA256: work.ClosureSHA256}
	checkout := work.Binding.Checkout
	job.Binding.Checkout = fleet.Checkout{
		Host:       checkout.Host,
		BootID:     checkout.BootID,
		Mapping:    checkout.Mapping,
		Comparison: checkout.Comparison,
	}
	resolution := work.Resolution
	resolution.Manifest = &fleet.Declaration{
		Version:  work.Resolution.Manifest.Version,
		Profiles: map[string]fleet.Profile{rule.Profile: work.Resolution.Manifest.Profiles[rule.Profile]},
	}
	lock := work.Request.Pins.LockPath
	resolution.LockSHA256 = map[string]string{lock: work.Resolution.LockSHA256[lock]}
	r.Claim = &SpotClaim{
		Evidence:   evidence,
		Project:    project,
		Catalog:    approval.Policy.Catalog,
		Job:        job,
		Resolution: resolution,
		Candidate:  candidate,
		Limits:     approval.Local.Limits,
		Tool: ft.ToolConfig{
			Entry:         tool.Entry,
			LockSHA256:    tool.LockSHA256,
			ClosureSHA256: work.ClosureSHA256,
			TrustDomain:   tool.TrustDomain,
		},
		Reach: fleet.Reach{Route: binding.Route, Origin: binding.Origin, Destination: binding.Worker.Machine},
	}
	pin := r.commitment()
	if pin == "" || binding.Approval != "" && binding.Approval != pin {
		return SpotRecord{}, ErrApprovalStale
	}
	r.Binding.Approval = pin
	return r, nil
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

func (claim *SpotClaim) restricted(binding ft.SpotBinding) bool {
	evidence := claim.Evidence
	return evidence.RequestID == claim.Job.Binding.RequestID &&
		evidence.Scope.portable() &&
		reflect.DeepEqual(evidence.Scope, claim.Job.Scope) &&
		claim.Candidate.Route == binding.Route &&
		claim.Candidate.RequestID == evidence.RequestID &&
		proto.Equal(claim.Candidate.Destination, binding.Worker.Machine) &&
		proto.Equal(claim.Candidate.Origin, binding.Origin) &&
		claim.permittedTools()
}

func (claim *SpotClaim) permittedTools() bool {
	return claim.Tool.Entry == lockedToolEntry &&
		lowerHex(claim.Job.ClosureSHA256, digestLength) &&
		len(claim.Limits.Site) == 0 &&
		!claim.Limits.ProjectCache && len(claim.Limits.Redactions) == 0 && len(claim.Project.Rules) == 1 &&
		len(claim.Project.Rules[0].Limits.Redactions) == 0
}

func (r SpotRecord) commitment() string {
	claim, binding := r.Claim, r.Binding
	evidence := claim.Evidence
	if !r.approvedEvidence(evidence) || !claim.restricted(binding) {
		return ""
	}
	digest, err := evidence.Digest(binding.Fence)
	if err != nil {
		return ""
	}
	data, err := json.Marshal([]any{digest, r.Launch, r.Deployment, r.Origin, claim})
	if err != nil {
		return ""
	}
	return sum(data)
}

// Never serialize the unfiltered controller inventory. Preserve competing
// charges for this worker by refusing a selection with unresolved conflicts.
func (r SpotRecord) selection(candidate fleet.Candidate) (fleet.Candidate, error) {
	inv, binding := candidate.Inventory, r.Binding
	if inv.StoreUnavailable || !proto.Equal(inv.Policy, r.Deployment.Pins.Policy) {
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
	candidate.Inventory = fleet.Inventory{
		Hosts:     hosts,
		Policy:    inv.Policy,
		Known:     inv.Known,
		OutputCap: inv.OutputCap,
		Classes:   classes,
		Routes:    []fleet.Reach{reach},
		Facts:     fleet.Facts{Origin: inv.Facts.Origin, Providers: providers},
	}
	return candidate, nil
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

func (approval SpotApproval) active(ctx context.Context, binding ft.SpotBinding) bool {
	work := approval.Work
	intent, err := approval.Ports.Intent(
		ctx,
		ft.Key{RequestID: binding.Fence.RequestId, AttemptID: binding.Fence.AttemptId},
	)
	if err != nil || !proto.Equal(intent.Plan.Fence, binding.Fence) || !ft.MatchesGrant(binding.Fence, intent.Grant) ||
		intent.Route != binding.Route ||
		!proto.Equal(intent.Grant.Request, work.Request) ||
		!slices.Equal(intent.Grant.Lease.GetLease().GetDeviceIds(), approval.Candidate.DeviceIDs) {
		return false
	}
	return true
}

func (approval SpotApproval) validateWork(record SpotRecord) (Project, Rule, error) {
	work, binding := approval.Work, record.Binding
	project, err := approval.Policy.Project(record.Origin, work.Binding.Selection.Repository)
	if err != nil {
		return Project{}, Rule{}, err
	}
	rule, err := project.Select(work.Binding.Argv)
	if err != nil || !approval.Policy.bound(record.Origin, work.Binding, project, rule) {
		return Project{}, Rule{}, ErrApprovalStale
	}
	verified, err := approval.Policy.resolveProfile(work.Job, project, rule, work.Resolution, work.Request)
	if err != nil || work.Resolution.Manifest == nil ||
		!reflect.DeepEqual(verified.Profile, approval.Candidate.Profile) ||
		!slices.Contains(verified.Profile.Routes, binding.Route) {
		return Project{}, Rule{}, ErrApprovalStale
	}
	if _, err = verified.Policy(binding.Worker, approval.Local); err != nil {
		return Project{}, Rule{}, err
	}
	return project, rule, nil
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
	local.Site = Site{Read: func(call context.Context, id string, route fleet.Route) (SiteWork, error) {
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
	return local, nil
}
