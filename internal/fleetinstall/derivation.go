package fleetinstall

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// ServiceIdentity pins a fixed machine and protocol or an independently
// verified SSH principal and process. Revision rotates with deployment or authorization changes.
type ServiceIdentity struct {
	Principal, Process, Revision string
	Protocol                     string `json:"protocol,omitempty"`
}

func (s ServiceIdentity) valid(node bool) bool {
	if node {
		return s.Fixed(FixedOwner)
	}
	if s.Protocol != "" {
		return false
	}
	return s.Principal != "" && s.Process != "" && s.Revision != ""
}

// EndpointSource reads deployment pins independently of live authentication.
// The selector names an already authorized endpoint, never a dial address.
type EndpointSource func(context.Context, string) (fleetinventory.Endpoint, ServiceIdentity, error)

// ServeExchanges supplies fresh worker-authenticated streams on existing reach
// to JournalController.ServeOwnerRead until service cancellation.
type ServeExchanges func(
	context.Context, ServiceIdentity, func(context.Context, fleettransport.EvidenceStream) error,
) error

// OpenController authenticates the configured controller service on
// existing reach. The link and all exchanges end on service cancellation.
type OpenController func(context.Context, ServiceIdentity) (ControllerLink, error)

// Measurement reads the private deployment independently of the probe. Sample
// remeasures the live machine, boot, authorized devices and runtime at use.
type Measurement interface {
	Installed(context.Context) (fleet.Authority, fleet.ExecutionPins, error)
	Sample(context.Context) (fleettransport.WorkerIdentity, error)
}

// LocalServices has no controller policy input. Site enforces destination
// restrictions even for a valid controller grant.
type LocalServices struct {
	Root       string
	Clock      clock.Clock
	Site       fleettransport.Authority
	Controller ControllerLink
	Probe      fleetinventory.Connection
	Measure    Measurement
}

// Worker checks wiring only. Recover separately under the service lifetime.
func (s LocalServices) Worker() (WorkerInstallation, error) {
	if s.Root == "" || Missing(s.Clock) || Missing(s.Site) || Missing(s.Controller) ||
		Missing(s.Probe) || Missing(s.Measure) {
		return WorkerInstallation{}, errors.New("incomplete destination services")
	}
	return WorkerInstallation{
		Root: s.Root, Controller: s.Controller, Probe: s.Probe, Installed: s.Measure.Installed,
		Authority: fleettransport.DestinationAuthority{Clock: s.Clock, Site: s.Site, Sample: s.Measure.Sample},
	}, nil
}

// Runtime is verified against the installed release, never the received image.
type Runtime struct {
	Commit, Helper, Provisioner string
	Pins                        fleet.ExecutionPins
}

// VerifyRuntime resolves expected components from independent release evidence.
type VerifyRuntime func(context.Context, string) (Runtime, error)

// LockedExport is private to the build service. Delivery returns a destination
// ToolConfig with independently verified pins and destination-local paths.
type LockedExport struct {
	Revision string
	Tool     fleettransport.ToolConfig
}

// Exports prepares from immutable authorized inputs. Deliver must reauthorize
// disclosure against the current grant before moving any bytes.
type Exports interface {
	Prepare(context.Context, fleet.Binding, Runtime, fleettransport.Policy) (LockedExport, error)
	Deliver(
		context.Context, fleettransport.Execution, fleettransport.Access, LockedExport,
	) (fleettransport.ToolConfig, error)
}

// RouteBinding joins independently read deployment and authenticated service
// identities. Endpoint.Channel owns both status and bootstrap for this route.
type RouteBinding struct {
	Endpoint fleetinventory.Endpoint
	Expected ServiceIdentity
	// Authenticate checks the current connection and service behind Endpoint.Channel.
	Authenticate func() (ServiceIdentity, bool)
	Pins         fleet.ExecutionPins
}

// ResolveRoute rechecks the full fence against current intent, grant, endpoint
// and release on every operation, including cleanup and reconnect.
type ResolveRoute func(context.Context, *wire.Fence) (RouteBinding, error)

// Routes implements both executor ports without retaining a last-used owner.
type Routes struct {
	resolve ResolveRoute
	now     func() time.Time
}

// NewRoutes is passive. The zero value refuses all operations.
func NewRoutes(resolve ResolveRoute, now func() time.Time) (*Routes, error) {
	if resolve == nil || now == nil {
		return nil, errors.New("missing route authority")
	}
	return &Routes{resolve, now}, nil
}

type custody interface {
	fleetinventory.Channel
	fleettransport.Busy
}

func (b RouteBinding) connected() bool {
	identity, authenticated := b.Authenticate()
	peer, live := b.Endpoint.Channel.Peer()
	return authenticated && identity == b.Expected && live && fleetinventory.SameBinding(b.Endpoint.Host, peer)
}

func (b RouteBinding) matches(fence *wire.Fence) bool {
	ep := b.Endpoint
	_, busy := ep.Channel.(custody)
	_, local := ep.Channel.(Owner)
	return busy && !Missing(ep.Channel) && (!ep.Local || local) && b.Expected.valid(ep.Node) && b.Authenticate != nil &&
		proto.Equal(ep.Host.Machine, fence.GetMachine()) && proto.Equal(ep.Helper, b.Pins.Helper) &&
		ep.Local == (ep.SSHHost == "") && (ep.Host.LaunchedClass == "" || !ep.Node && !ep.Local)
}

func (b RouteBinding) check(ctx context.Context, fence *wire.Fence, now func() time.Time) error {
	if !b.matches(fence) {
		return errors.New("inconsistent route provenance")
	}
	if !b.connected() {
		return errors.New("route peer unavailable")
	}
	status, err := b.Endpoint.Channel.Owner(ctx)
	if err != nil || !b.connected() || !fleetinventory.SameBinding(b.Endpoint.Host, status.Authority) {
		return errors.New("route owner changed")
	}
	if err = b.Pins.Check(status, now(), fleettransport.ProtocolVersion); err != nil {
		return fmt.Errorf("route owner: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return fmt.Errorf("read route: %w", err)
	}
	return nil
}

// Current exposes only a recovered, authenticated route.
func (r *Routes) Current(ctx context.Context, fence *wire.Fence) (fleetinventory.Endpoint, error) {
	if r == nil || r.resolve == nil || r.now == nil || ctx.Err() != nil || fence.GetMachine() == nil {
		return fleetinventory.Endpoint{}, errors.New("route unavailable")
	}
	binding, err := r.resolve(ctx, fence)
	if err != nil {
		return fleetinventory.Endpoint{}, fmt.Errorf("resolve route: %w", err)
	}
	if checkErr := binding.check(ctx, fence, r.now); checkErr != nil {
		return fleetinventory.Endpoint{}, checkErr
	}
	return binding.Endpoint, nil
}

// ConnectOwner hands off local descriptors only. SSH uses the sealed helper.
func (r *Routes) ConnectOwner(ctx context.Context, call fleettransport.OwnerConnection) (*os.File, error) {
	ep, err := r.Current(ctx, call.Fence)
	if err != nil {
		return nil, err
	}
	owner, ok := ep.Channel.(Owner)
	if !ok || !ep.Local || !call.Endpoint.Local || call.Endpoint.SSHHost != "" ||
		!fleetinventory.SameBinding(ep.Host, call.Endpoint.Worker) ||
		!proto.Equal(ep.Helper, call.Endpoint.Helper) || !fleettransport.MatchesGrant(call.Fence, call.Grant) {
		return nil, errors.New("invalid local handoff")
	}
	file, err := owner.ConnectOwner(ctx, call)
	if err != nil {
		return nil, fmt.Errorf("owner handoff: %w", err)
	}
	if file == nil {
		return nil, errors.New("missing owner descriptor")
	}
	return file, nil
}

// Acquire delegates to the exact destination marker store.
func (r *Routes) Acquire(ctx context.Context, fence *wire.Fence, id string) error {
	ep, err := r.Current(ctx, fence)
	if err != nil {
		return err
	}
	busy, ok := ep.Channel.(fleettransport.Busy)
	if !ok {
		return errors.New("missing bootstrap custody")
	}
	if err = busy.Acquire(ctx, fence, id); err != nil {
		return fmt.Errorf("acquire bootstrap: %w", err)
	}
	return nil
}

// Release delegates receipt verification to the same recovered owner.
func (r *Routes) Release(ctx context.Context, fence *wire.Fence, id string) error {
	ep, err := r.Current(ctx, fence)
	if err != nil {
		return err
	}
	busy, ok := ep.Channel.(fleettransport.Busy)
	if !ok {
		return errors.New("missing bootstrap custody")
	}
	if err = busy.Release(ctx, fence, id); err != nil {
		return fmt.Errorf("release bootstrap: %w", err)
	}
	return nil
}
