package enginehost

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// commandMetricsCount is how many runs CommandMetrics lists when the request gives no count, and commandMetricsMax is the
// most it lists whatever count the request gives.
const (
	commandMetricsCount = 20
	commandMetricsMax   = 100
)

// commandRef is the command CommandMetrics reads: the project it runs in, its argv, the key its runs are grouped by in that
// project, and the grant the request named, empty when it named an argv.
type commandRef struct {
	project string
	argv    []string
	key     string
	grant   string
}

// CommandMetrics answers how a command has run: its newest runs in the project it runs in, each with how it ended, what it
// used and the last ruling made on its grant while it ran. A request that names a grant reads that grant's command, live or
// ended, and also answers every ruling made on the grant. A request that names an argv and its project reads that command.
// It is refused as InvalidArgument when it names neither, and as NotFound when it names a grant no run is known under.
func (m *MachineReads) CommandMetrics(
	ctx context.Context,
	req *v1.CommandMetricsRequest,
) (*v1.CommandMetricsResponse, error) {
	command, err := m.commandOf(ctx, req)
	if err != nil {
		return nil, err
	}
	runs, err := m.Store.CommandRuns(ctx, command.project, command.key, commandCountOf(req.GetCount()))
	if err != nil {
		return nil, fmt.Errorf("runs of %s in %s: %w", command.key, command.project, err)
	}
	out := &v1.CommandMetricsResponse{Project: command.project, Argv: safeArgv(command.argv)}
	for _, run := range runs {
		message, messageErr := commandRunMessage(run)
		if messageErr != nil {
			return nil, messageErr
		}
		out.Runs = append(out.Runs, message)
	}
	if command.grant == "" {
		return out, nil
	}
	rulings, err := m.Store.RunRulings(ctx, command.grant)
	if err != nil {
		return nil, fmt.Errorf("rulings of grant %s: %w", command.grant, err)
	}
	for _, ruling := range rulings {
		out.Rulings = append(out.Rulings, rulingMessage(ruling))
	}
	return out, nil
}

// commandOf returns the command req names. A grant names the command the grant runs: a live grant's from the broker's
// granted runs, and an ended grant's from its newest recorded run. Without a grant, the command is the argv req gives with
// the project it runs in. The argv's key is taken with an empty workspace. Recorded runs keep the directory they ran in
// as their workspace (a gate's or a step's worktree), which an argv does not name, so the key replaces no path and only
// the commit ids the argv holds. A run whose argv names its own directory is found by its grant instead.
func (m *MachineReads) commandOf(ctx context.Context, req *v1.CommandMetricsRequest) (commandRef, error) {
	if grant := req.GetGrant(); grant != "" {
		return m.grantCommand(ctx, grant)
	}
	if len(req.GetArgv()) == 0 || req.GetProject() == "" {
		return commandRef{}, refuseEpic(connect.CodeInvalidArgument,
			"command_metrics needs a grant, or an argv with the project it runs in")
	}
	argv := req.GetArgv()
	return commandRef{project: req.GetProject(), argv: argv, key: store.CommandKey(argv, "")}, nil
}

// grantCommand returns the command grant runs. A granted run's command is keyed in its workspace as the run will be
// recorded. An ended grant's is the key its newest recorded run was recorded under. It is refused as NotFound when neither
// knows the grant.
func (m *MachineReads) grantCommand(ctx context.Context, grant string) (commandRef, error) {
	if run, ok := m.Broker.GrantedRun(grant); ok {
		return commandRef{
			project: run.Project, argv: run.Command, key: store.CommandKey(run.Command, run.Workspace), grant: grant,
		}, nil
	}
	recorded, ok, err := m.Store.GrantRun(ctx, grant)
	if err != nil {
		return commandRef{}, fmt.Errorf("run of grant %s: %w", grant, err)
	}
	if !ok {
		return commandRef{}, refuseEpic(connect.CodeNotFound, fmt.Sprintf(
			"grant %s is not known: command_metrics also takes an argv and a project", grant))
	}
	argv := recorded.Argv
	if len(argv) == 0 {
		argv = []string{recorded.Command}
	}
	return commandRef{project: recorded.Repository, argv: argv, key: recorded.CommandKey, grant: grant}, nil
}

// commandCountOf returns how many runs CommandMetrics lists for the count a request gives: commandMetricsCount when it
// gives none, and at most commandMetricsMax.
func commandCountOf(count int64) int {
	switch {
	case count <= 0:
		return commandMetricsCount
	case count > commandMetricsMax:
		return commandMetricsMax
	}
	return int(count)
}

// commandRunMessage returns run as a CommandRun. Its cores are its CPU time over its wall time, and are absent when either
// is unknown. Each optional value is absent when the run does not have it.
func commandRunMessage(run store.ProcessRun) (*v1.CommandRun, error) {
	out := &v1.CommandRun{
		StartedMs: unixMilliOf(run.Started), Kind: run.Kind, Host: run.Host, Machine: run.Machine,
		MachineInstance: run.MachineInstance, Grant: run.Grant, HowEnded: howEndedOf(run), RunUsec: run.RunUsec,
		HeldUsec: copyInt64(run.HeldUsec), LongestStallUsec: copyInt64(run.LongestStallUsec),
		Killed: optionalBool(run.Killed), Gpu: optionalFloat64(run.GPU), PeakVramBytes: copyInt64(run.PeakVRAMBytes),
		MachineLoadStart: optionalFloat64(run.MachineLoadStart), MachineLoadEnd: optionalFloat64(run.MachineLoadEnd),
	}
	if run.Exit != nil {
		exit, err := int32Of("exit", *run.Exit)
		if err != nil {
			return nil, err
		}
		out.Exit = &exit
	}
	if run.Cost != nil {
		cpu, peak := run.Cost.CPUUsec, run.Cost.PeakBytes
		out.CpuUsec, out.PeakBytes = &cpu, &peak
		if run.RunUsec > 0 {
			cores := float64(cpu) / float64(run.RunUsec)
			out.Cores = &cores
		}
	}
	if run.LastRuling != nil {
		out.LastRuling = rulingMessage(*run.LastRuling)
	}
	return out, nil
}

// howEndedOf returns how run ended: "running" when it has not ended, "killed" when it was killed, "passed" when it exited 0
// and "failed" when it exited otherwise. Its exit is carried by the run's own exit field. It is empty when the run recorded
// none of these, as an implementer's command does not.
func howEndedOf(run store.ProcessRun) string {
	switch {
	case run.Ended.IsZero():
		return "running"
	case run.Killed != nil && *run.Killed:
		return "killed"
	case run.Exit != nil && *run.Exit == 0:
		return "passed"
	case run.Exit != nil:
		return "failed"
	}
	return ""
}

// rulingMessage returns ruling as a RunRulingRecord.
func rulingMessage(ruling store.RunRuling) *v1.RunRulingRecord {
	return &v1.RunRulingRecord{
		AtMs: unixMilliOf(ruling.At), Epic: ruling.Epic, Task: ruling.Task, Who: ruling.Who, Woke: ruling.Woke,
		Choice: ruling.Choice, Reason: ruling.Reason, NextLookMs: unixMilliOf(ruling.NextLook),
	}
}

// copyInt64 returns a copy of v, nil when v is unset, so a run and the message it became share no pointer.
func copyInt64(v *int64) *int64 {
	if v == nil {
		return nil
	}
	out := *v
	return &out
}

func (m *MachineReads) signalMetrics(
	ctx context.Context,
	scope SignalScope,
	query *v1.CommandMetricsRequest,
) (*v1.CommandMetricsResponse, error) {
	view, err := m.view(ctx, scope, query)
	if err != nil {
		return nil, err
	}
	cmd, err := view.metricCommand(ctx, m, query)
	if err != nil {
		return nil, err
	}
	out := &v1.CommandMetricsResponse{Project: cmd.project, Argv: cmd.argv}
	if query.GetPart() == dumpPart || query.GetPart() == outcomePart {
		if detailErr := m.metricDetails(ctx, view.byGrant[cmd.grant], query.GetPart(), out); detailErr != nil {
			return nil, detailErr
		}
	} else if metricsErr := m.fillMetrics(ctx, view, query, cmd, out); metricsErr != nil {
		return nil, metricsErr
	}
	return view.metricsPage(query, out)
}

func (m *MachineReads) metricDetails(
	ctx context.Context,
	row *signalRow,
	part string,
	out *v1.CommandMetricsResponse,
) error {
	if row == nil {
		return signalInvalid()
	}
	if row.entry.State == runningState {
		m.livePulse(ctx, row.entry)
	}
	if dumpErr := m.retained(ctx, row); dumpErr != nil {
		return dumpErr
	}
	for _, d := range row.details {
		if d.GetKind() == part {
			out.Details = append(out.Details, d)
		}
	}
	return nil
}

func (view *signalView) metricCommand(
	ctx context.Context,
	reader *MachineReads,
	query *v1.CommandMetricsRequest,
) (commandRef, error) {
	if query.GetProject() != "" && !view.scope.allows(query.GetProject()) {
		return commandRef{}, signalDenied()
	}
	if query.GetGrant() == "" && query.GetRequest() == "" {
		return reader.commandOf(ctx, query)
	}
	if err := view.legacy(ctx, reader.Store, query.GetGrant()); err != nil {
		return commandRef{}, err
	}
	rows, err := view.selectRows(query.GetRequest(), query.GetGrant(), "")
	if err != nil {
		return commandRef{}, err
	}
	row := rows[len(rows)-1]
	if grant := row.entry.Grant; grant != "" {
		// Broker rows precede stored history in the board, even on a retry.
		row = view.byGrant[grant]
	}
	entry := row.entry
	if query.GetProject() != "" && query.GetProject() != entry.Project ||
		len(query.GetArgv()) > 0 && !slices.Equal(query.GetArgv(), row.argv) {
		return commandRef{}, signalDenied()
	}
	cmd := commandRef{
		project: entry.Project,
		argv:    row.argv,
		grant:   entry.Grant,
		key:     store.CommandKey(row.argv, row.workspace),
	}
	return reader.recordedCommand(ctx, cmd)
}

func (m *MachineReads) recordedCommand(ctx context.Context, cmd commandRef) (commandRef, error) {
	if cmd.grant == "" {
		return cmd, nil
	}
	run, ok, err := m.Store.GrantRun(ctx, cmd.grant)
	if err != nil {
		return commandRef{}, fmt.Errorf("lookup grant: %w", err)
	}
	if !ok {
		return cmd, nil
	}
	if run.Repository != cmd.project || run.Grant != cmd.grant {
		return commandRef{}, signalDenied()
	}
	cmd.key = run.CommandKey
	cmd.argv = run.Argv
	if len(cmd.argv) == 0 {
		cmd.argv = []string{run.Command}
	}
	return cmd, nil
}

func (m *MachineReads) fillMetrics(
	ctx context.Context,
	view *signalView,
	query *v1.CommandMetricsRequest,
	cmd commandRef,
	out *v1.CommandMetricsResponse,
) error {
	if query.GetPart() != "" && query.GetPart() != runsPart && query.GetPart() != rulingPart {
		return signalInvalid()
	}
	if cmd.grant != "" && query.GetPart() != runsPart {
		row := view.byGrant[cmd.grant]
		if err := m.rulings(ctx, row); err != nil {
			return err
		}
		for _, d := range row.details {
			if d.GetRuling() != nil {
				out.Rulings = append(out.Rulings, d.GetRuling())
			} else if d.GetKind() == rulingPart {
				out.Details = append(out.Details, d)
			}
		}
	}
	if query.GetPart() == rulingPart {
		return nil
	}
	return m.metricRuns(ctx, view, cmd, out)
}

func (m *MachineReads) metricRuns(
	ctx context.Context,
	view *signalView,
	cmd commandRef,
	out *v1.CommandMetricsResponse,
) error {
	runs, err := m.Store.CommandRuns(ctx, cmd.project, cmd.key, math.MaxInt)
	if err != nil {
		return fmt.Errorf("read command runs: %w", err)
	}
	for _, run := range runs {
		if run.Repository != cmd.project || run.CommandKey != cmd.key {
			return signalDenied()
		}
		msg, readErr := commandRunMessage(run)
		if readErr != nil {
			return readErr
		}
		view.linkRun(run, msg)
		out.Runs = append(out.Runs, msg)
	}
	if row := view.byGrant[cmd.grant]; row != nil && row.entry.Attempt != "" &&
		!slices.ContainsFunc(out.Runs, func(run *v1.CommandRun) bool { return run.GetGrant() == cmd.grant }) {
		// Journal-only work has no process row. Keep absent measurements absent.
		entry := row.entry
		msg := &v1.CommandRun{
			StartedMs: entry.SinceMs,
			Machine:   entry.Machine,
			Grant:     entry.Grant,
			Request:   entry.Request,
			Attempt:   entry.Attempt,
			Feedback:  entry.Feedback,
		}
		if entry.Feedback.GetOutcome() != fleetv1.FleetOutcome_FLEET_OUTCOME_UNSPECIFIED {
			msg.HowEnded = entry.Feedback.GetOutcome().String()
		}
		out.Runs = append(out.Runs, msg)
		slices.SortStableFunc(
			out.Runs,
			func(a, b *v1.CommandRun) int { return cmp.Compare(b.GetStartedMs(), a.GetStartedMs()) },
		)
	}
	return nil
}

// A legacy process may name only a grant. Once the grant has been reused,
// that proves the request but not which execution supplied the measurements.
func (view *signalView) linkRun(run store.ProcessRun, msg *v1.CommandRun) {
	row := view.byGrant[run.Grant]
	if row == nil || row.entry.Project != run.Repository {
		return
	}
	msg.Request = row.entry.Request
	prior := view.prior[run.Grant]
	id := run.Execution.GetAttemptId()
	if id == "" && len(prior) != 0 {
		return
	}
	if id != "" && id != row.entry.Attempt {
		i := slices.IndexFunc(prior, func(r *signalRow) bool { return r.entry.Attempt == id })
		if i < 0 {
			return
		}
		row = prior[i]
	}
	msg.Attempt = row.entry.Attempt
	msg.Feedback = row.entry.Feedback
}

func (view *signalView) metricsPage(
	query *v1.CommandMetricsRequest,
	response *v1.CommandMetricsResponse,
) (*v1.CommandMetricsResponse, error) {
	out := proto.CloneOf(response)
	runs, rulings := len(out.Runs), len(out.Rulings)
	bounds, err := view.page.bounds(runs+rulings+len(out.Details), commandCountOf(query.GetCount()), out)
	if err != nil {
		return nil, err
	}
	out.Page = bounds.result
	out.Runs = pageRows(out.Runs, bounds, 0)
	out.Rulings = pageRows(out.Rulings, bounds, runs)
	out.Details = pageRows(out.Details, bounds, runs+rulings)
	return out, nil
}

func (m *MachineReads) signalEstimates(
	ctx context.Context,
	scope SignalScope,
	query *v1.RunEstimatesRequest,
) (*v1.RunEstimatesResponse, error) {
	if query.GetScope() != "" && query.GetScope() != "project" && query.GetScope() != selfEstimateScope {
		return nil, signalInvalid()
	}
	if query.GetProject() != "" && !scope.allows(query.GetProject()) {
		return nil, signalDenied()
	}
	view, err := m.view(ctx, scope, query)
	if err != nil {
		return nil, err
	}
	out := &v1.RunEstimatesResponse{}
	slices.SortStableFunc(view.rows, func(a, b *signalRow) int {
		return cmp.Or(
			b.request.GetArrived().AsTime().Compare(a.request.GetArrived().AsTime()),
			cmp.Compare(b.entry.Request, a.entry.Request),
			cmp.Compare(b.entry.Attempt, a.entry.Attempt),
		)
	})
	for _, row := range view.rows {
		if !row.estimateSelected(scope, query) {
			continue
		}
		feedback := row.entry.Feedback
		if feedback == nil {
			feedback = &fleetv1.FleetFeedback{
				GrantId:    row.entry.Grant,
				RequestId:  row.entry.Request,
				AttemptId:  row.entry.Attempt,
				Provenance: row.request.GetProvenance(),
			}
		}
		out.Attempts = append(out.Attempts, proto.CloneOf(feedback))
	}
	if len(out.Attempts) == 0 && (query.GetGrant() != "" || query.GetRequest() != "") {
		return nil, signalDenied()
	}
	bounds, err := view.page.bounds(len(out.Attempts), commandMetricsCount, out)
	if err != nil {
		return nil, err
	}
	out.Page = bounds.result
	out.Attempts = pageRows(out.Attempts, bounds, 0)
	return out, nil
}

func (row *signalRow) estimateSelected(scope SignalScope, query *v1.RunEstimatesRequest) bool {
	entry, prov := row.entry, row.request.GetProvenance()
	if !scope.allows(entry.Project) || entry.Attempt == "" || row.request == nil {
		return false
	}
	if query.GetScope() == selfEstimateScope ||
		query.GetScope() == "" && !scope.Fleet && query.GetGrant() == "" && query.GetRequest() == "" {
		if prov.GetSession() != scope.Session {
			return false
		}
	}
	return matches(query.GetProject(), entry.Project) && matches(query.GetRequest(), entry.Request) &&
		matches(query.GetGrant(), entry.Grant) &&
		matches(query.GetWorkload(), prov.GetWorkload()) &&
		matches(query.GetEnvironment(), prov.GetEnvironment())
}

func matches(filter, value string) bool { return filter == "" || filter == value }
