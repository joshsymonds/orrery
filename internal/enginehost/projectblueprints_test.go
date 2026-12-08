package enginehost

import (
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// blueprintsProjectText is an invented project file with a [blueprints] table beside a gate and a release, as a project
// file that declares its capture commands may hold.
const blueprintsProjectText = `[blueprints.phone]
argv = ["/opt/example/bin/capture-phone", "{moment}"]
limit = 90
paths = ["ui/phones"]

[gates.check]
argv = ["/opt/example/bin/check"]
limit = 60

[release]
then = "announce the build"

[[release.steps]]
step = "publish the bundle"
target = "mirror-one"
undo = "remove the bundle"
`

func TestProjectBlueprintsEngineRead(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	base := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	withTable := stepGitTestCommit(t, repo, map[string]string{".orrery/project.toml": blueprintsProjectText})
	// The working tree now names another command; the read takes the commit's table.
	stepGitTestWrite(t, repo, ".orrery/project.toml",
		"[blueprints.phone]\nargv = [\"/opt/example/bin/other\"]\nlimit = 5\n")

	got, err := ReadProjectBlueprints(t.Context(), hostexec.NewLocal(), repo, withTable)
	want := []gates.Blueprint{{
		Kind:               "phone",
		Argv:               []string{"/opt/example/bin/capture-phone", "{moment}"},
		Limit:              90 * time.Second,
		Paths:              []string{"ui/phones"},
		ReadsRunningSystem: true,
	}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadProjectBlueprints at the commit with the table = %+v, %v, want %+v", got, err, want)
	}
	none, err := ReadProjectBlueprints(t.Context(), hostexec.NewLocal(), repo, base)
	if err != nil || none != nil {
		t.Fatalf("ReadProjectBlueprints at the commit without the file = %+v, %v, want none", none, err)
	}
}
