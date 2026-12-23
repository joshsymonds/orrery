package main

import (
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// TestStepByPartStatusCommandIsStateOnly checks that `orrery tool step_status` prints a step's state only: one line
// holding the state-only step object, with the step's result, its check detail, stdout and stderr, and the rest of its
// reason left out.
func TestStepByPartStatusCommandIsStateOnly(t *testing.T) {
	t.Parallel()
	row := &v1.Step{
		Id:        "s1",
		Agent:     "claude",
		Workspace: "/invented/workspace",
		Revision:  "invented-revision",
		Worktree:  "/invented/worktree",
		End:       "checks_failed",
		Status:    "fail",
		Result:    `{"summary":"invented-result"}`,
		Stage:     "checks",
		Checks: []*v1.StepCheck{{
			Round: 1, Name: "commit", Ok: false,
			Detail: "invented-detail", Stdout: "invented-stdout", Stderr: "invented-stderr",
		}},
		Reason:  "commit red\ninvented-reason-tail",
		Started: 1700000000,
		Ended:   1700000600,
	}
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	serveStepsFake(t, daemon, &stepsFake{rows: map[string]*v1.Step{"s1": row}})
	res := runToolCommand(t, envFrom(nil), daemon, `{"id":"s1"}`, "step_status")
	if res.code != exitOK {
		t.Fatalf("exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	want := `{"id":"s1","agent":"claude","end":"checks_failed","status":"fail","stage":"checks",` +
		`"started":1700000000,"ended":1700000600,"limited":false,"limitKind":"","limitResets":0,` +
		`"reason":"commit red","checks":[{"round":1,"name":"commit","ok":false}]}` + "\n"
	if res.stdout != want {
		t.Errorf("stdout = %q, want %q", res.stdout, want)
	} else {
		t.Logf("orrery tool step_status printed: %s", strings.TrimSuffix(res.stdout, "\n"))
	}
	for _, leaked := range []string{
		"invented-result", "invented-detail", "invented-stdout", "invented-stderr",
		"invented-reason-tail",
	} {
		if strings.Contains(res.stdout, leaked) {
			t.Errorf("orrery tool step_status prints %q, want the state only: %s", leaked, res.stdout)
		} else {
			t.Logf("orrery tool step_status prints no %q", leaked)
		}
	}
}
