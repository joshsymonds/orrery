package enginehost

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// EstimatedStarter is an optional extension of CommandRunner. Never fall back to Start
// after receiving an explicit estimate, even a partial or all-zero estimate.
type EstimatedStarter interface {
	StartEstimated(ctx context.Context, caller string, argv []string, limit time.Duration, dir string,
		estimate *fleetv1.FleetDimensions) (*v1.RunCommandResponse, error)
}

// SignalScope is verified server state, never decoded from selectors or a cursor.
type SignalScope struct {
	Session, Role, Project string
	Fleet                  bool
}

// SignalRead returns only redacted data within the verified scope. Stale snapshot
// bindings return FailedPrecondition; denied selectors return PermissionDenied.
type SignalRead[Q, R any] func(context.Context, SignalScope, *Q) (*R, error)

// SignalAccess keeps the legacy MachineReader unchanged. Resolve must authenticate
// the session or pane against current server state on every call including continuations.
type SignalAccess struct {
	Resolve   func(context.Context, store.EpicCaller) (SignalScope, error)
	Board     SignalRead[v1.WardenBoardRequest, v1.WardenBoardResponse]
	Estimates SignalRead[v1.RunEstimatesRequest, v1.RunEstimatesResponse]
	Now       SignalRead[v1.MachineNowRequest, v1.MachineNowResponse]
	History   SignalRead[v1.MachineHistoryRequest, v1.MachineHistoryResponse]
	Metrics   SignalRead[v1.CommandMetricsRequest, v1.CommandMetricsResponse]
}

// JudgeEvidence joins the complete cut with the evidence shared by fleet, host and watchdog.
type JudgeEvidence struct {
	Snapshot           grants.SignalSnapshot
	Focus              *v1.WardenBoardRequest
	Guidance, Outcomes []*v1.SignalDetail
	Pulses             map[string]*v1.RunPulse
	Feedback           map[string][]*fleetv1.FleetFeedback
}

// JudgePreview carries bounded rows, totals, omissions and the next scoped call.
type JudgePreview struct {
	Board *v1.WardenBoardResponse
	Next  *v1.WardenBoardRequest
}

// PreviewBuilder projects one authorized view without changing the broker cut.
type PreviewBuilder interface {
	Preview(context.Context, SignalScope, JudgeEvidence) (JudgePreview, error)
}

// ClosedPreview is the default until a redacting builder is supplied.
type ClosedPreview struct{}

// Preview never exposes raw judge evidence.
func (ClosedPreview) Preview(context.Context, SignalScope, JudgeEvidence) (JudgePreview, error) {
	return JudgePreview{}, fleet.ErrSignalsUnavailable
}

func scopedRead[Q, R any](ctx context.Context, service *machineService, req *connect.Request[Q], tool string,
	read SignalRead[Q, R]) (*connect.Response[R], error) {
	if err := service.ready(); err != nil {
		return nil, err
	}
	if read == nil {
		return nil, refuseEpic(connect.CodeUnimplemented, tool+" detail unavailable")
	}
	caller, ok := CallerOf(req.Header())
	if !ok || service.signals.Resolve == nil {
		return nil, refuseEpic(connect.CodePermissionDenied, "signal access denied")
	}
	scope, err := service.signals.Resolve(ctx, caller)
	if err != nil || scope.Session == "" || (!scope.Fleet && scope.Project == "") {
		return nil, refuseEpic(connect.CodePermissionDenied, "signal access denied")
	}
	msg, err := read(ctx, scope, req.Msg)
	if err != nil {
		return nil, signalReadError(err, tool)
	}
	if msg == nil {
		return nil, refuseEpic(connect.CodeUnavailable, tool+" unavailable")
	}
	return connect.NewResponse(msg), nil
}

// A source error may include raw command text or a repository path. Only
// disclose the three public refusal categories, never the underlying message.
func signalReadError(err error, tool string) error {
	code := connect.CodeOf(err)
	if code == connect.CodePermissionDenied {
		return signalDenied()
	}
	if code == connect.CodeFailedPrecondition {
		return signalStale()
	}
	if code == connect.CodeInvalidArgument {
		return signalInvalid()
	}
	return refuseEpic(connect.CodeUnavailable, tool+" unavailable")
}

func (s *machineService) WardenBoard(ctx context.Context, req *connect.Request[v1.WardenBoardRequest]) (
	*connect.Response[v1.WardenBoardResponse], error) {
	return scopedRead(ctx, s, req, "warden_board", s.signals.Board)
}

func (s *machineService) RunEstimates(ctx context.Context, req *connect.Request[v1.RunEstimatesRequest]) (
	*connect.Response[v1.RunEstimatesResponse], error) {
	return scopedRead(ctx, s, req, "run_estimates", s.signals.Estimates)
}

// SignalAccess connects every machine tool (including the original unpaged forms)
// to the same read model. Caller headers are lookup keys, not role or project assertions.
func (r *MachineReads) SignalAccess(st *store.Store) SignalAccess {
	reader := *r
	reader.signer = signalSigner(rand.Text())
	history := EstimateAccess(st, r.Now)
	return SignalAccess{
		Resolve: func(ctx context.Context, caller store.EpicCaller) (SignalScope, error) {
			return resolveSignal(ctx, st, caller)
		},
		Board:   reader.wardenBoard,
		Now:     reader.signalNow,
		History: reader.signalHistory,
		Metrics: func(ctx context.Context, scope SignalScope, q *v1.CommandMetricsRequest) (*v1.CommandMetricsResponse, error) {
			if q.GetPart() == "writer" {
				return writerMetrics(ctx, st, scope, q)
			}
			return reader.signalMetrics(ctx, scope, q)
		},
		Estimates: func(ctx context.Context, scope SignalScope, query *v1.RunEstimatesRequest) (*v1.RunEstimatesResponse, error) {
			if commandWindowRequested(query) {
				return commandWindow(ctx, st, scope, query)
			}
			// Board links and fleet-wide reads share the board generation. Explicit
			// requester and comparison pages use the completed-attempt index.
			if query.Scope == "" && (scope.Fleet || query.Request != "" || query.Grant != "") {
				return reader.signalEstimates(ctx, scope, query)
			}
			requester, err := history.Resolve(ctx, store.EpicCaller{Session: scope.Session})
			if err != nil {
				return nil, signalDenied()
			}
			return history.Estimates(ctx, requester, query)
		},
	}
}

func resolveSignal(ctx context.Context, st *store.Store, caller store.EpicCaller) (SignalScope, error) {
	id, ok, err := st.CallerSession(ctx, caller)
	if err != nil || !ok {
		return SignalScope{}, signalDenied()
	}
	session, err := st.SignalSession(ctx, id)
	if err != nil || !turnRunning(session) || session.Held {
		return SignalScope{}, signalDenied()
	}
	scope := SignalScope{Session: id, Project: session.Dir}
	if session.Kind != store.KindStep {
		return scope, nil
	}
	step, err := st.Step(ctx, id)
	if err != nil || !step.Ended.IsZero() || step.End != "" {
		return SignalScope{}, signalDenied()
	}
	scope.Role = step.Role
	scope.Fleet = step.Role == fleetWardenStepRole || step.Role == wardenStepRole
	scope.Project = step.Workspace
	if step.Epic != "" {
		scope.Project, err = st.LedgerRepository(ctx, step.Epic)
		if err != nil {
			return SignalScope{}, signalDenied()
		}
	}
	return scope, nil
}

func (s SignalScope) allows(project string) bool {
	return s.Fleet || project != "" && project == s.Project || s.Session != "" && project == "session:"+s.Session
}

type signalView struct {
	scope   SignalScope
	page    signalPage
	cut     grants.SignalSnapshot
	rows    []*signalRow
	byGrant map[string]*signalRow // live or latest attempt for grant-only reads
	prior   map[string][]*signalRow
}

type signalRow struct {
	entry                       *v1.WardenEntry
	earlier                     bool // not the target of current grant-level data
	request                     *fleetv1.FleetRequest
	destination                 *fleetv1.FleetMachine
	source                      GuidanceSource
	argv                        []string
	workspace, epic, task, kind string
	details                     []*v1.SignalDetail
}

func (r *MachineReads) view(ctx context.Context, scope SignalScope, query proto.Message) (*signalView, error) {
	broker, ok := r.Broker.(grants.SnapshotSource)
	if !ok {
		return nil, fleet.ErrSignalsUnavailable
	}
	cut, err := broker.SignalSnapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("read broker: %w", err)
	}
	var work []store.SignalWork
	if source, found := r.Store.(interface {
		SignalWorkload(context.Context) ([]store.SignalWork, error)
	}); found {
		work, err = source.SignalWorkload(ctx)
		if err != nil {
			return nil, fmt.Errorf("read workload: %w", err)
		}
	}
	at := cut.At
	cut.At = time.Time{}
	gen, err := r.signer.seal(cut, work)
	cut.At = at
	if err != nil {
		return nil, err
	}
	page, err := r.signer.beginPage(scope, cut.At, gen, query)
	if err != nil {
		return nil, err
	}
	view := &signalView{
		scope: scope, page: page, cut: cut,
		byGrant: map[string]*signalRow{},
		prior:   map[string][]*signalRow{},
	}
	if joinErr := view.join(work); joinErr != nil {
		return nil, joinErr
	}
	return view, nil
}
