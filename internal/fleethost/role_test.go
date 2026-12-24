package fleethost_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
)

// nodeLaunchKeeper is the Keeper of a host whose node carries out its launches. A launch Work goes to the node in its wire form,
// as a remote node receives it, and the node's Agent runs it, so the holder is launched as the node launches it. Its other
// Works run on the fakeKeeper.
type nodeLaunchKeeper struct {
	*fakeKeeper
}

// Compile-time check that nodeLaunchKeeper is a fleethost.Keeper.
var _ fleethost.Keeper = nodeLaunchKeeper{}

// CallHost sends a launch Work to the node's Agent through its wire form, and any other Work on the fakeKeeper.
func (k nodeLaunchKeeper) CallHost(ctx context.Context, name string, work *fleetv1.Work) (*fleetv1.Result, error) {
	if work.GetLaunch() == nil {
		return k.fakeKeeper.CallHost(ctx, name, work)
	}
	k.record(work)
	data, err := proto.Marshal(work)
	if err != nil {
		return nil, fmt.Errorf("marshal launch: %w", err)
	}
	var received fleetv1.Work
	if err = proto.Unmarshal(data, &received); err != nil {
		return nil, fmt.Errorf("unmarshal launch: %w", err)
	}
	return k.agent.Answer(ctx, &received), nil
}

// roleSpec returns a Spec with every role field set.
func roleSpec() holderhost.Spec {
	return holderhost.Spec{
		Model:              "chatgpt/astra",
		Effort:             "high",
		AppendSystemPrompt: "Review the change; say what you checked.",
		Tools:              []string{"Read", "Grep"},
		DisallowedTools:    []string{"Bash"},
	}
}

// recordedArgs returns the arguments the fake claude recorded in dir, its own path first. The fake records them before it
// writes its first line, so a test reads them after the first line of its session.
func recordedArgs(t *testing.T, dir string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil {
		t.Fatalf("read the fake claude's arguments: %v", err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// flagValue returns the argument that follows flag in args.
func flagValue(t *testing.T, args []string, flag string) string {
	t.Helper()
	i := slices.Index(args, flag)
	if i < 0 || i+1 >= len(args) {
		t.Fatalf("arguments %q have no value for %s", args, flag)
	}
	return args[i+1]
}

// awaitArgs waits for the first line of sess, which the fake claude writes after it records its arguments, detaches sess, and
// returns the arguments recorded in dir. Session id is cleared when the test ends.
func awaitArgs(t *testing.T, f *fixture, id string, sess session.Driver, dir string) []string {
	t.Helper()
	clearOnEnd(t, f, id)
	if _, ok := <-sess.Lines(); !ok {
		t.Fatalf("session %s ended before its first line", id)
	}
	if err := sess.Detach(); err != nil {
		t.Fatalf("Detach %s: %v", id, err)
	}
	return recordedArgs(t, dir)
}

// controllerArgs launches session id on the fixture's Local with spec, as the controller's holderhost.Local builds it, and
// returns the arguments its claude is launched with.
func controllerArgs(t *testing.T, f *fixture, id string, spec holderhost.Spec) []string {
	t.Helper()
	dir := t.TempDir()
	spec.Session, spec.Dir = id, dir
	sess, err := f.local.Launch(t.Context(), spec)
	if err != nil {
		t.Fatalf("Launch %s on the controller: %v", id, err)
	}
	return awaitArgs(t, f, id, sess, dir)
}

// nodeArgs launches session id on host with spec, so that the host's node launches it, and returns the arguments its claude
// is launched with.
func nodeArgs(t *testing.T, f *fixture, host *fleethost.Host, id string, spec holderhost.Spec) []string {
	t.Helper()
	dir := t.TempDir()
	spec.Session, spec.Dir = id, dir
	sess, err := host.Launch(t.Context(), spec)
	if err != nil {
		t.Fatalf("Launch %s on the host: %v", id, err)
	}
	return awaitArgs(t, f, id, sess, dir)
}

// TestRoleFieldsReachNodeArgv launches a session with every role field set through a host whose node launches it.
// The node's claude is launched with the argv the controller's Local builds for the same Spec, and that argv carries each field
// as its flag: --effort, --append-system-prompt, --tools and --disallowedTools.
func TestRoleFieldsReachNodeArgv(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	host := fleethost.New(fleethost.Config{Name: hostName, Keeper: nodeLaunchKeeper{fakeKeeper: f.keeper}})
	spec := roleSpec()

	got := nodeArgs(t, f, host, "role-node", spec)
	want := controllerArgs(t, f, "role-controller", spec)
	if !slices.Equal(got, want) {
		t.Fatalf("node argv = %q, want the controller's argv %q", got, want)
	}
	for _, flag := range []struct{ name, value string }{
		{"--model", "chatgpt/astra"},
		{"--effort", "high"},
		{"--append-system-prompt", spec.AppendSystemPrompt},
		{"--tools", "Read,Grep"},
		{"--disallowedTools", "Bash,Skill(goal)"},
	} {
		if value := flagValue(t, got, flag.name); value != flag.value {
			t.Fatalf("%s = %q, want %q", flag.name, value, flag.value)
		}
	}
}

// TestRoleEmptyAllowListArrivesAsEmptyTools launches a session whose tools list is set and empty through a host whose
// node launches it. The node's claude is launched with --tools and an empty argument, as the controller's Local builds it.
func TestRoleEmptyAllowListArrivesAsEmptyTools(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	host := fleethost.New(fleethost.Config{Name: hostName, Keeper: nodeLaunchKeeper{fakeKeeper: f.keeper}})
	spec := holderhost.Spec{Tools: []string{}}

	got := nodeArgs(t, f, host, "empty-node", spec)
	want := controllerArgs(t, f, "empty-controller", spec)
	if !slices.Equal(got, want) {
		t.Fatalf("node argv = %q, want the controller's argv %q", got, want)
	}
	if value := flagValue(t, got, "--tools"); value != "" {
		t.Fatalf("--tools = %q, want an empty argument", value)
	}
}

// TestRoleNoneSetLaunchesTodaysArgv launches a Spec with no role field set through a host whose node launches it.
// The node's claude is launched with the argv the controller's Local builds for the same Spec, and that argv carries none of the
// four role flags.
func TestRoleNoneSetLaunchesTodaysArgv(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	host := fleethost.New(fleethost.Config{Name: hostName, Keeper: nodeLaunchKeeper{fakeKeeper: f.keeper}})
	spec := holderhost.Spec{}

	got := nodeArgs(t, f, host, "plain-node", spec)
	want := controllerArgs(t, f, "plain-controller", spec)
	if !slices.Equal(got, want) {
		t.Fatalf("node argv = %q, want the controller's argv %q", got, want)
	}
	if flagValue(t, got, "--disallowedTools") != "Skill(goal)" {
		t.Fatal("missing managed Goal deny rule")
	}
	for _, flag := range []string{"--effort", "--append-system-prompt", "--tools"} {
		if slices.Contains(got, flag) {
			t.Fatalf("argv %q carries %s, want none of the role flags", got, flag)
		}
	}
}

// TestStepRoleReachesNodeWithoutFileLookup checks that the remote node starts the supplied agent
// with the role's effort, its schema and the local step MCP configuration in one launch.
func TestStepRoleReachesNodeWithoutFileLookup(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	host := fleethost.New(fleethost.Config{Name: hostName, Keeper: nodeLaunchKeeper{fakeKeeper: f.keeper}})
	spec := holderhost.Spec{
		Step: true, Agent: "writer", Effort: "medium", Schema: `{"type":"object"}`,
		Agents: `{"writer":{"description":"writer","model":"chatgpt/astra","effort":"medium","prompt":"Write"}}`,
	}
	args := nodeArgs(t, f, host, "writer-node", spec)
	if flagValue(t, args, "--agents") != spec.Agents || flagValue(t, args, "--agent") != spec.Agent ||
		flagValue(t, args, "--effort") != spec.Effort || flagValue(t, args, "--json-schema") != spec.Schema ||
		!slices.Contains(
			args,
			"--strict-mcp-config",
		) || !strings.Contains(flagValue(t, args, "--mcp-config"), `"args":["mcp","--step"]`) {
		t.Fatalf("node argv = %q, want the controller's inline role and the node's step MCP server", args)
	}
	works := f.keeper.works()
	if len(works) == 0 || works[0].GetLaunch() == nil {
		t.Fatalf("first host work was not the launch: %v", works)
	}
	for _, work := range works {
		if work.GetFile() != nil {
			t.Fatalf("unexpected host file access: %v", work)
		}
	}
}
