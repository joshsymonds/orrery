package suite

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/timeline"
)

// startupCanary is planted where a world that dies before its recorder would
// leak it: in a case name and in a host path that bubblewrap prints on stderr.
const startupCanary = "startup-canary-5e1f"

// safeLabel is a synthetic identifier: no spaces, paths, punctuation or prose.
var safeLabel = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// A world that dies before its recorder streams nothing, so its report said only
// "lost child". The launcher adds one sanitized observation: Name is the stage
// that failed, Phase a fixed label for how and Outcome the exit classification.
// The report names them through the existing last-event failure, and nothing
// else reaches it: no stderr, child error, path, case selection or canary.
func (r runner) startup(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), startupCanary)
	for _, tc := range []struct {
		name, world  string
		plant        func(*exec.Cmd) error
		stage, label string
	}{
		{
			// The child starts, completes its handshake and fails to select a case.
			name: "world-setup", world: "unregistered-" + startupCanary,
			stage: "world", label: "setup-failed",
		},
		{
			// The launcher runs in a fresh user namespace with no mapping. clone(2)
			// refuses a nested user namespace to an unmapped caller with EPERM, so
			// bubblewrap itself is denied the namespace before /bin/journey runs.
			name: "namespace-denied", world: "runtime-claude",
			plant: func(cmd *exec.Cmd) error {
				if cmd.SysProcAttr == nil {
					cmd.SysProcAttr = &syscall.SysProcAttr{}
				}
				cmd.SysProcAttr.Cloneflags |= syscall.CLONE_NEWUSER
				return nil
			},
			stage: "sandbox", label: "no-child",
		},
		{
			// The same missing child announcement is possible for a launcher argument error.
			name: "bad-option", world: "runtime-claude",
			plant: func(cmd *exec.Cmd) error {
				cmd.Args = slices.Insert(cmd.Args, 1, "--"+startupCanary)
				return nil
			},
			stage: "sandbox", label: "no-child",
		},
		{
			// bubblewrap fails setting up the world and prints the host path,
			// canary included, on its stderr.
			name: "sandbox-start", world: "runtime-claude",
			plant: func(cmd *exec.Cmd) error {
				cmd.Args = slices.Insert(cmd.Args, 1, "--ro-bind", missing, "/startup-decoy")
				return nil
			},
			stage: "sandbox", label: "start-failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), hangGuard)
			defer cancel()
			var c *control
			if tc.plant != nil {
				c = &control{plant: tc.plant, live: func(int) { t.Error("failed world reached the live barrier") }}
			}
			res, runErr := r.launch(ctx, tc.world, "normal", c)
			if runErr == nil || errors.Is(runErr, errKilled) {
				t.Fatalf("launch did not lose the child: %v", runErr)
			}
			if ctx.Err() != nil {
				t.Fatal("hang guard elapsed before the world failed")
			}
			if strings.Contains(runErr.Error(), startupCanary) || strings.Contains(runErr.Error(), "/") {
				t.Errorf("launch error carries child output or a path: %q", runErr)
			}
			ev, reportErr := timeline.Report(
				journeys.Scenario{Name: tc.world}, r.revision, res, runErr, 0,
			)
			if reportErr == nil || ev.Passed {
				t.Fatal("lost startup reported as passing")
			}
			want := strings.Join([]string{"lost child", "launcher", tc.stage, tc.label}, " ")
			if ev.Failure != want {
				t.Errorf("failure %q, want %q", ev.Failure, want)
			}
			if len(res.Events) != 1 {
				t.Fatalf("got %d observations, want only the launcher's startup diagnostic", len(res.Events))
			}
			got := res.Events[0]
			if got.Source != "launcher" || got.Kind != journeys.Process || got.Name != tc.stage ||
				got.Phase != tc.label || got.Outcome != "exit-1" {
				t.Errorf(
					"diagnostic %s %s %s %s %s, want launcher %s %s %s exit-1",
					got.Source, got.Kind, got.Name, got.Phase, got.Outcome,
					journeys.Process, tc.stage, tc.label,
				)
			}
			for _, field := range []string{
				got.ID, got.Cause, got.Attempt, got.Source, got.Name, got.Phase, got.Outcome,
				got.Role, got.Model, got.Harness, got.Host,
			} {
				if field != "" && (!safeLabel.MatchString(field) || strings.Contains(field, startupCanary)) {
					t.Errorf("diagnostic carries unsanitized text %q", field)
				}
			}
			if len(got.Data) != 0 || got.Bytes != 0 || got.Logical != nil {
				t.Error("diagnostic carries captured output or a driven clock")
			}
		})
	}
}
