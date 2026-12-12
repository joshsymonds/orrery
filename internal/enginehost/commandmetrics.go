package enginehost

import (
	"context"
	"fmt"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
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
	out := &v1.CommandMetricsResponse{Project: command.project, Argv: command.argv}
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
