package enginehost

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/agents"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
)

// agentFolderLocal is a host that answers AgentFolder by running agents.Resolve over the local files, as a host that serves
// the call does. A failure of the resolution that is not an unresolved name fails the call. Its other calls are the local
// file system's.
type agentFolderLocal struct {
	*hostexec.Local
}

// AgentFolder resolves call.Name in the environment of call, and answers as a host serving the call does: resolved, or
// with the places checked when the name is not defined.
func (agentFolderLocal) AgentFolder(
	ctx context.Context, call hostexec.AgentFolderCall,
) (hostexec.AgentFolderAnswer, error) {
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

// TestResolveOneHostCallStepStartResolvesItsAgentInOneCall checks that a step start on a host that offers AgentFolders
// resolves its agent with one AgentFolder call and no file call under the step's HOME, where the agent folders are.
func TestResolveOneHostCallStepStartResolvesItsAgentInOneCall(t *testing.T) {
	t.Parallel()
	f := newRefusalFixture(t)
	recorder := hostexectest.NewRecorder(agentFolderLocal{hostexec.NewLocal()})
	step := testStep(stepA, t.TempDir())
	step.Files = recorder

	if err := f.manager.StartStep(t.Context(), step); err != nil {
		t.Fatalf("StartStep: %v", err)
	}
	if err := f.manager.Stop(t.Context(), stepA); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	calls := recorder.Calls()
	if n := callsNamed(calls, "AgentFolder"); n != 1 {
		t.Errorf("the step start made %d AgentFolder calls, want 1 for its agent", n)
	}
	homes := []string{f.home}
	if resolved, err := filepath.EvalSymlinks(f.home); err == nil && resolved != f.home {
		homes = append(homes, resolved)
	}
	for _, call := range calls {
		if call.Op == "AgentFolder" {
			continue
		}
		for _, home := range homes {
			if call.Path == home || strings.HasPrefix(call.Path, home+string(filepath.Separator)) {
				t.Errorf("%s of %s made under HOME %s, want no file call for the agent; calls = %+v",
					call.Op, call.Path, home, calls)
			}
		}
	}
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
