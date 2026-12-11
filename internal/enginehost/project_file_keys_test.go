package enginehost

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// keysReleaseStepText is one valid release step, which parseProjectRelease needs beside a release table.
const keysReleaseStepText = `[[release.steps]]
step = "publish the bundle"
target = "mirror-one"
undo = "remove the bundle"
`

// keysReleaseText is a project file whose runner names machines and a machine_env, and whose release names commands
// with an env argv.
const keysReleaseText = `[release]
then = "announce the build"

[[release.runners]]
name = "box"
argv = ["scripts/gate-remote.sh"]
note = "Use box for module-wide Go tests."
machines = ["box-a", "box-b"]
machine_env = "ORRERY_BOX_MACHINE"

[[release.runners]]
name = "mirror_two"
argv = ["/opt/tools/run"]
note = "Use mirror_two for the second mirror."

[release.commands]
env = ["scripts/build", "--fast"]

` + keysReleaseStepText

// keysReleaseWith returns a release with one valid step and the text given after its header line, which the key tests
// put the key under test in.
func keysReleaseWith(body string) string {
	return "[release]\n" + body + "\n" + keysReleaseStepText
}

// TestRunnerMachinesAndMachineEnvRead: ParseProjectRunners reads a runner's machines and machine_env, and a runner
// that names neither has none.
func TestRunnerMachinesAndMachineEnvRead(t *testing.T) {
	t.Parallel()
	runners, err := ParseProjectRunners([]byte(keysReleaseText))
	if err != nil {
		t.Fatalf("ParseProjectRunners error = %v, want nil", err)
	}
	if len(runners) != 2 {
		t.Fatalf("ParseProjectRunners = %+v, want two runners", runners)
	}
	if runners[0].Name != "box" {
		t.Errorf("first runner name = %q, want box", runners[0].Name)
	}
	if want := []string{"box-a", "box-b"}; !slices.Equal(runners[0].Machines, want) {
		t.Errorf("box machines = %q, want %q", runners[0].Machines, want)
	}
	if want := "ORRERY_BOX_MACHINE"; runners[0].MachineEnv != want {
		t.Errorf("box machine_env = %q, want %q", runners[0].MachineEnv, want)
	}
	if runners[1].Machines != nil || runners[1].MachineEnv != "" {
		t.Errorf("mirror_two machines = %q, machine_env = %q, want none", runners[1].Machines, runners[1].MachineEnv)
	}
}

// TestRunnerMachinesMalformedNamesKey: a runner's machines that is not a non-empty array of non-blank strings is
// refused, naming release.runners[0].machines.
func TestRunnerMachinesMalformedNamesKey(t *testing.T) {
	t.Parallel()
	const box = `name = "box"`
	const argv = `argv = ["scripts/gate-remote.sh"]`
	const note = `note = "Use box for heavy tests."`
	cases := []struct {
		name, machines, reason string
	}{
		{name: "not an array", machines: `machines = "box-a"`, reason: "not an array of strings"},
		{name: "empty", machines: `machines = []`, reason: epicReasonEmpty},
		{name: "blank element", machines: `machines = ["box-a", "  "]`, reason: epicReasonEmpty},
		{name: "element not a string", machines: `machines = [1]`, reason: "not an array of strings"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseProjectRunners([]byte(runnerTable(box, argv, note, tc.machines)))
			var fieldErr *epicFieldError
			if !errors.As(err, &fieldErr) {
				t.Fatalf("ParseProjectRunners error = %v, want *epicFieldError", err)
			}
			const field = "release.runners[0].machines"
			if fieldErr.field != field || fieldErr.reason != tc.reason {
				t.Errorf("refused %q: %q, want %q: %q", fieldErr.field, fieldErr.reason, field, tc.reason)
			}
		})
	}
}

// TestRunnerMachineEnvMalformedNamesKey: a runner's machine_env that is not non-blank text is refused, naming
// release.runners[0].machine_env.
func TestRunnerMachineEnvMalformedNamesKey(t *testing.T) {
	t.Parallel()
	const box = `name = "box"`
	const argv = `argv = ["scripts/gate-remote.sh"]`
	const note = `note = "Use box for heavy tests."`
	cases := []struct {
		name, machineEnv, reason string
	}{
		{name: "not a string", machineEnv: `machine_env = 1`, reason: "not a string"},
		{name: "blank", machineEnv: `machine_env = "  "`, reason: epicReasonEmpty},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseProjectRunners([]byte(runnerTable(box, argv, note, tc.machineEnv)))
			var fieldErr *epicFieldError
			if !errors.As(err, &fieldErr) {
				t.Fatalf("ParseProjectRunners error = %v, want *epicFieldError", err)
			}
			const field = "release.runners[0].machine_env"
			if fieldErr.field != field || fieldErr.reason != tc.reason {
				t.Errorf("refused %q: %q, want %q: %q", fieldErr.field, fieldErr.reason, field, tc.reason)
			}
		})
	}
}

// TestRunnerUnknownKeyStillRefused: a runner table still refuses a key the format does not define, including a key one
// letter short of machines, since keys match exactly.
func TestRunnerUnknownKeyStillRefused(t *testing.T) {
	t.Parallel()
	const box = `name = "box"`
	const argv = `argv = ["scripts/gate-remote.sh"]`
	const note = `note = "Use box for heavy tests."`
	cases := []struct {
		name, line, field string
	}{
		{name: "when", line: `when = "later"`, field: "release.runners[0].when"},
		{name: "machine", line: `machine = "box-a"`, field: "release.runners[0].machine"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseProjectRunners([]byte(runnerTable(box, argv, note, tc.line)))
			var fieldErr *epicFieldError
			if !errors.As(err, &fieldErr) {
				t.Fatalf("ParseProjectRunners error = %v, want *epicFieldError", err)
			}
			if fieldErr.field != tc.field || fieldErr.reason != reasonUnknownKey {
				t.Errorf("refused %q: %q, want %q: %q", fieldErr.field, fieldErr.reason, tc.field, reasonUnknownKey)
			}
		})
	}
}

// TestReleaseCommandsEnvRead: the release steps read takes a project file whose release holds a commands table with an
// env argv, and returns the file's steps and then.
func TestReleaseCommandsEnvRead(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	stepGitTestCommit(t, repo, map[string]string{".orrery/project.toml": keysReleaseText})

	steps, then, found, err := ProjectReleaseSteps(t.Context(), hostexec.NewLocal(), repo, "HEAD")
	if err != nil {
		t.Fatalf("ProjectReleaseSteps error = %v, want nil", err)
	}
	if !found {
		t.Fatal("ProjectReleaseSteps found = false, want the release at the commit")
	}
	want := []store.EpicReleaseStep{{
		Step: "publish the bundle", Target: "mirror-one", Undo: "remove the bundle", Source: store.ReleaseSourceProject,
	}}
	if !reflect.DeepEqual(steps, want) || then != "announce the build" {
		t.Fatalf("ProjectReleaseSteps = %+v, %q, want %+v, %q", steps, then, want, "announce the build")
	}
}

// TestReleaseCommandsEnvMalformedNamesKey: a commands env that is not a non-empty array of non-blank strings is refused,
// naming release.commands.env.
func TestReleaseCommandsEnvMalformedNamesKey(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, env, reason string
	}{
		{name: "not an array", env: `"scripts/build"`, reason: "not an array of strings"},
		{name: "empty", env: `[]`, reason: epicReasonEmpty},
		{name: "blank element", env: `["scripts/build", "  "]`, reason: epicReasonEmpty},
		{name: "element not a string", env: `[1]`, reason: "not an array of strings"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, _, err := parseProjectRelease([]byte(keysReleaseWith("[release.commands]\nenv = " + tc.env)))
			var fieldErr *epicFieldError
			if !errors.As(err, &fieldErr) {
				t.Fatalf("parseProjectRelease error = %v, want *epicFieldError", err)
			}
			const field = "release.commands.env"
			if fieldErr.field != field || fieldErr.reason != tc.reason {
				t.Errorf("refused %q: %q, want %q: %q", fieldErr.field, fieldErr.reason, field, tc.reason)
			}
		})
	}
}

// TestReleaseCommandsUnknownKeyRefused: a commands value that is not a table is refused as release.commands, and a
// commands table holding any key but env is refused as release.commands.<key>, the first such key in name order.
func TestReleaseCommandsUnknownKeyRefused(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, text, field, reason string
	}{
		{
			name:   "commands not a table",
			text:   keysReleaseWith(`commands = "scripts/build"`),
			field:  "release.commands",
			reason: reasonNotTable,
		},
		{
			name:   "unknown key under commands",
			text:   keysReleaseWith("[release.commands]\nrun = [\"scripts/build\"]"),
			field:  "release.commands.run",
			reason: reasonUnknownKey,
		},
		{
			name:   "several unknown keys report the first in name order",
			text:   keysReleaseWith("[release.commands]\nzeta = 1\nalpha = 2"),
			field:  "release.commands.alpha",
			reason: reasonUnknownKey,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, _, err := parseProjectRelease([]byte(tc.text))
			var fieldErr *epicFieldError
			if !errors.As(err, &fieldErr) {
				t.Fatalf("parseProjectRelease error = %v, want *epicFieldError", err)
			}
			if fieldErr.field != tc.field || fieldErr.reason != tc.reason {
				t.Errorf("refused %q: %q, want %q: %q", fieldErr.field, fieldErr.reason, tc.field, tc.reason)
			}
		})
	}
}
