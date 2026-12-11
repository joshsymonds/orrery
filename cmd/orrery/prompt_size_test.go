package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// TestPromptSizeStepStatusPrintsRoleBytesAndSections checks that `orrery tool step_status` prints a step's role, the
// bytes of its prompt and its largest sections, as the step object carries them, on the one line it writes.
func TestPromptSizeStepStatusPrintsRoleBytesAndSections(t *testing.T) {
	t.Parallel()
	row := stepRow(true)
	row.Role = "invented-role"
	row.PromptBytes = 4096
	row.PromptSections = []*v1.StepPromptSection{
		{Name: "invented-plan", Bytes: 3000},
		{Name: "invented-rules", Bytes: 900},
	}
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	serveStepsFake(t, daemon, &stepsFake{rows: map[string]*v1.Step{"s1": row}})
	var stdout, stderr bytes.Buffer
	code := runWithClock([]string{"--socket", daemon, "tool", "step_status"}, toolStdin(t, `{"id":"s1"}`),
		&stdout, &stderr, envFrom(nil), newHoldClock())
	if code != exitOK {
		t.Fatalf("exit status %d, want %d; stderr %q", code, exitOK, stderr.String())
	}
	want := `{"id":"s1","agent":"claude","end":"done","status":"done","stage":"","doing":"","epic":"","task":"",` +
		`"started":1700000000,"ended":1700000100,"limited":false,"limitKind":"","limitResets":0,` +
		`"reason":"","checks":[],"role":"invented-role","promptBytes":4096,` +
		`"promptSections":[{"name":"invented-plan","bytes":3000},{"name":"invented-rules","bytes":900}]}` + "\n"
	if stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	} else {
		t.Logf("orrery tool step_status printed role, promptBytes and promptSections: %s",
			strings.TrimSuffix(stdout.String(), "\n"))
	}
}
