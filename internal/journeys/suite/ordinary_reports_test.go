package suite

import (
	"context"
	"errors"
	"slices"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/cli"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// Read the controller's persisted tests through the same API as runs show.
// A green command or a report left in a worktree cannot satisfy this check.
func (rt *runtime) observeReports(ctx context.Context, rec journeys.Recorder) error {
	client := cli.SessionHTTPClient(rt.Socket())
	defer client.CloseIdleConnections()
	runs := enginev1connect.NewRunsClient(client, cli.SessionBaseURL)
	page, err := runs.ListRuns(ctx, connect.NewRequest(&enginev1.ListRunsRequest{Repository: rt.Repo}))
	if err != nil {
		return err
	}
	for _, r := range page.Msg.GetRuns() {
		if r.GetEpic() != director.ChangeID || len(r.GetArgv()) == 0 || r.GetArgv()[0] != gateCheckScript {
			continue
		}
		got, err := runs.GetRun(ctx, connect.NewRequest(&enginev1.GetRunRequest{Id: r.GetId()}))
		if err != nil {
			return err
		}
		if !proto.Equal(got.Msg.GetRun(), r) {
			return errors.New("run detail differs from listing")
		}
		data, err := proto.Marshal(got.Msg)
		if err != nil {
			return err
		}
		rec.Emit(
			journeys.Event{
				Kind:    journeys.Protocol,
				Source:  "observer",
				Name:    "gate-report",
				Phase:   "end",
				Outcome: "ok",
				Data:    data,
			},
		)
	}
	return nil
}

func parsimonyReports(events []journeys.Event, base string) bool {
	return reportedGates(events, base, []string{"base", "changed", "task", "whole"})
}

func reportedGates(events []journeys.Event, base string, want []string) bool {
	candidate, err := approvedCandidate(events)
	if err != nil || base == candidate {
		return false
	}
	var observed []string
	seen := map[int64]bool{}
	var task string
	for _, e := range events {
		if e.Source == "writer" && e.Name == "task-commit" {
			task = string(e.Data)
		}
		if e.Name != "gate-report" {
			continue
		}
		var got enginev1.GetRunResponse
		if e.Source != "observer" || e.Kind != journeys.Protocol || e.Outcome != "ok" ||
			proto.Unmarshal(e.Data, &got) != nil {
			return false
		}
		r := got.GetRun()
		if r.GetEpic() != director.ChangeID || r.Exit == nil || r.GetKilled() || r.GetId() == 0 || seen[r.GetId()] {
			return false
		}
		seen[r.GetId()] = true
		var tests []string
		for _, test := range got.GetTests() {
			if test.GetPackage() != "journey.local/greeting" {
				return false
			}
			tests = append(tests, test.GetName()+" "+test.GetOutcome())
		}
		slices.Sort(tests)
		passed := r.GetExit() == 0 && slices.Equal(tests, []string{"Example pass", workflow.TestName + " pass"})
		whole := slices.Equal(r.GetArgv(), []string{gateCheckScript})
		changed := slices.Equal(r.GetArgv(), []string{gateCheckScript, "changed"})
		switch {
		case r.GetKind() == "step gate":
			if r.GetGate() != "check_changed" || !changed ||
				r.GetRevision() != task || task == "" || task == base || !passed {
				return false
			}
			observed = append(observed, "task")
		case r.GetKind() != "node check":
			return false
		case r.GetRevision() == base:
			if !whole || r.GetExit() != 1 || !slices.Equal(tests, []string{workflow.TestName + " fail"}) {
				return false
			}
			observed = append(observed, "base")
		case r.GetRevision() == candidate && passed && whole:
			observed = append(observed, "whole")
		case r.GetRevision() == candidate && passed && changed:
			observed = append(observed, "changed")
		default:
			return false
		}
	}
	slices.Sort(observed)
	return slices.Equal(observed, want)
}
