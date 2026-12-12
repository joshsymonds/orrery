package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// endedStepLine is the line `orrery tool step_status` writes for step s1 ended: the step object step_status returns for
// stepRow(true), with its newline.
func endedStepLine() string {
	return `{"id":"s1","agent":"claude","end":"done","status":"done","stage":"","doing":"","epic":"","task":"",` +
		`"started":1700000000,"ended":1700000100,"limited":false,"limitKind":"","limitResets":0,` +
		`"reason":"","checks":[]}` + "\n"
}

// TestStepStatusCommandPrintsStep runs step_status through `orrery tool` for a known, ended step. It prints the JSON
// object step_status returns, on one line of stdout, and exits 0 with nothing on stderr.
func TestStepStatusCommandPrintsStep(t *testing.T) {
	t.Parallel()
	fake := &stepsFake{rows: map[string]*v1.Step{"s1": stepRow(true)}}
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	serveStepsFake(t, daemon, fake)
	res := runToolCommand(t, envFrom(nil), daemon, `{"id":"s1"}`, "step_status")
	if res.code != exitOK {
		t.Fatalf("exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	if got, want := res.stdout, endedStepLine(); got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if res.stderr != "" {
		t.Errorf("stderr = %q, want nothing", res.stderr)
	}
	if got := fake.received(); !slices.Equal(got, []string{"Status s1"}) {
		t.Errorf("orreryd received %q, want [Status s1]", got)
	}
}

// TestStepStatusCommandPrintsRunningStep prints a step that has not ended with an empty end and a zero ended time.
func TestStepStatusCommandPrintsRunningStep(t *testing.T) {
	t.Parallel()
	fake := &stepsFake{rows: map[string]*v1.Step{"s1": stepRow(false)}}
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	serveStepsFake(t, daemon, fake)
	res := runToolCommand(t, envFrom(nil), daemon, `{"id":"s1"}`, "step_status")
	if res.code != exitOK {
		t.Fatalf("exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	want := `{"id":"s1","agent":"claude","end":"","status":"","stage":"","doing":"","epic":"","task":"",` +
		`"started":1700000000,"ended":0,"limited":false,"limitKind":"","limitResets":0,` +
		`"reason":"","checks":[]}` + "\n"
	if res.stdout != want {
		t.Errorf("stdout = %q, want %q", res.stdout, want)
	}
}

// TestStepStatusCommandUnknownIDExitsOne runs step_status through `orrery tool` for an id no step has. It exits 1 with
// the id named on stderr, and writes nothing to stdout.
func TestStepStatusCommandUnknownIDExitsOne(t *testing.T) {
	t.Parallel()
	fake := &stepsFake{rows: map[string]*v1.Step{"s1": stepRow(false)}}
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	serveStepsFake(t, daemon, fake)
	res := runToolCommand(t, envFrom(nil), daemon, `{"id":"bogus"}`, "step_status")
	if res.code != exitFailure {
		t.Errorf("exit status %d, want %d; stderr %q", res.code, exitFailure, res.stderr)
	}
	if !strings.Contains(res.stderr, "bogus") {
		t.Errorf("stderr %q, want the unknown id bogus", res.stderr)
	}
	if res.stdout != "" {
		t.Errorf("stdout = %q, want nothing", res.stdout)
	}
}
