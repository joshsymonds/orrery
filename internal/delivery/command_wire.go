package delivery

import (
	"errors"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleet "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

const (
	reserveCommand = fleet.CommandOperation_COMMAND_OPERATION_RESERVE
	stageCommand   = fleet.CommandOperation_COMMAND_OPERATION_STAGE
	probeCommand   = fleet.CommandOperation_COMMAND_OPERATION_PROBE
	waitCommand    = fleet.CommandOperation_COMMAND_OPERATION_WAIT
	cancelCommand  = fleet.CommandOperation_COMMAND_OPERATION_CANCEL
	cleanCommand   = fleet.CommandOperation_COMMAND_OPERATION_CLEAN
)

func encodeJob(j *job) *fleet.CommandJob {
	out := &fleet.CommandJob{Attempt: j.Attempt, Argv: j.Argv, Prepare: j.Prepare, Disposable: j.Disposable}
	if p := j.Profile; p != nil {
		out.Profile = &v1.CommandProfile{
			Public:  p.Public,
			Values:  p.Values,
			Files:   p.Files,
			Trusted: p.Trusted,
			Setup:   p.Setup,
		}
		for _, set := range p.Approved {
			out.Profile.Approved = append(out.Profile.Approved, &v1.ApprovedInputs{Inputs: set})
		}
	}
	return out
}

func decodeJob(q *fleet.CommandWork) (*job, error) {
	data := q.Request
	a := data.GetAttempt()
	if a.GetExecution() != q.Execution || a.GetManifest() == nil || a.Host == "" {
		return nil, errors.New("invalid command request")
	}
	j := &job{
		Dir:        q.Directory,
		Repo:       q.Repository,
		Attempt:    a,
		Argv:       data.Argv,
		Prepare:    data.Prepare,
		Disposable: data.Disposable,
		OnNode:     true,
	}
	if p := data.Profile; p != nil {
		j.Profile = &profile{Public: p.Public, Values: p.Values, Files: p.Files, Trusted: p.Trusted, Setup: p.Setup}
		for _, set := range p.Approved {
			j.Profile.Approved = append(j.Profile.Approved, set.Inputs)
		}
		if p.Public.GetRecipe() == nil || !j.Profile.allows(a.Host) || p.Public.Version != a.Manifest.Environment {
			return nil, errors.New("invalid command environment")
		}
	} else if a.Origin != ordinary {
		return nil, errors.New("missing command environment")
	}
	return j, nil
}

func commandOutput(r capture.Result) *fleet.CommandOutput {
	return &fleet.CommandOutput{
		Text:      r.Text,
		ExitCode:  r.ExitCode,
		Redacted:  r.Redacted,
		Truncated: r.Truncated,
		Host:      r.Host,
	}
}

func commandResult(r *fleet.CommandOutput) capture.Result {
	return capture.Result{
		Text:      r.Text,
		ExitCode:  r.ExitCode,
		Redacted:  r.Redacted,
		Truncated: r.Truncated,
		Host:      r.Host,
	}
}

func encodeReceiptData(r *receipt) *fleet.CommandReceipt {
	out := &fleet.CommandReceipt{
		Execution:      r.Execution,
		Result:         commandOutput(r.Result),
		Ended:          r.Ended,
		Manifest:       r.Manifest,
		Limitation:     r.Limit,
		BindingMissing: r.BindingMissing,
		Missing:        r.Missing,
	}
	for _, s := range r.Setup {
		out.Setup = append(
			out.Setup,
			&fleet.CommandSetup{Argv: s.Argv, Result: commandOutput(s.Result), Ended: s.Ended},
		)
	}
	return out
}

func decodeReceipt(data *fleet.CommandReceipt, id string) (*receipt, error) {
	if data.GetExecution() != id || data.GetResult() == nil {
		return nil, errors.New("unverifiable command receipt")
	}
	r := &receipt{
		Execution:      id,
		Result:         commandResult(data.Result),
		Ended:          data.Ended,
		Manifest:       data.Manifest,
		Limit:          data.Limitation,
		Missing:        data.Missing,
		BindingMissing: data.BindingMissing,
	}
	for _, s := range data.Setup {
		if s.GetResult() == nil {
			return nil, errors.New("unverifiable preparation receipt")
		}
		r.Setup = append(r.Setup, preparation{s.Argv, commandResult(s.Result), s.Ended})
	}
	return r, nil
}
