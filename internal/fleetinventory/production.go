package fleetinventory

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// Channel is an independently authenticated, already authorized connection.
// Peer is a local check. Owner reads the recovered owner's current support on
// this same channel, not an assertion from the machine inventory command.
type Channel interface {
	Connection
	Owner(context.Context) (fleet.OwnerStatus, error)
}

// Endpoint is installation data, not a dial instruction. Address pins the
// hosts.toml entry. SSHHost is the existing private transport target (empty
// for a local handoff); Node selects observation via a fixed node inbox.
type Endpoint struct {
	Host             fleet.Authority
	Address, SSHHost string
	Node, Local      bool
	MaxAge           time.Duration
	Tools            []ToolPin
	Helper           *fleetv1.FleetComponent
	Policy           fleettransport.Policy `json:"-"`
	Channel          Channel               `json:"-"`
}

// Path binds a permitted selection to the exact private class address template.
type Path struct {
	Reach   fleet.Reach
	Address string
	Devices []string
}

// Installation is a fresh read by the service's private installation and work
// authorities. Resolution is the pinned Git object resolution, not a checkout.
// OriginProfile is only for genuinely unconfigured, origin-confined work.
type Installation struct {
	Request       *fleetv1.FleetRequest
	Resolution    fleet.Resolution
	OriginProfile fleet.Profile
	Pins          fleet.ExecutionPins
	Catalog       fleet.Catalog
	Outputs       fleet.Outputs
	Endpoints     []Endpoint
	Paths         []Path
}

// Lookup reads private installation inputs for one request ID.
type Lookup func(context.Context, string) (Installation, error)

// Production has no cache of successes or failures. Resolve and Facts are
// local reads; a missing provider cannot authorize a launched candidate.
type Production struct {
	Controller string
	Getenv     func(string) string
	Store      *store.Reader
	Resolve    Lookup
	Facts      func(context.Context, string) (fleet.Facts, map[string]float64, error)
	Spot       func(context.Context, hosts.Class) (fleet.Provider, float64, bool)
	Now        func() time.Time
	Heartbeat  func(context.Context, string) (fleet.Peer, error)
}

// Snapshot retains private endpoints outside the board projection.
type Snapshot struct {
	fleet.InventoryVersion
	Installation Installation
}

// Read joins current policy, topology and reservations without running probes.
func (p Production) Read(ctx context.Context, id string) (Snapshot, error) {
	if id == "" || p.Controller == "" || p.Getenv == nil || p.Now == nil || p.Resolve == nil || p.Facts == nil ||
		p.Store == nil {
		return Snapshot{}, errors.New("private installation unavailable")
	}
	installed, err := p.Resolve(ctx, id)
	if err != nil || installed.Request.GetRequestId() != id {
		return Snapshot{}, errors.New("private request unavailable")
	}
	profile, err := installed.profile()
	if err != nil {
		return Snapshot{}, err
	}
	file, classes, err := p.files()
	if err != nil {
		return Snapshot{}, err
	}
	facts, budgets, err := p.Facts(ctx, id)
	if err != nil {
		return Snapshot{}, errors.New("private reservations unavailable")
	}
	facts.AsOf, facts.Origin, facts.Machines = p.Now(), fleet.Observation{}, nil
	trust := installed.trust(file, classes, p.Controller)
	trust.BudgetsUSD = budgets
	p.spotFacts(ctx, classes, installed.Request, profile, &trust, &facts)
	reader := Reader{Getenv: p.Getenv, Store: p.Store, Trust: trust}
	inv, err := reader.snapshot(ctx, p.Getenv, file, classes, facts)
	if err != nil {
		return Snapshot{}, err
	}
	if inv.StoreUnavailable {
		return Snapshot{}, errors.New("current private inventory unavailable")
	}
	return installed.selectRoutes(inv, profile)
}

func (p Production) files() (hosts.File, []hosts.Class, error) {
	location, err := hosts.Path(p.Getenv)
	if err != nil || !filepath.IsAbs(location) {
		return hosts.File{}, nil, errors.New("absolute service config home required")
	}
	file, err := hosts.Load(p.Getenv)
	if err != nil || file.Name != "" && file.Name != p.Controller {
		return hosts.File{}, nil, errors.New("invalid private controller mapping")
	}
	classes, err := hosts.LoadClasses(p.Getenv, file)
	if err != nil {
		return hosts.File{}, nil, errors.New("invalid private classes")
	}
	return file, classes, nil
}

func (installation Installation) profile() (fleet.Profile, error) {
	pins := installation.Request.GetPins()
	if !proto.Equal(pins.GetPolicy(), installation.Pins.Policy) ||
		!proto.Equal(pins.GetCapabilities(), installation.Pins.Capabilities) ||
		!proto.Equal(pins.GetRunner(), installation.Pins.Runner) {
		return fleet.Profile{}, errors.New("request component pins changed")
	}
	if pins == nil || installation.Request.Origin == nil {
		return fleet.Profile{}, errors.New("missing request provenance")
	}
	if pins.GetProfile() == "" {
		return installation.originProfile()
	}
	resolved := installation.Resolution
	if resolved.Manifest == nil || resolved.Manifest.Version != fleet.Version ||
		pins.DeclarationVersion != fleet.Version ||
		resolved.Source != pins.Source ||
		!proto.Equal(resolved.Code, pins.CodeRevision) ||
		!proto.Equal(resolved.Declaration, pins.Declaration) {
		return fleet.Profile{}, errors.New("unsupported or changed declaration")
	}
	return installation.locked(resolved.Manifest.Profiles[pins.Profile])
}

func (installation Installation) locked(profile fleet.Profile) (fleet.Profile, error) {
	pins := installation.Request.Pins
	chain := &profile.Toolchain
	if installation.Request.OriginOnly != (profile.Locality == fleet.LocalityOrigin) ||
		!slices.Equal(profile.Argv, installation.Request.Argv) ||
		pins.ToolEntry != chain.Entry ||
		path.Join(profile.Tree, chain.Lock) != pins.LockPath ||
		!validDigest(pins.LockSha256) ||
		installation.Resolution.LockSHA256[pins.LockPath] != pins.LockSha256 ||
		chain.LockSHA256 != "" && chain.LockSHA256 != pins.LockSha256 {
		return fleet.Profile{}, errors.New("command or locked toolchain changed")
	}
	chain.LockSHA256 = pins.LockSha256
	return profile, nil
}

func (installation Installation) trust(file hosts.File, classes []hosts.Class, controller string) Trust {
	trust := Trust{Known: installation.Catalog, Policy: installation.Pins.Policy, OutputCap: installation.Outputs}
	for _, ep := range installation.Endpoints {
		host := ep.Host
		if !Pinned(host) || installation.controllerIdentity(controller, host) {
			continue
		}
		if host.LaunchedClass == "" &&
			!slices.ContainsFunc(
				file.Hosts,
				func(h hosts.Host) bool { return h.Name == host.Name && h.Address == ep.Address },
			) {
			continue
		}
		trust.Bindings = append(trust.Bindings, host.Snapshot())
	}
	for _, route := range installation.Paths {
		if slices.ContainsFunc(
			classes,
			func(candidate hosts.Class) bool {
				return candidate.Name == route.Reach.Route.Class && candidate.Address == route.Address
			},
		) {
			trust.Routes = append(trust.Routes, route.Reach)
		}
	}
	return trust
}

// Route keys fence mapping, boot, tool, output and device changes without
// publishing any of them. Volatile samples and occupancy are rechecked, not
// included in a holder token (which must survive a fresh read).
func (installation Installation) selectRoutes(inv fleet.Inventory, profile fleet.Profile) (Snapshot, error) {
	closures := make([]string, len(installation.Endpoints))
	for n, ep := range installation.Endpoints {
		closures[n] = ep.Policy.Tool.ClosureSHA256
		if ep.Policy.BuildInput != "" {
			closures[n] = "prepare:" + ep.Policy.BuildInput
		}
	}
	data, err := json.Marshal(
		[]any{
			installation.Request.RequestId,
			installation.Request.Pins,
			closures,
			installation.Pins,
			installation.Endpoints,
			installation.Paths,
			profile,
			inv.Known,
			inv.OutputCap,
			inv.Classes,
			inv.Pools,
			inv.Hosts,
		},
	)
	if err != nil {
		return Snapshot{}, errors.New("invalid private mapping")
	}
	snapshot := Snapshot{Installation: installation}
	if finding := installation.preparation(); finding.Code != "" {
		snapshot.Findings = append(snapshot.Findings, finding)
	}
	snapshot.Version = fmt.Sprintf("%x", sha256.Sum256(data))
	snapshot.Inventory, snapshot.Routes = inv, make(map[string]fleet.Candidate)
	for index, route := range installation.Paths {
		if !proto.Equal(route.Reach.Origin, installation.Request.Origin) ||
			!slices.Contains(profile.Routes, route.Reach.Route) {
			continue
		}
		if !installation.configured(inv, route) {
			continue
		}
		key := fmt.Sprintf("%s-%d", snapshot.Version, index)
		candidate := fleet.Candidate{
			RequestID:   installation.Request.RequestId,
			RouteID:     key,
			Profile:     profile,
			Inventory:   inv,
			Route:       route.Reach.Route,
			Origin:      installation.Request.Origin,
			Destination: route.Reach.Destination,
			DeviceIDs:   slices.Clone(route.Devices),
		}
		if _, _, denied := (fleet.Constraints{}).ProbeRoute(candidate); len(denied) > 0 {
			snapshot.Findings = append(snapshot.Findings, denied...)
			continue
		}
		snapshot.Routes[key] = candidate
	}
	if len(snapshot.Routes) == 0 && len(snapshot.Findings) == 0 {
		snapshot.Findings = []fleet.Diagnostic{
			{Code: "reach", Field: "routes", Summary: "No authorized private route for this request."},
		}
	}
	return snapshot, nil
}

// Authorized resolves both endpoints before any contact, including an owner
// query. Neither a name, node receipt nor a successful probe is a binding.
func (snapshot Snapshot) Authorized(candidate fleet.Candidate) (Endpoint, Endpoint, error) {
	current, ok := snapshot.Routes[candidate.RouteID]
	if !ok || candidate.RequestID != current.RequestID || candidate.Route != current.Route ||
		!proto.Equal(candidate.Origin, current.Origin) ||
		!proto.Equal(candidate.Destination, current.Destination) ||
		!slices.Equal(candidate.DeviceIDs, current.DeviceIDs) {
		return Endpoint{}, Endpoint{}, errors.New("private route or mapping changed")
	}
	origin, worker, denied := (fleet.Constraints{}).ProbeRoute(current)
	if len(denied) != 0 {
		return Endpoint{}, Endpoint{}, errors.New(denied[0].Summary)
	}
	a, err := snapshot.endpoint(origin)
	if err != nil {
		return Endpoint{}, Endpoint{}, err
	}
	b, err := snapshot.endpoint(worker)
	return a, b, err
}

func (snapshot Snapshot) endpoint(host fleet.Authority) (Endpoint, error) {
	for _, ep := range snapshot.Installation.Endpoints {
		if SameBinding(ep.Host, host) && ep.Channel != nil && ep.MaxAge > 0 && (!ep.Node || host.LaunchedClass == "") {
			if peer, ok := ep.Channel.Peer(); ok && SameBinding(host, peer) {
				return ep, nil
			}
		}
	}
	return Endpoint{}, errors.New("no authenticated connection for private binding")
}

// Observer uses only the authorized channel and its installed tool pins.
func (ep Endpoint) Observer(now func() time.Time) Remote {
	policy := ProbePolicy{Now: now, MaxAge: ep.MaxAge, Tools: ep.Tools}
	if ep.Node {
		return policy.Node(ep.Channel)
	}
	return policy.SSH(ep.Channel)
}

// Ready requires both node support (when applicable) and authenticated owner
// support. Agentless SSH has no node; it never borrows another node's receipt.
func (p Production) Ready(ctx context.Context, candidate fleet.Candidate) (Snapshot, fleet.Peer, error) {
	snapshot, err := p.Read(ctx, candidate.RequestID)
	if err != nil {
		return Snapshot{}, fleet.Peer{}, err
	}
	peer, err := p.owner(ctx, snapshot, candidate)
	if err != nil {
		return Snapshot{}, fleet.Peer{}, err
	}
	fresh, err := p.Read(ctx, candidate.RequestID)
	if err != nil {
		return Snapshot{}, fleet.Peer{}, err
	}
	if _, _, err = fresh.Authorized(candidate); err != nil {
		return Snapshot{}, fleet.Peer{}, err
	}
	peer.AsOf = p.Now()
	if !(fleet.Active{}).Negotiate(peer, fleet.Version).Executable {
		return Snapshot{}, fleet.Peer{}, errors.New("owner readiness expired")
	}
	return fresh, peer, nil
}

func (p Production) owner(ctx context.Context, snapshot Snapshot, candidate fleet.Candidate) (fleet.Peer, error) {
	origin, ep, err := snapshot.Authorized(candidate)
	if err != nil {
		return fleet.Peer{}, err
	}
	if ep.Local && !SameBinding(origin.Host, ep.Host) {
		return fleet.Peer{}, errors.New("local owner is not the origin")
	}
	if policyErr := ep.checkPolicy(snapshot.Installation, snapshot.Routes[candidate.RouteID]); policyErr != nil {
		return fleet.Peer{}, policyErr
	}
	receipt, readErr := p.nodeReceipt(ctx, ep)
	if readErr != nil {
		return fleet.Peer{}, readErr
	}
	if _, _, err = snapshot.Authorized(candidate); err != nil {
		return fleet.Peer{}, err
	}
	status, err := ep.Channel.Owner(ctx)
	if err != nil || !SameBinding(status.Authority, ep.Host) {
		return fleet.Peer{}, errors.New("unauthenticated destination owner")
	}
	pins := snapshot.Installation.Pins
	pins.Helper = ep.Helper
	if ep.Node && receipt.ValidUntil.Before(status.Peer.Freshness.ValidUntil) {
		status.Peer.Freshness.ValidUntil = receipt.ValidUntil
	}
	status.Peer.AsOf = p.Now()
	if err = pins.Check(status, status.Peer.AsOf, fleettransport.ProtocolVersion); err != nil {
		return fleet.Peer{}, fmt.Errorf("owner readiness: %w", err)
	}
	if _, _, err = snapshot.Authorized(candidate); err != nil {
		return fleet.Peer{}, err
	}
	return status.Peer, nil
}

func (ep Endpoint) checkPolicy(installation Installation, candidate fleet.Candidate) error {
	profile := candidate.Profile
	if ep.Policy.AllowSource == nil {
		return errors.New("missing source authority")
	}
	for _, device := range candidate.DeviceIDs {
		if len(ep.Policy.Devices[device]) == 0 {
			return errors.New("missing device mapping")
		}
	}
	if ep.Local == (ep.SSHHost != "") || ep.Local && ep.Host.LaunchedClass != "" {
		return errors.New("missing or ambiguous private transport")
	}
	for _, pin := range []*fleetv1.FleetComponent{ep.Helper, installation.Pins.Runner, installation.Pins.Capabilities, installation.Pins.Policy} {
		if !validDigest(pin.GetSha256()) || pin.GetVersion() == "" {
			return errors.New("missing private component pin")
		}
	}
	tool := ep.Policy.Tool
	if tool.Entry != profile.Toolchain.Entry || tool.LockSHA256 != profile.Toolchain.LockSHA256 ||
		!ep.toolReady() ||
		!proto.Equal(tool.Runner, installation.Pins.Runner) {
		return errors.New("private toolchain unavailable")
	}
	return ep.checkOutputs(installation.Outputs)
}

func (ep Endpoint) checkOutputs(outputs fleet.Outputs) error {
	limit := ep.Policy.Outputs
	if limit.Return != outputs.Return || limit.Dump != outputs.Dump ||
		limit.MaxBytes != outputs.MaxBytes ||
		!slices.Equal(limit.Paths, outputs.Paths) {
		return errors.New("private output policy changed")
	}
	return nil
}

// An alias cannot turn the controller into a worker.
func (installation Installation) controllerIdentity(controller string, host fleet.Authority) bool {
	return slices.ContainsFunc(installation.Endpoints, func(ep Endpoint) bool {
		return (ep.Host.Name == controller || ep.Host.Controller) &&
			ep.Host.Machine.GetMachineId() == host.Machine.GetMachineId()
	})
}

func (installation Installation) originProfile() (fleet.Profile, error) {
	pins := installation.Request.Pins
	if !installation.Request.OriginOnly ||
		pins.GetSource() != fleetv1.FleetSource_FLEET_SOURCE_LEGACY_ORIGIN_ONLY ||
		!slices.Equal(installation.Request.Argv, installation.OriginProfile.Argv) ||
		pins.GetDeclarationVersion() != 0 ||
		installation.OriginProfile.Locality != fleet.LocalityOrigin {
		return fleet.Profile{}, errors.New("missing origin-only installation")
	}
	return installation.OriginProfile, nil
}

func (installation Installation) configured(inv fleet.Inventory, route Path) bool {
	if !slices.Contains(inv.Routes, route.Reach) {
		return false
	}
	return slices.ContainsFunc(installation.Endpoints, func(ep Endpoint) bool {
		return proto.Equal(ep.Host.Machine, route.Reach.Destination) &&
			(ep.Local || ep.SSHHost == strings.ReplaceAll(route.Address, "{name}", ep.Host.Name))
	})
}

func (p Production) nodeReceipt(ctx context.Context, ep Endpoint) (fleet.Freshness, error) {
	if !ep.Node {
		return fleet.Freshness{}, nil
	}
	if p.Heartbeat == nil {
		return fleet.Freshness{}, errors.New("node advertisement unavailable")
	}
	beat, err := p.Heartbeat(ctx, ep.Host.Name)
	if err != nil {
		return fleet.Freshness{}, errors.New("node advertisement unavailable")
	}
	beat.AsOf = p.Now()
	if result := (fleet.Active{}).Negotiate(beat, fleet.Version); !result.Executable {
		return fleet.Freshness{}, errors.New(result.Findings[0].Summary)
	}
	return beat.Freshness, nil
}

// Do not list a launcher on behalf of a fixed-only request. Missing or
// uncertain provider facts leave just that class unavailable.
func (p Production) spotFacts(
	ctx context.Context,
	classes []hosts.Class,
	req *fleetv1.FleetRequest,
	profile fleet.Profile,
	trust *Trust,
	facts *fleet.Facts,
) {
	if p.Spot == nil {
		return
	}
	for _, class := range classes {
		if !class.Launched() || !slices.ContainsFunc(trust.Routes, func(reach fleet.Reach) bool {
			return reach.Route.Class == class.Name && proto.Equal(req.Origin, reach.Origin) &&
				slices.Contains(profile.Routes, reach.Route)
		}) {
			continue
		}
		provider, budget, ok := p.Spot(ctx, class)
		if !ok {
			continue
		}
		if trust.BudgetsUSD == nil {
			trust.BudgetsUSD = make(map[string]float64)
		}
		trust.BudgetsUSD[class.Name] = budget
		facts.Providers = append(facts.Providers, provider)
	}
}

func (ep Endpoint) toolReady() bool {
	if ep.Policy.Cold {
		return validDigest(ep.Policy.BuildInput)
	}
	return validDigest(ep.Policy.Tool.ClosureSHA256)
}

func (installation Installation) preparation() fleet.Diagnostic {
	var finding fleet.Diagnostic
	for _, ep := range installation.Endpoints {
		if !ep.Policy.Cold {
			continue
		}
		if ep.toolReady() {
			return fleet.Diagnostic{
				Code:    "cold",
				Field:   "toolchain",
				Summary: "A grant on a ready fixed builder authorizes cold preparation followed by verified execution.",
			}
		}
		finding = fleet.Diagnostic{
			Code:    "unavailable",
			Field:   "toolchain",
			Summary: "No authenticated fixed builder can prepare this locked toolchain.",
		}
	}
	return finding
}

// InstalledTools measures the system inventory on the same machine and boot
// as the protected installation. A tool digest grants no project access.
func (p ProbePolicy) InstalledTools(
	ctx context.Context,
	facts InstallationFacts,
	read func(context.Context, hostexec.CommandCall) ([]byte, error),
) ([]ToolPin, error) {
	raw, err := read(ctx, probeCall(inventoryMode))
	var data report
	if err != nil || json.Unmarshal(raw, &data) != nil || strings.TrimSpace(data.Machine) != facts.Machine ||
		strings.TrimSpace(data.Boot) != facts.Boot ||
		data.Sample == "" {
		return nil, errors.New("changed installation tool inventory")
	}
	now, observed := p.Now(), time.Unix(0, data.Observed)
	if now.Before(observed) || !now.Before(observed.Add(p.MaxAge)) || !now.Before(facts.ValidUntil) {
		return nil, errors.New("stale installation tool inventory")
	}
	var result []ToolPin
	for _, name := range slices.Sorted(maps.Keys(data.Tools)) {
		if name == "" || !validDigest(data.Tools[name]) {
			return nil, errors.New("invalid installation tool")
		}
		result = append(result, ToolPin{Name: name, SHA256: data.Tools[name]})
	}
	return result, nil
}
