package delivery

import (
	"errors"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/transport"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	fleet "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
)

const (
	reserveCommand  = fleet.CommandOperation_COMMAND_OPERATION_RESERVE
	stageCommand    = fleet.CommandOperation_COMMAND_OPERATION_STAGE
	probeCommand    = fleet.CommandOperation_COMMAND_OPERATION_PROBE
	waitCommand     = fleet.CommandOperation_COMMAND_OPERATION_WAIT
	cancelCommand   = fleet.CommandOperation_COMMAND_OPERATION_CANCEL
	withdrawCommand = fleet.CommandOperation_COMMAND_OPERATION_WITHDRAW
	cleanCommand    = fleet.CommandOperation_COMMAND_OPERATION_CLEAN
)

func encodeSource(s transport.Source) *fleet.CommandSource {
	out := &fleet.CommandSource{
		Revision: s.Revision, Base: s.Base, Tree: s.Tree, Format: s.Format,
		Root: s.Root, Pack: s.Pack, Size: s.Size, Comparison: s.Comparison, Excluded: s.Excluded,
	}
	for _, edit := range s.Edits {
		out.Edits = append(out.Edits, &fleet.CommandEdit{Path: edit.Path, Blob: edit.Blob, Mode: edit.Mode})
	}
	return out
}

func decodeSource(s *fleet.CommandSource) *transport.Source {
	if s == nil {
		return nil
	}
	out := &transport.Source{
		Revision: s.Revision, Base: s.Base, Tree: s.Tree, Format: s.Format,
		Root: s.Root, Pack: s.Pack, Size: s.Size, Comparison: s.Comparison, Excluded: s.Excluded,
	}
	for _, edit := range s.Edits {
		out.Edits = append(out.Edits, transport.Edit{Path: edit.Path, Blob: edit.Blob, Mode: edit.Mode})
	}
	return out
}

func encodeJob(j *job) *fleet.CommandJob {
	out := &fleet.CommandJob{Attempt: j.Attempt, Argv: j.Argv, Prepare: j.Prepare, Disposable: j.Disposable}
	if j.Source != nil {
		out.Source = encodeSource(*j.Source)
		out.Closure, out.Outputs, out.RootId = j.Closure, j.Outputs, j.RootID
	}
	if p := j.Profile; p != nil {
		out.Profile = &v1.CommandProfile{
			Public:  p.Public,
			Values:  p.Values,
			Files:   p.Files,
			Trusted: p.Trusted,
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
	if a.Schedule != nil {
		j.Source = decodeSource(data.Source)
		if j.Source == nil || a.Placement.GetFence() <= 0 ||
			j.Source.Revision != a.Manifest.Revision ||
			j.Source.Tree != a.Manifest.Tree {
			return nil, errors.New("invalid scheduled manifest")
		}
		j.Closure, j.Outputs, j.RootID = data.Closure, data.Outputs, data.RootId
	}
	if p := data.Profile; p != nil {
		j.Profile = &profile{Public: p.Public, Values: p.Values, Files: p.Files, Trusted: p.Trusted}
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
		Fence:          r.Fence,
		Boot:           r.Boot,
		Acknowledged:   r.Acknowledged,
		Prepared:       r.Prepared,
		CpuNanos:       r.CPU,
		Closure:        r.Closure,
		Artifacts:      r.Artifacts,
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
		Fence:          data.Fence,
		Boot:           data.Boot,
		Acknowledged:   data.Acknowledged,
		Prepared:       data.Prepared,
		CPU:            data.CpuNanos,
		Closure:        data.Closure,
		Artifacts:      data.Artifacts,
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

// Control requests carry only the identity of the original placement.
func (f *flight) control(op fleet.CommandOperation) *fleet.CommandWork {
	r := f.Reservation
	a := &v1.CommandAttempt{
		Execution: r.Request.ID,
		Host:      r.Host,
		Placement: &v1.ProcessPlacement{Host: r.Host, Boot: r.Boot, Fence: r.Ticket.Fence},
	}
	return &fleet.CommandWork{
		Operation: op,
		Execution: a.Execution,
		Request:   &fleet.CommandJob{Attempt: a, RootId: f.Target.Root},
	}
}
