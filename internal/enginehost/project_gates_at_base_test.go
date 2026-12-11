package enginehost

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// projectCheckProject is a project file that defines project_check as a command gate.
const projectCheckProject = "[gates.project_check]\nargv = [\"scripts/check\"]\nlimit = 60\n"

// TestProjectGatesAtBaseCreateEpicAcceptsDoneGateBaseDefines asserts a done gate the base's project file defines is
// accepted while the checkout's working tree is on a branch whose project file does not define it.
func TestProjectGatesAtBaseCreateEpicAcceptsDoneGateBaseDefines(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	base := stepGitTestCommit(t, repo, map[string]string{".orrery/project.toml": projectCheckProject})
	// The checkout moves to the commit before the project file, so its working tree does not define project_check.
	stepGitTestRun(t, repo, "switch", "-q", "-c", "without-project-check", "HEAD~1")
	req := epicTestRequest(repo)
	req.Contract.Base = base
	req.Contract.DoneGates = []string{"project_check"}
	if err := checkEpic(t.Context(), hostexec.NewLocal(), req.Contract, req.Decisions, epicTestGetenv); err != nil {
		t.Fatalf("checkEpic refused a done gate the base's project file defines: %v", err)
	}
}

// TestProjectGatesAtBaseCreateEpicRefusesDoneGateBaseLacks asserts a done gate only the working tree's project file
// defines is refused at its index, since the base's project file does not define it.
func TestProjectGatesAtBaseCreateEpicRefusesDoneGateBaseLacks(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	base := stepGitTestCommit(t, repo, map[string]string{
		".orrery/project.toml": "[gates.other]\nargv = [\"scripts/other\"]\nlimit = 60\n",
	})
	stepGitTestWrite(t, repo, ".orrery/project.toml", projectCheckProject)
	runEpicRefusals(t, repo, []epicRefusal{
		{
			name: "done gate only the working tree defines",
			mutate: func(req *epicCreate) {
				req.Contract.Base = base
				req.Contract.DoneGates = []string{"check", "project_check"}
			},
			want: `done_gates[1]: gate "project_check": unknown gate: searched the epic's gates, ` +
				base + ":.orrery/project.toml",
		},
	})
}
