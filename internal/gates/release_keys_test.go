package gates

import (
	"strings"
	"testing"
)

// releaseKeysText is a project file whose release holds the keys a later contract reads: a runner that names machines
// and a machine_env, and a commands table with an env argv. A gate and a blueprint stand beside the release.
const releaseKeysText = `[gates.project_check]
argv = ["scripts/check"]
limit = 60

[blueprints.web]
argv = ["/opt/example/bin/capture-web"]
limit = 60

[release]
then = "announce the build"

[[release.steps]]
step = "publish the bundle"
target = "mirror-one"
undo = "remove the bundle"

[[release.runners]]
name = "box"
argv = ["scripts/gate-remote.sh"]
note = "Use box for module-wide Go tests."
machines = ["box-a", "box-b"]
machine_env = "ORRERY_BOX_MACHINE"

[release.commands]
env = ["scripts/build", "--fast"]
`

// TestReleaseCommandsAndRunnerMachinesGateBlueprintRead: a project file that holds a runner's machines and machine_env
// and a release's commands table reads without error, through both project-mode readers.
func TestReleaseCommandsAndRunnerMachinesGateBlueprintRead(t *testing.T) {
	t.Parallel()
	for _, r := range projectReaders() {
		if err := r.read([]byte(releaseKeysText)); err != nil {
			t.Errorf("%s error = %v, want nil", r.name, err)
		}
	}
}

// TestUnknownKeyTopLevelStillRefusedBesideReleaseCommands: a project file with a release commands table still refuses a
// top-level key the format does not define, naming it.
func TestUnknownKeyTopLevelStillRefusedBesideReleaseCommands(t *testing.T) {
	t.Parallel()
	text := releaseKeysText + "\n[bogus]\nvalue = 1\n"
	for _, r := range projectReaders() {
		err := r.read([]byte(text))
		if err == nil || !strings.Contains(err.Error(), "unknown key bogus") {
			t.Errorf("%s error = %v, want the refusal naming the key bogus", r.name, err)
		}
	}
}
