package agents

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
)

// folderHost is a host that answers AgentFolder by running Resolve over its local files, as a host that serves the call
// does. A failure of the resolution that is not an unresolved name fails the call. Its other calls are the local file
// system's.
type folderHost struct {
	*hostexec.Local
}

// AgentFolder resolves call.Name in the environment of call, and answers as a host serving the call does: resolved, or
// with the places checked when the name is not defined.
func (folderHost) AgentFolder(ctx context.Context, call hostexec.AgentFolderCall) (hostexec.AgentFolderAnswer, error) {
	where := Where{
		Dir: call.Dir, Home: call.Home, ConfigDir: call.ConfigDir, Managed: call.Managed, Files: hostexec.NewLocal(),
	}
	err := Resolve(ctx, call.Name, where)
	var unresolved *UnresolvedError
	switch {
	case err == nil:
		return hostexec.AgentFolderAnswer{Resolves: true}, nil
	case errors.As(err, &unresolved):
		return hostexec.AgentFolderAnswer{Checked: unresolved.Checked}, nil
	}
	return hostexec.AgentFolderAnswer{}, err
}

// scriptedHost is a host whose AgentFolder call returns answer and err, and whose other calls are the local file
// system's.
type scriptedHost struct {
	*hostexec.Local
	answer hostexec.AgentFolderAnswer
	err    error
}

// AgentFolder returns the answer and the error the host was built with.
func (h scriptedHost) AgentFolder(context.Context, hostexec.AgentFolderCall) (hostexec.AgentFolderAnswer, error) {
	return h.answer, h.err
}

// manyAgentsFiles returns a tree whose user agent folder holds twenty agent files and the agent target, in a project
// whose work-tree root is home/proj.
func manyAgentsFiles() map[string]string {
	files := map[string]string{"home/proj/.git/HEAD": gitHead, "home/.claude/agents/target.md": agentMD("target")}
	for i := range 20 {
		files[fmt.Sprintf("home/.claude/agents/agent-%02d.md", i)] = agentMD(fmt.Sprintf("agent-%02d", i))
	}
	return files
}

// TestResolveOneHostCallResolvesFromAFolderOfMany checks that one Resolve of a name that a folder of many agent files
// defines makes exactly one host call, and that the call is the AgentFolder call.
func TestResolveOneHostCallResolvesFromAFolderOfMany(t *testing.T) {
	t.Parallel()
	_, where := setUp(t, manyAgentsFiles(), place{dir: "home/proj", home: "home"})
	recorder := hostexectest.NewRecorder(folderHost{hostexec.NewLocal()})
	where.Files = recorder

	if err := Resolve(t.Context(), "target", where); err != nil {
		t.Fatalf("Resolve(target) = %v, want nil", err)
	}
	if calls := recorder.Calls(); len(calls) != 1 || calls[0].Op != "AgentFolder" {
		t.Errorf("host calls = %+v, want one AgentFolder call", calls)
	}
}

// TestResolveOneHostCallUnresolvedNamesEachPlaceChecked checks that an unresolved name makes one host call, and that the
// error it returns is the error the walk of the files gives, which names each place checked.
func TestResolveOneHostCallUnresolvedNamesEachPlaceChecked(t *testing.T) {
	t.Parallel()
	root, where := setUp(t, manyAgentsFiles(), place{dir: "home/proj", home: "home"})
	walked := Resolve(t.Context(), "nobody", where)
	if !errors.Is(walked, ErrUnresolved) {
		t.Fatalf("Resolve(nobody) through the files = %v, want an error wrapping ErrUnresolved", walked)
	}
	recorder := hostexectest.NewRecorder(folderHost{hostexec.NewLocal()})
	where.Files = recorder

	err := Resolve(t.Context(), "nobody", where)
	if !errors.Is(err, ErrUnresolved) {
		t.Fatalf("Resolve(nobody) = %v, want an error wrapping ErrUnresolved", err)
	}
	if err.Error() != walked.Error() {
		t.Errorf("Resolve(nobody) = %q, want the walk's %q", err, walked)
	}
	if userAgents := filepath.Join(root, "home", ".claude", "agents"); !strings.Contains(err.Error(), userAgents) {
		t.Errorf("Resolve(nobody) = %q, want the error to name the user agents folder %s", err, userAgents)
	}
	if calls := recorder.Calls(); len(calls) != 1 || calls[0].Op != "AgentFolder" {
		t.Errorf("host calls = %+v, want one AgentFolder call", calls)
	}
}

// TestResolveOneHostCallThroughGuardPass checks that Resolve through a GuardPass-wrapped host under a pass makes one host
// call, and that the guard reports that one call.
func TestResolveOneHostCallThroughGuardPass(t *testing.T) {
	t.Parallel()
	_, where := setUp(t, manyAgentsFiles(), place{dir: "home/proj", home: "home"})
	recorder := hostexectest.NewRecorder(folderHost{hostexec.NewLocal()})
	var reported []string
	hosts := hostexec.GuardPass(hostexec.Map{"remote": recorder}, func(host, op string) {
		reported = append(reported, host+" "+op)
	})
	host, err := hosts.Host("remote")
	if err != nil {
		t.Fatalf("Host(remote): %v", err)
	}
	where.Files = host

	if err = Resolve(hostexec.WithPass(t.Context()), "target", where); err != nil {
		t.Fatalf("Resolve(target) = %v, want nil", err)
	}
	if calls := recorder.Calls(); len(calls) != 1 || calls[0].Op != "AgentFolder" {
		t.Errorf("host calls = %+v, want one AgentFolder call", calls)
	}
	if want := []string{"remote AgentFolder"}; !slices.Equal(reported, want) {
		t.Errorf("guard reports = %q, want %q", reported, want)
	}
}

// TestResolveOneHostCallThroughGuardPassOfAKiller checks that a GuardPass-wrapped host that is also a Killer keeps its
// Kill, and that Resolve through it under a pass makes one AgentFolder call, which the guard reports as one.
func TestResolveOneHostCallThroughGuardPassOfAKiller(t *testing.T) {
	t.Parallel()
	_, where := setUp(t, manyAgentsFiles(), place{dir: "home/proj", home: "home"})
	var reported []string
	hosts := hostexec.GuardPass(hostexec.Map{"remote": folderHost{hostexec.NewLocal()}}, func(host, op string) {
		reported = append(reported, host+" "+op)
	})
	host, err := hosts.Host("remote")
	if err != nil {
		t.Fatalf("Host(remote): %v", err)
	}
	if _, ok := host.(hostexec.Killer); !ok {
		t.Fatalf("guarded host %T is not a Killer, want its Kill kept", host)
	}
	where.Files = host

	if err = Resolve(hostexec.WithPass(t.Context()), "target", where); err != nil {
		t.Fatalf("Resolve(target) = %v, want nil", err)
	}
	if want := []string{"remote AgentFolder"}; !slices.Equal(reported, want) {
		t.Errorf("guard reports = %q, want %q", reported, want)
	}
}

// TestResolveOneHostCallReadErrorNamesTheAgent checks that an AgentFolder call whose answer carries a read error makes
// Resolve fail with an error that names the agent and the host's read error, with no file call.
func TestResolveOneHostCallReadErrorNamesTheAgent(t *testing.T) {
	t.Parallel()
	_, where := setUp(t, manyAgentsFiles(), place{dir: "home/proj", home: "home"})
	const readError = "agents: read /home/x/.claude/agents: permission denied"
	recorder := hostexectest.NewRecorder(scriptedHost{
		Local: hostexec.NewLocal(), answer: hostexec.AgentFolderAnswer{ReadError: readError},
	})
	where.Files = recorder

	err := Resolve(t.Context(), "target", where)
	if err == nil || !strings.Contains(err.Error(), `"target"`) || !strings.Contains(err.Error(), readError) {
		t.Errorf("Resolve(target) = %v, want an error naming the agent and %q", err, readError)
	}
	if calls := recorder.Calls(); len(calls) != 1 || calls[0].Op != "AgentFolder" {
		t.Errorf("host calls = %+v, want one AgentFolder call and no file call", calls)
	}
}

// TestResolveOneHostCallCallErrorIsReturnedWrapped checks that a call that fails for a reason other than an unknown call
// makes Resolve return that failure, wrapped, with no file call.
func TestResolveOneHostCallCallErrorIsReturnedWrapped(t *testing.T) {
	t.Parallel()
	_, where := setUp(t, manyAgentsFiles(), place{dir: "home/proj", home: "home"})
	callErr := errors.New("the host dropped the call")
	recorder := hostexectest.NewRecorder(scriptedHost{Local: hostexec.NewLocal(), err: callErr})
	where.Files = recorder

	if err := Resolve(t.Context(), "target", where); !errors.Is(err, callErr) {
		t.Errorf("Resolve(target) = %v, want an error wrapping %v", err, callErr)
	}
	if calls := recorder.Calls(); len(calls) != 1 || calls[0].Op != "AgentFolder" {
		t.Errorf("host calls = %+v, want one AgentFolder call and no file call", calls)
	}
}

// TestResolveOneHostCallUnknownCallWalksTheFiles checks that a host whose build does not know the AgentFolder call, which
// the call answers with an error wrapping hostexec.ErrCallUnknown, is resolved by the walk of its files.
func TestResolveOneHostCallUnknownCallWalksTheFiles(t *testing.T) {
	t.Parallel()
	root, where := setUp(t, manyAgentsFiles(), place{dir: "home/proj", home: "home"})
	unknown := fmt.Errorf("fleethost: agent folder: %w", hostexec.ErrCallUnknown)
	recorder := hostexectest.NewRecorder(scriptedHost{Local: hostexec.NewLocal(), err: unknown})
	where.Files = recorder

	if err := Resolve(t.Context(), "target", where); err != nil {
		t.Fatalf("Resolve(target) = %v, want nil", err)
	}
	calls := recorder.Calls()
	if len(calls) == 0 || calls[0].Op != "AgentFolder" {
		t.Fatalf("host calls = %+v, want the AgentFolder call first", calls)
	}
	folder := filepath.Join(root, "home", ".claude", "agents")
	if !recorded(calls, "ReadDir", folder) {
		t.Errorf("Resolve(target) made no ReadDir of %s after the unknown call; calls = %+v", folder, calls)
	}
}
