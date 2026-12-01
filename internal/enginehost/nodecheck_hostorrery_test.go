package enginehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/releasestep"
)

// fakeHostOrrery writes, in a directory of its own, a program named orrery that stands in for the orrery binary one host
// runs: it prints "<name> orrery:" and its arguments to stdout and exits 0. It returns the program's absolute path.
func fakeHostOrrery(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name, "bin", "orrery")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	exectest.WriteFile(t, path, []byte("#!/bin/sh\necho \""+name+" orrery: $*\"\n"), 0o700)
	return path
}

// TestNodeChecksReleaseStepRunsTheOrreryOfTheHostItRunsOn runs the check of a release step that names a kind, as the
// interpreter builds it, where the controller's orrery and the epic's host's orrery lie at different paths, as they do
// whenever the two hosts run different builds. A step of a kind that runs on the epic's host runs that host's orrery,
// and a step of a kind that does the controller's work runs the controller's, each with the step's arguments.
func TestNodeChecksReleaseStepRunsTheOrreryOfTheHostItRunsOn(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		kind   string
		params releasestep.Params
		ran    string
		absent string
	}{
		{kind: releasestep.KindPushMain, params: releasestep.Params{Branch: "main"}, ran: "epic-host", absent: "controller"},
		{
			kind: releasestep.KindCommand,
			params: releasestep.Params{
				Check: []string{"lantern-check"}, Run: []string{"lantern-run"}, On: releasestep.OnControllerValue,
			},
			ran: "controller", absent: "epic-host",
		},
	} {
		t.Run(c.kind, func(t *testing.T) {
			t.Parallel()
			epicHost := &hostexec.Local{Orrery: fakeHostOrrery(t, "epic-host")}
			controller := &hostexec.Local{Orrery: fakeHostOrrery(t, "controller")}
			f := nodeCheckSetupWith(t, func(cfg *NodeChecksConfig) {
				cfg.Hosts = hostexec.Map{"": epicHost, "ctl": controller}
				cfg.Controller = "ctl"
			})
			check := nodeCheckOf(f.head, 60, releasestep.Argv(c.kind, c.params, f.head, "the change")...)
			check.OnController = releasestep.OnController(c.kind, c.params)
			if _, err := f.checks.Run(t.Context(), check); err != nil {
				t.Fatalf("Run: %v", err)
			}
			nodeCheckEnded(t, f.ended)
			got := nodeCheckStored(t, f.st)
			want := c.ran + " orrery: " + releasestep.Command + " " + c.kind + " -candidate " + f.head
			if got.NotRun != "" || got.Exit != 0 || !strings.HasPrefix(got.Stdout, want) {
				t.Fatalf("stored check = %+v, want it run by the %s's orrery, printing %q", got, c.ran, want)
			}
			if strings.Contains(got.Stdout, c.absent) {
				t.Errorf("stdout = %q, want nothing from the %s's orrery", got.Stdout, c.absent)
			}
		})
	}
}
