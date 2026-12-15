package enginehost

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// Only NewHandler mounts these. Enabling reads never enables control.
func mountFleetProof(mux *http.ServeMux, cfg ServeConfig) {
	control, receipts := cfg.FleetProofControl, cfg.FleetReceipts
	if control == nil {
		control = unavailableFleetProof{}
	}
	if receipts == nil {
		receipts = unavailableFleetProof{}
	}
	mux.Handle(enginev1connect.NewFleetProofControlHandler(control, cfg.Options...))
	mux.Handle(enginev1connect.NewFleetReceiptsHandler(receipts, cfg.Options...))
}

// ProofControl is for the authenticated controller session only. It has no
// step or command client. Never reflect arbitrary adapter errors into an RPC.
type ProofControl struct {
	Controller *ProofController
	Runner     fleetproof.Runner
}

// ExerciseFleet uses only the session's context, never request headers, to
// resolve authority. All work adapters share the same controller and queue.
func (service ProofControl) ExerciseFleet(ctx context.Context, req *connect.Request[v1.ExerciseFleetRequest]) (
	*connect.Response[v1.ExerciseFleetResponse], error,
) {
	if service.Controller == nil {
		return nil, refuseFleet(connect.CodeUnavailable, "fleet exercise control unavailable")
	}
	runner := service.Runner
	runner.Operator, runner.Admission, runner.Observer, runner.Disposable = service.Controller, service.Controller, service.Controller, service.Controller
	runner.QueueID, runner.Program, runner.Now = service.Controller.QueueID, service.Controller.Program, service.Controller.Now
	result, err := runner.Exercise(ctx, req.Msg)
	switch {
	case err == nil:
		return connect.NewResponse(result), nil
	case errors.Is(err, errProofDenied):
		return nil, refuseFleet(connect.CodePermissionDenied, errProofDenied.Error())
	case errors.Is(err, fleetproof.ErrConflict):
		return nil, refuseFleet(connect.CodeAlreadyExists, fleetproof.ErrConflict.Error())
	case errors.Is(err, fleetproof.ErrScenario):
		return nil, refuseFleet(connect.CodeFailedPrecondition, fleetproof.ErrScenario.Error())
	case errors.Is(err, fleetproof.ErrUnpublished):
		return nil, refuseFleet(connect.CodeAborted, fleetproof.ErrUnpublished.Error())
	case errors.Is(err, errProofProtocol):
		return nil, refuseFleet(connect.CodeFailedPrecondition, errProofProtocol.Error())
	case errors.Is(err, errProofSafety):
		return nil, refuseFleet(connect.CodeFailedPrecondition, errProofSafety.Error())
	case errors.Is(err, errProofRoute):
		return nil, refuseFleet(connect.CodeFailedPrecondition, errProofRoute.Error())
	default:
		return nil, refuseFleet(connect.CodeUnavailable, fleetproof.ErrUnavailable.Error())
	}
}

type unavailableFleetProof struct{}

func (unavailableFleetProof) ExerciseFleet(context.Context, *connect.Request[v1.ExerciseFleetRequest]) (
	*connect.Response[v1.ExerciseFleetResponse], error,
) {
	return nil, refuseFleet(connect.CodeUnavailable, "fleet exercise control unavailable")
}

func (unavailableFleetProof) GetFleetReceipt(context.Context, *connect.Request[v1.GetFleetReceiptRequest]) (
	*connect.Response[v1.GetFleetReceiptResponse], error,
) {
	return nil, refuseFleet(connect.CodeUnavailable, "fleet receipt reader unavailable")
}

// FleetExecution is the ordinary pool controller used by CommandRuns at cutover.
// There is deliberately no separate proof queue, command client or fallback.
// ProofAuthority checks the kernel peer against current operator/session and
// grant accounting (including ancestors/holders), not an RPC-supplied PID.
// OpenProof resolves installed bindings and opens a buffered observation cursor
// before admission. It must not start work or acquire a grant.
type FleetExecution interface {
	PoolCommands
	ProofQueue
	fleet.Negotiator
	fleet.Binder
	ProofAuthority(context.Context, int) (ProofCaller, error)
	OpenProof(context.Context, *v1.FleetScenarioRef, string) (ProofSession, error)
}

// ProofSession is scoped to one call. The deployment and all observation
// readers are independent of Scenario; Next advances a consistent snapshot.
type ProofSession struct {
	Scenario   fleetproof.Scenario
	Program    fleetproof.Program
	QueueID    string
	AliasKey   [32]byte
	Deployment fleetproof.Deployment
	Sealer     fleetproof.Sealer
	Sources    ProofSources
	Order      ProofOrder
	Loss       ProofLossOperator
	Next       func(context.Context, string) (bool, error)
}

type proofPeerKey struct{}

func sessionPeerContext(ctx context.Context, conn net.Conn) context.Context {
	ctx = publicPeerContext(ctx, conn)
	if pid := hostexec.LocalPeerPID(conn); pid > 0 {
		peer, _ := proofProcess(pid)
		return context.WithValue(ctx, proofPeerKey{}, ProofProcess{PID: pid, Start: peer.Start})
	}
	return ctx
}

func proofPID(ctx context.Context) int {
	if peer, ok := ctx.Value(proofPeerKey{}).(ProofProcess); ok {
		return peer.PID
	}
	return 0
}

// InstallSessionProof refuses a command port from another controller even
// when it happens to have a compatible deployment or scenario handle.
func InstallSessionProof(cfg *ServeConfig, st *store.Store, stateDir string) {
	if commands, ok := cfg.CommandRuns.(*CommandRuns); ok && commands != nil {
		ingress := ingressOf(commands.cfg.Pools)
		if commands.cfg.Store != st ||
			(ingress != nil && ingress.proof != nil && ingress.proof.ports.StateDir != stateDir) {
			cfg.FleetProofControl, cfg.FleetReceipts = unavailableFleetProof{}, unavailableFleetProof{}
			return
		}
	}
	InstallFleetProof(cfg, filepath.Join(stateDir, "fleet-proof"))
}

// InstallFleetProof binds the session services to the very same command
// controller and durable journal the daemon uses for ordinary work.
func InstallFleetProof(cfg *ServeConfig, dir string) {
	reader := fleetproof.ReceiptReader{StateDir: dir}
	cfg.FleetReceipts = FleetReceiptService{Reader: reader, Authorize: func(ctx context.Context, id string) bool {
		return proofPID(ctx) > 0 && fleetproof.ValidReceiptID(id)
	}}
	control := installedProof{reader: reader}
	if commands, ok := cfg.CommandRuns.(*CommandRuns); ok && commands != nil && commands.cfg.Store != nil {
		control.journal = commands.cfg.Store
		control.now = commands.cfg.Now
		if execution, active := commands.cfg.Pools.(FleetExecution); active {
			control.execution = execution
		}
	}
	cfg.FleetProofControl = control
}

type installedProof struct {
	execution FleetExecution
	journal   fleet.Journal
	now       func() time.Time
	reader    fleetproof.ReceiptReader
}

func (service installedProof) caller(ctx context.Context) (ProofCaller, error) {
	pid := proofPID(ctx)
	if pid == 0 {
		return ProofCaller{}, errProofDenied
	}
	caller, err := service.execution.ProofAuthority(ctx, pid)
	if err != nil || !caller.LocalOperator || !caller.OutsideWork {
		return ProofCaller{}, errProofDenied
	}
	return caller, nil
}

func (service installedProof) ExerciseFleet(
	ctx context.Context,
	req *connect.Request[v1.ExerciseFleetRequest],
) (*connect.Response[v1.ExerciseFleetResponse], error) {
	if service.execution == nil || service.journal == nil {
		return nil, refuseFleet(
			connect.CodeUnavailable,
			"fleet cutover required: ordinary Warden admission and durable journal unavailable",
		)
	}
	if _, err := service.caller(ctx); err != nil {
		return nil, refuseFleet(connect.CodePermissionDenied, errProofDenied.Error())
	}
	if !fleetproof.ValidExercise(req.Msg) || !fleetproof.ValidReceiptID(req.Msg.ExerciseId) ||
		!fleetproof.ValidReceiptID(req.Msg.Scenario.ScenarioId) {
		return nil, refuseFleet(connect.CodeInvalidArgument, "invalid fleet scenario or exercise ID")
	}
	session, err := service.execution.OpenProof(ctx, proto.CloneOf(req.Msg.Scenario), req.Msg.ExerciseId)
	if err != nil {
		return nil, refuseFleet(
			connect.CodeFailedPrecondition,
			"private installed scenario or observation cursor unavailable",
		)
	}
	if prerequisite := session.missing(ctx, req.Msg.ExerciseId); prerequisite != "" {
		return nil, refuseFleet(connect.CodeUnavailable, "fleet exercise requires "+prerequisite)
	}
	return service.drive(ctx, req, session)
}

func (service installedProof) drive(
	ctx context.Context,
	req *connect.Request[v1.ExerciseFleetRequest],
	session ProofSession,
) (*connect.Response[v1.ExerciseFleetResponse], error) {
	writer := fleetproof.ReceiptWriter{StateDir: service.reader.StateDir, AliasKey: session.AliasKey}
	deployed, err := service.reader.Current(ctx, req.Msg.Scenario)
	projected, projectErr := writer.RedactTuple(session.Scenario.Tuple)
	if err != nil || projectErr != nil || !proto.Equal(deployed, projected) {
		return nil, refuseFleet(connect.CodeFailedPrecondition, "missing or changed protected deployment pins")
	}
	if _, readErr := service.reader.Latest(ctx); readErr != nil && !errors.Is(readErr, fleetproof.ErrAbsent) {
		return nil, refuseFleet(connect.CodeFailedPrecondition, "repair protected receipt storage before exercise")
	}
	root, err := writer.OpenIntents()
	if err != nil {
		return nil, refuseFleet(connect.CodeUnavailable, "private controller proof state unavailable")
	}
	sealer := session.Sealer
	if sealer == nil {
		sealer = writer
	}
	control := ProofControl{Controller: &ProofController{
		Caller: service.caller,
		Installed: func(context.Context, *v1.FleetScenarioRef, string) (fleetproof.Scenario, error) {
			return session.Scenario, nil
		},
		Now:        service.now,
		Program:    session.Program,
		QueueID:    session.QueueID,
		Queue:      service.execution,
		Negotiator: service.execution,
		Journal:    service.journal,
		Sources:    session.Sources,
		Order:      session.Order,
		Loss:       session.Loss,
	}, Runner: fleetproof.Runner{
		Binder: service.execution, Deployment: session.Deployment, Sealer: sealer, State: root, Next: session.Next,
		Provenance: v1.ProofProvenance_PROOF_PROVENANCE_LIVE, Redact: projectRepositories,
	}}
	response, runErr := control.ExerciseFleet(ctx, req)
	if closeErr := root.Close(); closeErr != nil && runErr == nil {
		return nil, refuseFleet(connect.CodeAborted, fleetproof.ErrUnpublished.Error())
	}
	return response, runErr
}

func (session ProofSession) missing(ctx context.Context, id string) string {
	switch {
	case session.QueueID == "":
		return "active queue identity"
	case session.Loss == nil:
		return "fenced disposable loss authority"
	case session.Deployment == nil:
		return "independent deployment reader"
	case session.Next == nil:
		return "buffered observation cursor"
	case session.AliasKey == [32]byte{}:
		return "private receipt alias key"
	}
	return session.checkSnapshots(ctx, id)
}

func (session ProofSession) checkSnapshots(ctx context.Context, id string) string {
	seen := make(map[string]bool)
	for _, source := range session.Sources.readers() {
		if source.read == nil {
			return source.source.String() + " observations"
		}
		// Readers are durable snapshots, not consuming streams. Do not enqueue
		// against a disconnected source merely because it has a callback.
		facts, err := source.read(ctx, id)
		// A durable gap is itself evidence. Recovery must be able to
		// finish the incomplete receipt without reissuing work.
		if err != nil && !errors.Is(err, fleetproof.ErrSourceGap) {
			return "readable " + source.source.String() + " observations"
		}
		for _, fact := range facts {
			if fact.GetSource() != source.source || fact.GetProvenance() != v1.ProofProvenance_PROOF_PROVENANCE_LIVE {
				return "live " + source.source.String() + " observations"
			}
			if fact.ObservationId == "" || seen[fact.ObservationId] || !fact.Observed.IsValid() || fact.Fact == nil {
				return "unambiguous " + source.source.String() + " observations"
			}
			seen[fact.ObservationId] = true
		}
	}
	return ""
}

// The binder and runner have checked the repository on every key. Replace
// private paths with the installed project identities before Seal keys *all*
// joins once (including reproduction references), never twice.
func projectRepositories(ex *v1.FleetExercise) (*v1.FleetExercise, error) {
	projects := map[string]string{}
	for _, profile := range ex.Exercised.Profiles {
		projects[profile.WorkloadId] = profile.ProjectId
	}
	repositories := map[string]string{}
	for _, history := range ex.Histories {
		project := projects[history.WorkloadId]
		for _, key := range history.Keys {
			if old := repositories[key.Repository]; project == "" || old != "" && old != project {
				return nil, fleetproof.ErrScenario
			}
			repositories[key.Repository] = project
			key.Repository = project
		}
	}
	for _, history := range ex.Histories {
		if key := history.Reproduces; key != nil {
			key.Repository = repositories[key.Repository]
			if key.Repository == "" {
				return nil, fleetproof.ErrScenario
			}
		}
	}
	return ex, nil
}
