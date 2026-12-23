package enginehost

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
	"github.com/joshsymonds/orrery/internal/roles"
)

// A role lookup never consults the workspace, home, plugin list or built-ins, even on a missing role.
func TestStepRoleOnlyStatsTheDirectoryOnTheHost(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"reviewer", "project-only", "home-only", "general-purpose", "plugin:reviewer", "missing"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRefusalFixture(t)
			step := testStep(stepA, t.TempDir())
			step.Agent = name
			stepGitTestWrite(
				t,
				step.Dir,
				filepath.Join(".claude", "agents", "project-only.md"),
				"---\nname: project-only\ndescription: Project\n---\n",
			)
			stepGitTestWrite(
				t,
				f.home,
				filepath.Join(".claude", "agents", "home-only.md"),
				"---\nname: home-only\ndescription: Home\n---\n",
			)
			stepGitTestWrite(t, f.home, filepath.Join(".claude", "plugins", "installed_plugins.json"), "{invalid")
			recorder := hostexectest.NewRecorder(hostexec.NewLocal())
			step.Files = recorder
			err := f.manager.StartStep(t.Context(), step)
			if name == "reviewer" {
				if err != nil {
					t.Fatalf("StartStep: %v", err)
				}
				if err = f.manager.Stop(t.Context(), stepA); err != nil {
					t.Fatalf("Stop: %v", err)
				}
			} else if !errors.Is(err, roles.ErrNoRole) || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), stepRoleRefusedDefined) {
				t.Fatalf("StartStep(%q) = %v, want missing role with the registry's names", name, err)
			}
			if calls := recorder.Calls(); len(calls) != 1 || calls[0].Op != "Stat" || calls[0].Path != step.Dir {
				t.Errorf("host calls = %+v, want only Stat(%s)", calls, step.Dir)
			}
		})
	}
}
