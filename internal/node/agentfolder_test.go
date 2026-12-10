package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/agents"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// agentFolderFixture is a home that holds an agent of each place Claude Code reads a name from: the project folder the step runs
// in, the user agents, a managed root beside the home, and an enabled plugin. The agent's one root is the home, so every read the
// walk makes lies under it.
type agentFolderFixture struct {
	agent   *Agent
	home    string
	dir     string
	managed string
}

// agentFile returns an agent file that defines name, with the frontmatter Claude Code reads a name from.
func agentFile(name string) string {
	return fmt.Sprintf("---\nname: %s\ndescription: An agent named %s\n---\n\nYou are %s.\n", name, name, name)
}

// writeAgentTree writes each file of files, which maps a path to its contents, and makes the folders above each one.
func writeAgentTree(t *testing.T, files map[string]string) {
	t.Helper()
	for path, data := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// startAgentFolder makes the fixture's files and returns an Agent whose root is the fixture's home and whose managed directory is
// the fixture's managed root.
func startAgentFolder(t *testing.T) agentFolderFixture {
	t.Helper()
	base := t.TempDir()
	f := agentFolderFixture{
		home:    filepath.Join(base, "home"),
		dir:     filepath.Join(base, "home", "work", "proj"),
		managed: filepath.Join(base, "managed"),
	}
	plugin := filepath.Join(f.home, ".claude", "plugins", "cache", "toolkit")
	writeAgentTree(t, map[string]string{
		filepath.Join(f.dir, ".claude", "agents", "planner.md"):     agentFile("planner"),
		filepath.Join(f.home, ".claude", "agents", "reviewer.md"):   agentFile("reviewer"),
		filepath.Join(f.managed, ".claude", "agents", "auditor.md"): agentFile("auditor"),
		filepath.Join(plugin, "agents", "scout.md"):                 agentFile("scout"),
		filepath.Join(f.home, ".claude", "plugins", "installed_plugins.json"): fmt.Sprintf(
			`{"plugins":{"toolkit@market":[{"scope":"user","installPath":%q}]}}`, plugin),
		filepath.Join(f.home, ".claude", "settings.json"): `{"enabledPlugins":{"toolkit@market":true}}`,
	})
	local, _ := nodeLocal(t)
	agent, err := NewAgent(AgentConfig{Holders: local, Roots: []string{f.home}, ManagedDir: f.managed})
	if err != nil {
		t.Fatal(err)
	}
	f.agent = agent
	return f
}

// corruptInstalledPlugins replaces the fixture's installed plugins with text that is not JSON.
func corruptInstalledPlugins(t *testing.T, f agentFolderFixture) {
	t.Helper()
	installed := filepath.Join(f.home, ".claude", "plugins", "installed_plugins.json")
	if err := os.WriteFile(installed, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// work returns the agent_folder Work that resolves name in the fixture: its directory, home and managed root, with no config dir.
func (f agentFolderFixture) work(name string) *fleetv1.Work {
	return &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_AgentFolder{AgentFolder: &fleetv1.AgentFolder{
		Name: name, Dir: f.dir, Home: f.home, Managed: f.managed,
	}}}
}

// agentFolderAnswer returns the agent_folder answer that agent gives work, and fails the test unless its Result is ok.
func agentFolderAnswer(t *testing.T, agent *Agent, work *fleetv1.Work) *fleetv1.AgentFolderAnswer {
	t.Helper()
	res := call(t, agent, work)
	if !res.GetOk() {
		t.Fatalf("agent_folder answered %v, want ok", res)
	}
	return res.GetAgentFolder()
}

// walkAnswer returns the answer that agents.Resolve gives name when it walks the fixture through hostexec.Local, which reads
// every place the walk names, as the answer does for an agent_folder Work.
func walkAnswer(t *testing.T, f agentFolderFixture, name string) *fleetv1.AgentFolderAnswer {
	t.Helper()
	err := agents.Resolve(t.Context(), name, agents.Where{
		Dir: f.dir, Home: f.home, Managed: f.managed, Files: hostexec.NewLocal(),
	})
	var unresolved *agents.UnresolvedError
	switch {
	case err == nil:
		return &fleetv1.AgentFolderAnswer{Resolves: true}
	case errors.As(err, &unresolved):
		return &fleetv1.AgentFolderAnswer{Checked: unresolved.Checked}
	default:
		return &fleetv1.AgentFolderAnswer{ReadError: err.Error()}
	}
}

// TestAgentFolderAnswersAsTheWalkDoes resolves a name each place of the fixture defines, a scoped plugin name, a built-in and an
// undefined name. Each answer must be the one agents.Resolve gives when it walks the same fixture through hostexec.Local.
func TestAgentFolderAnswersAsTheWalkDoes(t *testing.T) {
	f := startAgentFolder(t)
	for _, tc := range []struct {
		name     string
		resolves bool
	}{
		{"planner", true},
		{"reviewer", true},
		{"auditor", true},
		{"scout", true},
		{"toolkit:scout", true},
		{"Explore", true},
		{"missing", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := agentFolderAnswer(t, f.agent, f.work(tc.name))
			if got.GetResolves() != tc.resolves {
				t.Fatalf("agent_folder of %q resolves = %v, want %v", tc.name, got.GetResolves(), tc.resolves)
			}
			if want := walkAnswer(t, f, tc.name); !proto.Equal(got, want) {
				t.Fatalf("agent_folder of %q = %v, want the walk's answer %v", tc.name, got, want)
			}
		})
	}
}

// TestAgentFolderProjectNameResolvesPastMalformedPlugins corrupts the installed plugins, which the walk reads only after the
// folders, and checks that a name the project folder defines still resolves with no read error.
func TestAgentFolderProjectNameResolvesPastMalformedPlugins(t *testing.T) {
	f := startAgentFolder(t)
	corruptInstalledPlugins(t, f)
	got := agentFolderAnswer(t, f.agent, f.work("planner"))
	if !got.GetResolves() || got.GetReadError() != "" {
		t.Fatalf("agent_folder of planner = %v, want it to resolve with no read error", got)
	}
	if want := walkAnswer(t, f, "planner"); !proto.Equal(got, want) {
		t.Fatalf("agent_folder of planner = %v, want the walk's answer %v", got, want)
	}
}

// TestAgentFolderUndefinedNameReportsTheParseError checks that a name no place defines is answered with the parse error of the
// malformed installed plugins, as the walk returns that error, and with no places checked.
func TestAgentFolderUndefinedNameReportsTheParseError(t *testing.T) {
	f := startAgentFolder(t)
	corruptInstalledPlugins(t, f)
	got := agentFolderAnswer(t, f.agent, f.work("missing"))
	if got.GetResolves() || len(got.GetChecked()) != 0 {
		t.Fatalf("agent_folder of missing = %v, want an error and no places checked", got)
	}
	installed := filepath.Join(f.home, ".claude", "plugins", "installed_plugins.json")
	if want := "agents: parse " + installed; !strings.HasPrefix(got.GetReadError(), want) {
		t.Fatalf("read_error = %q, want the parse error of %s", got.GetReadError(), installed)
	}
	if want := walkAnswer(t, f, "missing"); !proto.Equal(got, want) {
		t.Fatalf("agent_folder of missing = %v, want the walk's answer %v", got, want)
	}
}

// TestAgentFolderRefusesDirOutsideRoots names a directory, a home, a config directory or a managed root outside the agent's roots,
// and checks that each is refused with RESULT_CODE_REFUSED, as a file call naming it would be.
func TestAgentFolderRefusesDirOutsideRoots(t *testing.T) {
	f := startAgentFolder(t)
	outside := t.TempDir()
	for _, tc := range []struct {
		name string
		edit func(spec *fleetv1.AgentFolder)
	}{
		{"dir", func(spec *fleetv1.AgentFolder) { spec.Dir = outside }},
		{"home", func(spec *fleetv1.AgentFolder) { spec.Home = outside }},
		{"config dir", func(spec *fleetv1.AgentFolder) { spec.ConfigDir = outside }},
		{"managed", func(spec *fleetv1.AgentFolder) { spec.Managed = outside }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work := f.work("planner")
			tc.edit(work.GetAgentFolder())
			wantCode(t, call(t, f.agent, work), fleetv1.ResultCode_RESULT_CODE_REFUSED)
		})
	}
}

// TestAgentFolderReadsStayInRoots plants a link in the project's agents folder to a folder outside the roots. The walk reads through
// that link, so the read is refused and the refusal is the answer's read error, not a resolution that reaches outside. The files
// that agent_folder resolves through refuse a read rooted outside the roots, and every write.
func TestAgentFolderReadsStayInRoots(t *testing.T) {
	f := startAgentFolder(t)
	outside := filepath.Join(t.TempDir(), "leaked")
	writeAgentTree(t, map[string]string{filepath.Join(outside, "ghost.md"): agentFile("ghost")})
	if err := os.Symlink(outside, filepath.Join(f.dir, ".claude", "agents", "leaked")); err != nil {
		t.Fatal(err)
	}

	got := agentFolderAnswer(t, f.agent, f.work("planner"))
	if got.GetResolves() || !strings.Contains(got.GetReadError(), errOutside.Error()) {
		t.Fatalf("agent_folder of planner = %v, want a read error that names the refused link", got)
	}

	files := agentFiles{agent: f.agent}
	if _, err := files.ReadRooted(t.Context(), outside, "ghost.md"); !errors.Is(err, errOutside) {
		t.Fatalf("ReadRooted outside the roots = %v, want an error wrapping errOutside", err)
	}
	made := filepath.Join(f.home, "made.md")
	if err := files.WriteFile(t.Context(), made, []byte("x"), 0o600); !errors.Is(err, errAgentFolderWrite) {
		t.Fatalf("WriteFile = %v, want errAgentFolderWrite", err)
	}
	v2Absent(t, made)
}

// TestAgentFolderEndsWithItsContext answers an agent_folder Work whose context has ended. The check ends with its step's context,
// so the answer is a failed Result and not a verdict on the name.
func TestAgentFolderEndsWithItsContext(t *testing.T) {
	f := startAgentFolder(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := f.agent.Answer(ctx, f.work("planner")); got.GetOk() {
		t.Fatalf("agent_folder under an ended context = %v, want a failed Result", got)
	}
}
