package enginehost

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// ClientLifecycle separates reservation, durable use and settlement.
// A nil lifecycle preserves existing ports for unnegotiated construction.
type ClientLifecycle struct {
	Register, Confirm func(context.Context, fleet.ClientAdmission, grants.ClientGrant) error
	Acknowledge       func(context.Context, grants.ClientObservation) error
}

// Complete requires all transitions before negotiation.
func (l *ClientLifecycle) Complete() bool {
	return l != nil && l.Register != nil && l.Confirm != nil && l.Acknowledge != nil
}

// FleetClientPorts is an optional controller construction dependency.
// Authorize independently resolves process, checkout and policy against
// current node observations. It receives no caller-supplied route.
type FleetClientPorts struct {
	Controller string
	Consume    hostrelay.ConsumeClient
	Authorize  func(context.Context, hostrelay.ClientAssertion, *v1.AcquireRequest) (FleetInputs, error)
	Authority  fleet.ClientAuthority
	Custody    grants.ClientCustody
	Lifecycle  *ClientLifecycle
}

// Admit verifies the selectors before handing work to the single ruled
// broker. It neither reserves capacity nor starts an execution.
func (p FleetClientPorts) Admit(
	ctx context.Context,
	host string,
	msg *v1.AcquireRequest,
	afterStop bool,
) (fleet.ClientAdmission, FleetInputs, error) {
	var empty fleet.ClientAdmission
	if !p.available(host) || ctx.Err() != nil {
		return empty, FleetInputs{}, fleet.ErrRulingsUnavailable
	}
	request, err := hostrelay.SelectClient(msg, afterStop)
	if err != nil {
		return empty, FleetInputs{}, fmt.Errorf("select client: %w", err)
	}
	assertion, err := p.Consume(ctx)
	peer := assertion.Peer
	if err != nil || assertion.Connection == "" || assertion.ID == "" || assertion.Request != request ||
		peer.Host != host || peer.PID != int(msg.GetClientPid()) {
		return empty, FleetInputs{}, ErrFleetRoute
	}
	in, err := p.Authorize(ctx, assertion, msg)
	c := in.Checkout
	lease := fleet.ClientLease{Process: peer, Directory: c.Directory, Work: request.Work}
	if err != nil || !lease.Valid() || !matchesClientOrigin(in, peer) || ctx.Err() != nil {
		return empty, FleetInputs{}, ErrFleetRoute
	}
	body, err := proto.Marshal(msg)
	if err != nil {
		return empty, FleetInputs{}, ErrFleetRoute
	}
	return fleet.ClientAdmission{
		Body:       string(body),
		Lease:      lease,
		Connection: assertion.Connection,
		Assertion:  assertion.ID,
		GrantID:    request.GrantID,
		AfterStop:  afterStop,
	}, in, nil
}

func (p FleetClientPorts) available(host string) bool {
	return p.Controller != "" && host != "" && host != p.Controller && p.Consume != nil && p.Authorize != nil &&
		p.Authority.Complete() && p.Custody.Complete() && (p.Lifecycle == nil || p.Lifecycle.Complete())
}

func matchesClientOrigin(in FleetInputs, peer fleet.ClientProcess) bool {
	checkout := in.Checkout
	return checkout.Host == peer.Host && checkout.PID == peer.PID && checkout.Start == peer.Start &&
		checkout.BootID == peer.BootID && in.Origin.GetMachineId() == peer.MachineID &&
		in.Origin.GetIncarnation() == peer.Incarnation
}

// ClientInputs resolves the node-observed working directory and pool files.
// The mounted process filesystem need not be exported by the node.
func (origin FleetOrigin) ClientInputs(
	ctx context.Context,
	peer fleet.ClientProcess,
	cwd, config string,
	msg *v1.AcquireRequest,
) (FleetInputs, error) {
	if !origin.identifies(peer.Host) || !filepath.IsAbs(cwd) || !filepath.IsAbs(config) ||
		origin.Authority.Controller ||
		!origin.Authority.OriginPC ||
		origin.Authority.LaunchedClass != "" ||
		!fleet.ValidSubmission(msg.Estimate) {
		return FleetInputs{}, ErrFleetRoute
	}
	host := origin.Host
	if err := origin.clientPools(ctx, peer, cwd, config, msg); err != nil {
		return FleetInputs{}, err
	}
	project := msg.Project
	revision, err := fleetRevision(ctx, host, cwd, "HEAD")
	if err != nil {
		return FleetInputs{}, err
	}
	in := origin.inputs(
		project,
		revision,
		fleet.Checkout{Host: peer.Host, Directory: cwd, PID: peer.PID, Start: peer.Start},
	)
	if !matchesClientOrigin(in, peer) {
		return FleetInputs{}, ErrFleetRoute
	}
	if in.Selection.RequiredSource == fv.FleetSource_FLEET_SOURCE_LEGACY_ORIGIN_ONLY {
		ref, readErr := fleetGit(ctx, host, cwd, "for-each-ref", "--format=%(refname)", fleet.InstalledRef)
		if readErr != nil || ref != "" {
			return FleetInputs{}, ErrFleetRoute
		}
	}
	in.Submitted = proto.CloneOf(msg.Estimate)
	in.Selection.RequiredProfile = origin.Required(msg.Command)
	return in, nil
}

func (origin FleetOrigin) clientPools(
	ctx context.Context,
	peer fleet.ClientProcess,
	cwd, config string,
	msg *v1.AcquireRequest,
) error {
	host := origin.Host
	project, defs, err := pools.Load(ctx, host, cwd, func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return config
		}
		return ""
	})
	req, parseErr := grantRequest(msg, peer.Host)
	if err != nil || parseErr != nil || project != msg.Project || project != filepath.Dir(origin.CommonDir) ||
		!slices.EqualFunc(req.Pools, defs, pools.Pool.Equal) || !localNeeds(req) {
		return ErrFleetRoute
	}
	return nil
}

func localNeeds(req grants.Request) bool {
	seen := make(map[string]bool)
	for _, need := range req.Needs {
		if seen[need.Pool] || need.Count <= 0 || !slices.ContainsFunc(req.Pools, func(p pools.Pool) bool {
			return p.Name == need.Pool && p.Host == req.Host && need.Count <= len(p.Members) && need.Count <= p.Cap
		}) {
			return false
		}
		seen[need.Pool] = true
	}
	return true
}

// ClientBinding reconstructs the ordinary shell submission independently.
func (in FleetInputs) ClientBinding(msg *v1.AcquireRequest, id string, at time.Time) (fleet.Binding, error) {
	in.RequestID = id
	req, err := grantRequest(msg, in.Checkout.Host)
	if err != nil {
		return fleet.Binding{}, err
	}
	in.Provenance = signalSubmission(
		"",
		"shell",
		in.Selection.Repository,
		shellIdentity(req, in.Checkout),
		req.Command,
		at,
		req.Submitted,
	).Provenance
	return in.binding(fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND, id, at, msg.Command), nil
}

// ClientWorkspace checks the actual worktree. The authenticated node
// observation already checked PID, start and cwd on this connection.
func (origin FleetOrigin) ClientWorkspace(ctx context.Context, in FleetInputs, profile fleet.Profile) error {
	checkout := in.Checkout
	checkout.PID = 0
	root, err := fleetGit(ctx, origin.Host, checkout.Directory, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	checkout.Directory = root
	var mat FleetMaterial
	if readErr := readWorkspace(ctx, origin.Host, checkout, in.Selection, profile, &mat); readErr != nil {
		return readErr
	}
	if !slices.Equal(mat.Delta, in.Selection.Edits) {
		return fleet.ErrStaleRuling
	}
	return nil
}

// ClientFacts keeps the same outstanding holds as the managed reader.
func ClientFacts(state store.FleetRestore, id string) fleet.Facts { return inventoryHolds(state, id) }

// ClientUse compares the live journal owner and client custody before use.
func ClientUse(
	state store.FleetRestore,
	admission fleet.ClientAdmission,
	binding fleet.Binding,
	use fleet.Use,
	request *fv.FleetRequest,
) ([]fleet.Allocation, error) {
	peer := admission.Lease.Process
	id := use.Attempt.GrantID
	_, saved, stored, err := grants.RestoreShell(state, id, peer.Host, peer.PID, peer.Start)
	if err != nil || !shellUse(id, use, &binding) || !sameShellUse(use, saved) || !proto.Equal(request, stored) ||
		admission.GrantID != "" && !admission.AfterStop && admission.GrantID != id {
		return nil, fleet.ErrStaleRuling
	}
	return clientCharges(state, admission, use, binding)
}

func clientCharges(
	state store.FleetRestore,
	admission fleet.ClientAdmission,
	use fleet.Use,
	binding fleet.Binding,
) ([]fleet.Allocation, error) {
	charges := make(map[string]fleet.Allocation)
	var owned bool
	for _, decision := range state.Decisions {
		if decision.ID == use.DecisionID && decision.Clients[use.Attempt.LeaseID] == admission.Lease {
			owned = true
		}
		maps.Copy(charges, decision.Allocations)
	}
	if !owned {
		return nil, fleet.ErrStaleRuling
	}
	var active []fleet.Allocation
	for _, history := range state.Histories {
		owner, record := store.FleetOwner(history)
		if record == nil || owner.LeaseID == use.Attempt.LeaseID ||
			!proto.Equal(record.GetLease().Machine, binding.Origin) {
			continue
		}
		charge, ok := charges[record.RecordId]
		if !ok {
			return nil, fleet.ErrStaleRuling
		}
		active = append(active, charge)
	}
	return active, nil
}

// A partial installation cannot fall back to an unauthenticated lookup.
func (p *ShellPools) configureClients(rules *grants.RulingConfig, controller string) {
	if p.Clients == nil {
		return
	}
	if p.Clients.Controller != controller {
		p.Clients = &FleetClientPorts{}
		return
	}
	rules.ClientAuthority, rules.ClientCustody = p.Clients.Authority, p.Clients.Custody
}
