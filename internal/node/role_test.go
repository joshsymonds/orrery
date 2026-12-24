package node

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
)

// recordingClaudeScript stands in for claude. It writes the path it runs as and then its arguments, one to a line, to a file
// named args in its working directory. It then writes firstLine and reads its stdin until the stdin ends.
const recordingClaudeScript = `#!/bin/sh
trap "exit 0" QUIT
for arg in "$0" "$@"; do printf '%s\n' "$arg"; done > args
printf '%s\n' '{"type":"system","subtype":"init"}'
while IFS= read -r _; do :; done
`

// roleAgent returns an Agent that serves over a Local whose claude records its arguments, and the Local. Every session the
// Local holds is cleared when the test ends.
func roleAgent(t *testing.T) (*Agent, *holderhost.Local) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte(recordingClaudeScript), 0o700)
	stateDir := shortStateDir(t)
	local := holderhost.NewLocal(holderhost.LocalConfig{
		Shell:    sh,
		Claude:   claude,
		Environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		StateDir: stateDir,
	})
	t.Cleanup(func() { clearSessions(t, local) })
	agent, err := NewAgent(AgentConfig{Holders: local, StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	return agent, local
}

// recordedArgs returns the arguments the recording claude wrote in dir, its own path first.
func recordedArgs(t *testing.T, dir string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil {
		t.Fatalf("read the recording claude's arguments: %v", err)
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

// launchArgs has agent launch session id in a new directory with spec, through a launch Work, and returns the arguments the
// session's claude recorded there. The first line is read back over a reattach, so the arguments are written before the test
// reads them.
func launchArgs(t *testing.T, agent *Agent, local *holderhost.Local, id string, spec *fleetv1.LaunchSpec) []string {
	t.Helper()
	dir := t.TempDir()
	spec.Dir = dir
	work := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Launch{Launch: &fleetv1.Launch{Session: id, Launch: spec}}}
	wantResult(t, agent.Answer(t.Context(), work), &fleetv1.Result{Id: answerID, Ok: true})

	process, _, err := local.Reattach(t.Context(), id, 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach %s: %v", id, err)
	}
	got := make([]byte, len(firstLine))
	if _, err = io.ReadFull(process.Stdout(), got); err != nil {
		t.Fatalf("read the first line of %s: %v", id, err)
	}
	if string(got) != firstLine {
		t.Fatalf("first line of %s = %q, want %q", id, got, firstLine)
	}
	if err = process.Detach(); err != nil {
		t.Fatalf("Detach %s: %v", id, err)
	}
	return recordedArgs(t, dir)
}

// TestRoleLaunchSpecFlagsReachArgv launches a LaunchSpec with every role field set. The session's claude is launched
// with each field as its flag: --effort, --append-system-prompt, --tools and --disallowedTools.
func TestRoleLaunchSpecFlagsReachArgv(t *testing.T) {
	t.Parallel()
	agent, local := roleAgent(t)
	args := launchArgs(t, agent, local, "reviewer", &fleetv1.LaunchSpec{
		Model:              "chatgpt/astra",
		Effort:             "high",
		AppendSystemPrompt: "Review the change; say what you checked.",
		Tools:              &fleetv1.ToolList{Names: []string{"Read", "Grep"}},
		DisallowedTools:    []string{"Bash"},
	})

	for _, flag := range []struct{ name, value string }{
		{"--model", "chatgpt/astra"},
		{"--effort", "high"},
		{"--append-system-prompt", "Review the change; say what you checked."},
		{"--tools", "Read,Grep"},
		{"--disallowedTools", "Bash,Skill(goal)"},
	} {
		if value := flagValue(t, args, flag.name); value != flag.value {
			t.Fatalf("%s = %q, want %q", flag.name, value, flag.value)
		}
	}
}

// TestRoleEmptyToolListArrivesAsEmptyTools launches a LaunchSpec whose tools list is set and names no tool. The session's
// claude is launched with --tools and an empty argument, so it may use no tool.
func TestRoleEmptyToolListArrivesAsEmptyTools(t *testing.T) {
	t.Parallel()
	agent, local := roleAgent(t)
	args := launchArgs(t, agent, local, "empty", &fleetv1.LaunchSpec{Tools: &fleetv1.ToolList{}})

	if value := flagValue(t, args, "--tools"); value != "" {
		t.Fatalf("--tools = %q, want an empty argument", value)
	}
}

// TestRoleUnsetFieldsLaunchTodaysArgv launches a LaunchSpec with no role field set. The session's claude is launched
// with the argv holderhost.Local builds for the same Spec, and that argv carries none of the four role flags.
func TestRoleUnsetFieldsLaunchTodaysArgv(t *testing.T) {
	t.Parallel()
	agent, local := roleAgent(t)
	got := launchArgs(t, agent, local, "unset", &fleetv1.LaunchSpec{})

	dir := t.TempDir()
	sess, err := local.Launch(t.Context(), holderhost.Spec{Session: "plain", Dir: dir})
	if err != nil {
		t.Fatalf("Launch plain: %v", err)
	}
	if _, ok := <-sess.Lines(); !ok {
		t.Fatal("session plain ended before its first line")
	}
	if err = sess.Detach(); err != nil {
		t.Fatalf("Detach plain: %v", err)
	}
	if want := recordedArgs(t, dir); !slices.Equal(got, want) {
		t.Fatalf("argv of an unset launch = %q, want the Local's argv %q", got, want)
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
