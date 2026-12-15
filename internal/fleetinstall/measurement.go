package fleetinstall

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// ServicePeer comes from fixed device authentication or SSH host authentication
// plus instance authority. Incarnation is independent of the kernel boot.
type ServicePeer struct {
	ServiceIdentity
	Name, Address, SSHHost, Class, Incarnation string
	Node, Local, Worker, OriginPC, Controller  bool
}

// Deployment is a current private join of service configuration, authorized
// workload reach and equipment grants. RenderNodes is their intersection.
type Deployment struct {
	Scoped                            bool `json:"scoped,omitempty"`
	Expected                          ServicePeer
	Eligible                          bool
	Equipment, RenderNodes, Resources []string
	Tools                             []fleetinventory.ToolPin
	MaxAge                            time.Duration
	Pins                              fleet.ExecutionPins
}

// ServiceReader is scoped to existing reach. ServiceRead runs in the protected
// installation. Observe runs in the workload's execution scope before any work.
// Both preserve literal argv. Authenticate checks this same session locally.
type ServiceReader struct {
	Root, Controller     string
	Now                  func() time.Time
	Deployment           func(string) (Deployment, error)
	Authenticate         func() (ServicePeer, bool)
	ServiceRead, Observe func(context.Context, hostexec.CommandCall) ([]byte, error)
	Runtime              func(context.Context) (fleet.ExecutionPins, error)
}

// MeasuredService supplies both LocalServices.Measure and LocalServices.Probe.
// Use Endpoint with BindSSH or the recovered local owner for controller custody.
type MeasuredService struct {
	reader     ServiceReader
	deployment Deployment
	endpoint   fleetinventory.Endpoint
	facts      fleetinventory.InstallationFacts
	initial    fleet.Observation
}

func (expected ServicePeer) eligible(name string) bool {
	return validService(expected.ServiceIdentity, expected.Node) && expected.Name == name && expected.Address != "" &&
		expected.Incarnation != "" &&
		expected.Worker &&
		!expected.Controller &&
		expected.Local != (expected.SSHHost != "") &&
		(expected.Class == "" || !expected.Local && !expected.Node)
}

func (r ServiceReader) authorized(name string) (Deployment, error) {
	if name == "" || r.Controller == "" || name == r.Controller || r.Deployment == nil || r.Authenticate == nil {
		return Deployment{}, errors.New("missing authorized deployment")
	}
	deployment, err := r.Deployment(name)
	expected := deployment.Expected
	if err != nil || !deployment.Eligible || !expected.eligible(name) || deployment.MaxAge <= 0 ||
		!validComponents(deployment.Pins) {
		return Deployment{}, errors.New("ineligible service deployment")
	}
	for _, node := range deployment.RenderNodes {
		if !slices.Contains(deployment.Equipment, node) {
			return Deployment{}, errors.New("device outside authorized equipment")
		}
	}
	peer, ok := r.Authenticate()
	if !ok || peer != expected {
		return Deployment{}, errors.New("service authentication changed")
	}
	return deployment, nil
}

func validComponents(expected fleet.ExecutionPins) bool {
	for _, c := range []*fleetv1.FleetComponent{expected.Helper, expected.Runner, expected.Capabilities, expected.Policy} {
		hash, err := hex.DecodeString(c.GetSha256())
		if err != nil || len(hash) != sha256.Size || c.GetVersion() == "" {
			return false
		}
	}
	return true
}

func (deployment *Deployment) policy(now func() time.Time) fleetinventory.ProbePolicy {
	return fleetinventory.ProbePolicy{Now: now, MaxAge: deployment.MaxAge, Tools: deployment.Tools}
}

func (deployment *Deployment) derive(facts fleetinventory.InstallationFacts) (fleetinventory.Endpoint, error) {
	expected := deployment.Expected
	host := fleet.Authority{
		Name:          expected.Name,
		Worker:        expected.Worker,
		OriginPC:      expected.OriginPC,
		LaunchedClass: expected.Class,
		Machine:       &fleetv1.FleetMachine{MachineId: facts.Machine, Incarnation: expected.Incarnation},
		BootID:        facts.Boot,
		Resources:     slices.Clone(deployment.Resources),
	}
	for _, node := range deployment.RenderNodes {
		for id, nodes := range facts.Devices {
			if slices.Contains(nodes, node) {
				host.DeviceIDs = append(host.DeviceIDs, id)
			}
		}
	}
	// Scoped installation authenticates equipment before exchanging work
	// commitments. Sample verifies the policy components separately at use.
	mapping := *deployment
	if mapping.Scoped {
		mapping.Pins.Policy = nil
		mapping.Pins.Capabilities = nil
	}
	revision, err := json.Marshal([]any{mapping, host, facts.Devices, facts.Hardware})
	if err != nil {
		return fleetinventory.Endpoint{}, errors.New("invalid installation mapping")
	}
	host.Mapping = fmt.Sprintf("%x", sha256.Sum256(revision))
	return fleetinventory.Endpoint{
		Host:    host,
		Address: expected.Address,
		SSHHost: expected.SSHHost,
		Node:    expected.Node,
		Local:   expected.Local,
		MaxAge:  deployment.MaxAge,
		Tools:   slices.Clone(deployment.Tools),
		Helper:  proto.CloneOf(deployment.Pins.Helper),
		Policy:  fleettransport.Policy{Devices: facts.Devices},
	}, nil
}

// Bind takes independent installation and live readings before publishing any
// mapping. A restart must reproduce the same private record for this revision.
func (r ServiceReader) Bind(ctx context.Context, name string) (*MeasuredService, error) {
	deployment, err := r.authorized(name)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil || r.Observe == nil || !filepath.IsAbs(r.Root) {
		return nil, errors.New("missing measurement service")
	}
	facts, err := deployment.policy(r.Now).MeasureInstallation(ctx, r.ServiceRead, deployment.RenderNodes)
	if err != nil {
		return nil, fmt.Errorf("service measurement: %w", err)
	}
	ep, err := deployment.derive(facts)
	if err != nil {
		return nil, err
	}
	measured := &MeasuredService{reader: r, deployment: deployment, endpoint: ep, facts: facts}
	if measured.initial, err = measured.observe(ctx); err != nil {
		return nil, err
	}
	if !r.Now().Before(facts.ValidUntil) {
		return nil, errors.New("installation expired during observation")
	}
	if saveErr := r.remember(ep.Host, deployment.Expected.Revision); saveErr != nil {
		return nil, saveErr
	}
	return measured, nil
}

// Endpoint implements EndpointSource. Attach custody only on this same session.
func (r ServiceReader) Endpoint(ctx context.Context, name string) (fleetinventory.Endpoint, ServiceIdentity, error) {
	measured, err := r.Bind(ctx, name)
	if err != nil {
		return fleetinventory.Endpoint{}, ServiceIdentity{}, err
	}
	return measured.endpoint, measured.deployment.Expected.ServiceIdentity, nil
}

// Peer checks current deployment and authentication without a probe.
func (measured *MeasuredService) Peer() (fleet.Authority, bool) {
	deployment, err := measured.reader.authorized(measured.endpoint.Host.Name)
	if err != nil {
		return fleet.Authority{}, false
	}
	host := measured.endpoint.Host
	ep, err := deployment.derive(measured.facts)
	if err != nil || !fleetinventory.SameBinding(host, ep.Host) {
		return fleet.Authority{}, false
	}
	return host.Snapshot(), true
}

// Command accepts fixed inventory and counter reads only.
func (measured *MeasuredService) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	if _, ok := measured.Peer(); !ok || ctx.Err() != nil || !fleetinventory.ProbeRequest(call) {
		return nil, errors.New("measurement revoked")
	}
	out, err := measured.reader.Observe(ctx, call)
	if _, ok := measured.Peer(); !ok || err != nil {
		return nil, errors.New("measurement unavailable")
	}
	if checkErr := measured.facts.CheckEquipment(out); checkErr != nil {
		return nil, fmt.Errorf("live equipment: %w", checkErr)
	}
	return out, nil
}

func (measured *MeasuredService) observe(ctx context.Context) (fleet.Observation, error) {
	policy := measured.deployment.policy(measured.reader.Now)
	remote := policy.SSH(measured)
	if measured.endpoint.Node {
		remote = policy.Node(measured)
	}
	obs, err := remote.Observe(ctx, measured.endpoint.Host, measured.reader.Now())
	if err != nil || obs.Platform == "" || ctx.Err() != nil {
		return fleet.Observation{}, errors.New("live installation mismatch or unavailable")
	}
	return obs, nil
}

// Installed returns the deployment pins independently of runtime sampling.
func (measured *MeasuredService) Installed(ctx context.Context) (fleet.Authority, fleet.ExecutionPins, error) {
	host, ok := measured.Peer()
	if !ok || ctx.Err() != nil {
		return fleet.Authority{}, fleet.ExecutionPins{}, errors.New("installed binding unavailable")
	}
	expected := measured.deployment.Pins
	return host, fleet.ExecutionPins{Helper: proto.CloneOf(expected.Helper), Runner: proto.CloneOf(expected.Runner),
		Policy: proto.CloneOf(expected.Policy), Capabilities: proto.CloneOf(expected.Capabilities)}, nil
}

// Sample checks runtime and remeasures both scopes before use.
func (measured *MeasuredService) Sample(ctx context.Context) (fleettransport.WorkerIdentity, error) {
	if _, ok := measured.Peer(); !ok || measured.reader.Runtime == nil || ctx.Err() != nil {
		return fleettransport.WorkerIdentity{}, errors.New("missing runtime reader")
	}
	pins, err := measured.reader.Runtime(ctx)
	want := measured.deployment.Pins
	if err != nil || !proto.Equal(pins.Helper, want.Helper) || !proto.Equal(pins.Runner, want.Runner) ||
		!proto.Equal(pins.Policy, want.Policy) || !proto.Equal(pins.Capabilities, want.Capabilities) {
		return fleettransport.WorkerIdentity{}, errors.New("installed runtime changed")
	}
	current, err := measured.reader.Bind(ctx, measured.endpoint.Host.Name)
	if err != nil || !fleetinventory.SameBinding(measured.endpoint.Host, current.endpoint.Host) {
		return fleettransport.WorkerIdentity{}, errors.New("installation no longer current")
	}
	obs := current.initial
	return fleettransport.WorkerIdentity{
		Observation: obs,
		Helper:      pins.Helper,
		Runner:      pins.Runner,
		AsOf:        measured.reader.Now(),
	}, nil
}

func (r ServiceReader) record(name, revision string) string {
	return filepath.Join(
		r.Root,
		fmt.Sprintf("binding-%x-%x", sha256.Sum256([]byte(name)), sha256.Sum256([]byte(revision))),
	)
}

type bindingRecord struct {
	Name        string   `json:"name"`
	Machine     string   `json:"machine"`
	Incarnation string   `json:"incarnation"`
	Boot        string   `json:"boot"`
	Mapping     string   `json:"mapping"`
	Devices     []string `json:"devices"`
	Resources   []string `json:"resources"`
	Class       string   `json:"class"`
	Origin      bool     `json:"origin"`
}

// LastKnown is for private reconciliation only. It never grants reach or
// supplies a Peer. A missing or torn record cannot stand in for a live read.
func (r ServiceReader) LastKnown(name, revision string) (fleet.Authority, error) {
	var saved bindingRecord
	data, err := os.ReadFile(r.record(name, revision))
	if err != nil || json.Unmarshal(data, &saved) != nil || saved.Name != name {
		return fleet.Authority{}, errors.New("private binding unknown")
	}
	host := fleet.Authority{
		Name:          saved.Name,
		Machine:       &fleetv1.FleetMachine{MachineId: saved.Machine, Incarnation: saved.Incarnation},
		BootID:        saved.Boot,
		Mapping:       saved.Mapping,
		DeviceIDs:     saved.Devices,
		Resources:     saved.Resources,
		LaunchedClass: saved.Class,
		OriginPC:      saved.Origin,
		Worker:        true,
	}
	if !fleetinventory.Pinned(host) {
		return fleet.Authority{}, errors.New("incomplete private binding")
	}
	return host, nil
}

func (r ServiceReader) remember(host fleet.Authority, revision string) error {
	info, err := os.Stat(r.Root)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("private binding directory unavailable")
	}
	data, err := json.Marshal(
		bindingRecord{
			host.Name,
			host.Machine.GetMachineId(),
			host.Machine.GetIncarnation(),
			host.BootID,
			host.Mapping,
			host.DeviceIDs,
			host.Resources,
			host.LaunchedClass,
			host.OriginPC,
		},
	)
	if err != nil {
		return errors.New("invalid private binding")
	}
	// Exclusive creation never replaces the old occupant. A torn first write
	// fences this revision until private reconciliation.
	file, err := os.OpenFile(r.record(host.Name, revision), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		old, readErr := r.LastKnown(host.Name, revision)
		if readErr != nil || !fleetinventory.SameBinding(old, host) {
			return errors.New("private binding changed or uncertain")
		}
		return nil
	}
	if err != nil {
		return errors.New("cannot reserve private binding")
	}
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	if file.Close() != nil || writeErr != nil || syncErr != nil {
		return errors.New("cannot persist private binding")
	}
	dir, err := os.Open(r.Root)
	if err != nil {
		return errors.New("cannot open private binding directory")
	}
	syncErr = dir.Sync()
	if dir.Close() != nil || syncErr != nil {
		return errors.New("cannot persist binding directory")
	}
	return nil
}

// EquipmentBinding measures the local service before a commitment exists. It
// cannot create a measured owner, persist a binding or authorize work.
func (deployment *Deployment) EquipmentBinding(
	ctx context.Context,
	now func() time.Time,
	read func(context.Context, hostexec.CommandCall) ([]byte, error),
) (fleet.Authority, error) {
	if !deployment.Scoped || !deployment.Expected.eligible(deployment.Expected.Name) {
		return fleet.Authority{}, ErrApprovalAbsent
	}
	facts, err := deployment.policy(now).MeasureInstallation(ctx, read, deployment.RenderNodes)
	if err != nil {
		return fleet.Authority{}, fmt.Errorf("measure equipment: %w", err)
	}
	tools, err := deployment.policy(now).InstalledTools(ctx, facts, read)
	if err != nil || deployment.Tools != nil && !slices.Equal(tools, deployment.Tools) {
		return fleet.Authority{}, ErrApprovalStale
	}
	deployment.Tools = tools
	endpoint, err := deployment.derive(facts)
	return endpoint.Host, err
}

// FixedEquipment starts with CPU only. No device, resource, site path or
// cache is granted by a socket or a project declaration.
func FixedEquipment(name, principal string, release RuntimeRelease, pins fleet.ExecutionPins) Deployment {
	owner := ServiceIdentity{Principal: principal, Protocol: FixedOwner, Revision: release.DescriptorSHA256}
	peer := ServicePeer{
		ServiceIdentity: owner,
		Name:            name,
		Address:         name,
		Incarnation:     principal,
		Node:            true,
		Local:           true,
		Worker:          true,
	}
	return Deployment{Scoped: true, Expected: peer, Eligible: true, MaxAge: time.Minute, Pins: pins}
}
