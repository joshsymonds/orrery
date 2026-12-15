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
func RunSpotOwner(ctx context.Context, local LocalServices, b ft.SpotBinding, live ft.SpotProof, in io.Reader, out io.Writer) error {
	if !b.Valid() || live.Current == nil || live.Revoked == nil {
		return errSpot
	}
	s := &SpotOwner{binding: b.Snapshot(), live: live, reads: make(chan *subscription), ready: make(chan struct{})}
	session := ft.SpotDestination{Binding: s.binding, Live: live, Accept: s.accept, Handoff: s.handoff}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	var err error
	s.destination, err = BootstrapSpot(child, local, session, in, out)
	if err != nil {
		return err
	}
	close(s.ready)
	select {
	case <-ctx.Done():
		return nil
	case <-live.Revoked:
		return errSpot
	}
}

// SpotSubscription connects the two literal private commands to the recovered
// owner. A read never forwards an operation selector from stdin.
func SpotSubscription(ctx context.Context, root string, export bool, in io.Reader, out io.Writer) (result error) {
	path := filepath.Join(root, "owner", "session")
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
		if _, err = io.WriteString(conn, "EXP1"); err != nil {
			return errSpot
		}
		// The export client waits for a reply before sending a possible archive.
		// Forward exactly the session and, only on a cache miss, the tar stream.
		if _, err = io.CopyN(conn, in, 64); err != nil {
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
	if _, err = io.WriteString(conn, "RDS1"); err != nil {
		return errSpot
	}
	var request, reply json.RawMessage
	if json.NewDecoder(io.LimitReader(conn, ft.MaxFrameBytes)).Decode(&request) != nil || json.NewEncoder(out).Encode(request) != nil ||
		json.NewDecoder(in).Decode(&reply) != nil || json.NewEncoder(conn).Encode(reply) != nil {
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

// SpotRecord is published by the authenticated origin before invoking the
// bootstrap. The journal and export commands have no installation input.
type SpotRecord struct {
	Launch        LaunchPin
	RequestSHA256 string
	Release       RuntimeRelease
	Deployment    Deployment
	Binding       ft.SpotBinding
	Origin        fleet.Authority
	Claim         *SpotClaim
}

// SpotClaim contains occurrence evidence. All paths used by the owner and
// device mappings come from the destination.
type SpotClaim struct {
	Project    Project
	Catalog    fleet.Catalog
	Job        Job
	Resolution fleet.Resolution
	Candidate  fleet.Candidate
	Limits     Limits
	Tool       ft.ToolConfig
	Reach      fleet.Reach
}

func (r SpotRecord) valid() bool {
	b := r.Binding
	pin := r.Launch
	peer := r.Deployment.Expected
	if !operationID.MatchString(pin.Operation) || pin.Instance == "" || pin.Region == "" || !launcherName.MatchString(pin.Name) || pin.Key == "" ||
		pin.Key != b.HostKey || pin.Name != b.Worker.Name || peer.Incarnation != pin.Region+"/"+pin.Instance ||
		b.Worker.Machine.GetIncarnation() != peer.Incarnation || peer.SSHHost != b.Host || peer.Name != pin.Name ||
		peer.Class == "" || peer.Class != b.Worker.LaunchedClass || peer.Node || peer.Local || peer.OriginPC || peer.Controller ||
		!peer.Worker || !b.Controller.Controller || b.Controller.Worker || !fleetinventory.Pinned(b.Controller) ||
		!fleetinventory.Pinned(r.Origin) || !r.Origin.OriginPC || r.Origin.Controller || !proto.Equal(r.Origin.Machine, b.Origin) ||
		!lowerHex(r.RequestSHA256, 64) || !fleetinventory.Pinned(b.Worker) || !b.Worker.Worker || b.Worker.Controller || b.Worker.OriginPC ||
		peer.ServiceIdentity != b.DestinationService || !peer.ServiceIdentity.Valid() {
		return false
	}
	if r.Claim == nil {
		return b.Fence == nil && len(b.Verifier) == 0
	}
	return b.Valid() && r.Claim.Job.Binding.RequestID == b.Fence.RequestId && r.Claim.Candidate.Route == b.Route
}

func (r SpotRecord) local(ctx context.Context, root string, now clock.Clock, command func(context.Context, hostexec.CommandCall) ([]byte, error), current func() bool) (LocalServices, error) {
	if !r.valid() || !current() {
		return LocalServices{}, errSpot
	}
	d := r.Deployment
	release := r.Release
	release.Output = filepath.Join(root, "runtime")
	verify := func(call context.Context) (Runtime, error) {
		runtime, err := release.measure(call)
		if err != nil || !current() || !proto.Equal(runtime.Pins.Helper, d.Pins.Helper) || !proto.Equal(runtime.Pins.Runner, d.Pins.Runner) {
			return Runtime{}, errSpot
		}
		return runtime, nil
	}
	probe := func(call context.Context, cmd hostexec.CommandCall) ([]byte, error) {
		for _, mode := range []string{"installation", "inventory", "devices", "counters"} {
			want, ok := fleetinventory.FixedProbe(mode)
			if ok && cmd.Dir == want.Dir && slices.Equal(cmd.Argv, want.Argv) {
				return command(call, want)
			}
		}
		return nil, errSpot
	}
	reader := ServiceReader{Root: root, Now: now.Now, Controller: r.Binding.Controller.Name,
		Deployment: func(name string) (Deployment, error) {
			if name != d.Expected.Name || !current() {
				return Deployment{}, errSpot
			}
			return d, nil
		},
		Authenticate: func() (ServicePeer, bool) { return d.Expected, current() }, ServiceRead: probe, Observe: probe,
		Runtime: func(call context.Context) (fleet.ExecutionPins, error) { _, err := verify(call); return d.Pins, err }}
	measured, err := reader.Bind(ctx, d.Expected.Name)
	if err != nil {
		return LocalServices{}, err
	}
	host, ok := measured.Peer()
	if !ok || !fleetinventory.SameBinding(host, r.Binding.Worker) {
		return LocalServices{}, errSpot
	}
	local := LocalServices{Root: root, Clock: now, Measure: measured, Probe: measured}
	if r.Claim != nil {
		cache := filepath.Join(root, "exports")
		if err = os.MkdirAll(cache, 0700); err != nil {
			return LocalServices{}, err
		}
		local.Site = Site{Read: func(call context.Context, id string, route fleet.Route) (SiteWork, error) {
			runtime, err := verify(call)
			if err != nil || id != r.Binding.Fence.RequestId || route != r.Binding.Route {
				return SiteWork{}, errSpot
			}
			return r.site(measured, cache, runtime)
		}}
	}
	return local, nil
}

func (r SpotRecord) site(measured *MeasuredService, cache string, runtime Runtime) (SiteWork, error) {
	c := r.Claim
	deployment := PolicyDeployment{Projects: []Project{c.Project}, Catalog: c.Catalog}
	job := c.Job
	request, _, err := c.Resolution.BindApprovedProfile(job.Binding)
	if err != nil {
		return SiteWork{}, errSpot
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(request)
	if err != nil || sum(data) != r.RequestSHA256 || !proto.Equal(request.Origin, r.Binding.Origin) ||
		!proto.Equal(job.Binding.Runner, runtime.Pins.Runner) || !proto.Equal(job.Binding.Policy, r.Deployment.Pins.Policy) ||
		!proto.Equal(job.Binding.Capabilities, r.Deployment.Pins.Capabilities) || job.ClosureSHA256 != c.Tool.ClosureSHA256 ||
		len(job.Source.Edits) != 0 || len(job.Source.Portable) != 0 || len(c.Limits.Site) != 0 || len(c.Tool.Environment) != 0 {
		return SiteWork{}, errSpot
	}
	tool := ft.ToolConfig{Entry: c.Tool.Entry, LockSHA256: c.Tool.LockSHA256, ClosureSHA256: job.ClosureSHA256,
		Runner: runtime.Pins.Runner, TrustDomain: c.Tool.TrustDomain, CacheRoot: cache, Provisioner: runtime.Provisioner}
	ep := measured.endpoint
	return SiteWork{Deployment: deployment, Origin: r.Origin, Job: job, Resolution: c.Resolution, Candidate: c.Candidate,
		Local:    LocalPolicy{Limits: c.Limits, Devices: ep.Policy.Devices, Tool: tool},
		Endpoint: ft.Endpoint{Worker: ep.Host, SSHHost: ep.SSHHost, Helper: runtime.Pins.Helper, Observation: measured.initial, Reach: c.Reach}}, nil
}

// OwnerCommand is the release entry point. Read and export cannot parse or
// publish installation records. A changed record withdraws the current proof.
func OwnerCommand(ctx context.Context, root, mode string, now clock.Clock, command func(context.Context, hostexec.CommandCall) ([]byte, error), in io.Reader, out io.Writer) error {
	switch mode {
	case "read", "export":
		return SpotSubscription(ctx, root, mode == "export", in, out)
	case "ready", "bootstrap":
	default:
		return errSpot
	}
	data, err := privateSpotRecord(root)
	var record SpotRecord
	if err != nil || json.Unmarshal(data, &record) != nil || !record.valid() || (mode == "ready") != (record.Claim == nil) {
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
	if mode == "ready" {
		status, readyErr := ft.SpotReadiness(ctx, root, ft.DestinationAuthority{Clock: now, Sample: local.Measure.Sample}, record.Binding.Worker, record.Deployment.Pins)
		if readyErr != nil || !current() || json.NewEncoder(out).Encode(status) != nil {
			return errSpot
		}
		return nil
	}
	proof := ft.SpotProof{Revoked: ctx.Done(), Current: func() (ft.SpotBinding, bool) { return record.Binding.Snapshot(), current() }}
	return RunSpotOwner(ctx, local, record.Binding, proof, in, out)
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
	data, err := os.ReadFile(path)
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
	if err != nil || !proto.Equal(runtime.Pins.Helper, r.Deployment.Pins.Helper) || !proto.Equal(runtime.Pins.Runner, r.Deployment.Pins.Runner) {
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
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return none, errSpot
		}
		if name == "libexec/orrery/orrery-fleet-owner-bootstrap" && !runtimeDigest(filepath.Join(release.Output, "libexec/orrery/orrery-fleet-owner-read"), sum(data), true) {
			return none, errSpot
		}
		add(data)
	}
	r.Release.Output = ""
	data, err := json.Marshal(r)
	if err != nil {
		return none, errSpot
	}
	add(data)
	client.Binding = r.Binding.Snapshot()
	return client.InstallSpotRelease(ctx, &payload, r.Claim == nil)
}
