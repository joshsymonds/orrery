package planner

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/agents"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
	"github.com/joshsymonds/orrery/internal/store"
)

// folderLocal is a host that answers AgentFolder by running agents.Resolve over the local files, as a host that serves the
// call does. A failure of the resolution that is not an unresolved name fails the call. Its other calls are the local
// file system's.
type folderLocal struct {
	*hostexec.Local
}

// AgentFolder resolves call.Name in the environment of call, and answers as a host serving the call does: resolved, or
// with the places checked when the name is not defined.
func (folderLocal) AgentFolder(ctx context.Context, call hostexec.AgentFolderCall) (hostexec.AgentFolderAnswer, error) {
	where := agents.Where{
		Dir: call.Dir, Home: call.Home, ConfigDir: call.ConfigDir, Managed: call.Managed, Files: hostexec.NewLocal(),
	}
	err := agents.Resolve(ctx, call.Name, where)
	var unresolved *agents.UnresolvedError
	switch {
	case err == nil:
		return hostexec.AgentFolderAnswer{Resolves: true}, nil
	case errors.As(err, &unresolved):
		return hostexec.AgentFolderAnswer{Checked: unresolved.Checked}, nil
	}
	return hostexec.AgentFolderAnswer{}, err
}

// folderCallsOfCheck runs the planner return check of epic on plan, with every host call made through a recorder over
// folderLocal, and returns the check's refusals and the calls the host received.
func folderCallsOfCheck(
	t *testing.T, epic store.EpicRow, environ []string, plan json.RawMessage,
) ([]string, []hostexectest.Call) {
	t.Helper()
	recorder := hostexectest.NewRecorder(folderLocal{hostexec.NewLocal()})
	resolve := NewResolver(environ, "", hostexec.Map{"remote": recorder})
	check := returnCheck(context.Background(), epic, store.Review{}, resolve, false, nil)
	return check(t.Context(), plan), recorder.Calls()
}

// callsNamed counts the calls of op among calls.
func callsNamed(calls []hostexectest.Call, op string) int {
	n := 0
	for _, call := range calls {
		if call.Op == op {
			n++
		}
	}
	return n
}

// TestReturnCheckHostCallsOneAgentFolderPerJudge checks that the check of a plan whose tasks all name one judge asks the
// host for that judge in one AgentFolder call, so its host calls do not grow with the plan: the 16-task plan makes the
// host calls of the 1-task plan. The gate lookups read the project file at the epic's base through the host's git.
func TestReturnCheckHostCallsOneAgentFolderPerJudge(t *testing.T) {
	t.Parallel()
	const projectFile = ".orrery/project.toml"
	epic, environ := hostEpic(t)
	oneRefusals, one := folderCallsOfCheck(t, epic, environ, returnOfTasks(1, "lint", "sonnet-high-ro"))
	manyRefusals, many := folderCallsOfCheck(t, epic, environ, returnOfTasks(16, "lint", "sonnet-high-ro"))
	if oneRefusals != nil || manyRefusals != nil {
		t.Fatalf("refusals of the 1-task plan = %q and of the 16-task plan = %q, want none", oneRefusals, manyRefusals)
	}
	if n := callsNamed(one, "AgentFolder"); n != 1 {
		t.Errorf("the check of the 1-task plan made %d AgentFolder calls, want 1 for its judge", n)
	}
	if n := callsNamed(many, "AgentFolder"); n != 1 {
		t.Errorf("the check of the 16-task plan made %d AgentFolder calls, want 1 for its one judge", n)
	}
	if len(many) != len(one) {
		t.Errorf("the check of 16 tasks that name one gate and one judge made %d host calls, want the %d of 1 task",
			len(many), len(one))
	}
	for _, calls := range [][]hostexectest.Call{one, many} {
		gateReads := 0
		for _, call := range calls {
			if call.Op == "Git" && call.Path == epic.Repository && slices.Contains(call.Args, projectFile) {
				gateReads++
			}
		}
		if gateReads == 0 {
			t.Errorf("the check made no host git call reading %s at the base of %s, so the gate lookup made none",
				projectFile, epic.Repository)
		}
	}
}
