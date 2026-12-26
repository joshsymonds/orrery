package integration_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gnomonHost is a further canary of the plan: a host of its own, with its own record, which waits for the others to pass.
const gnomonHost = "gnomon"

// addCanary names a further canary of the plan. It runs the package of build, which the plan gives it at revision, and
// waits for each of after to pass its switch.
func (f *probeFleet) addCanary(build, revision string, after ...string) {
	hosts := f.plan["hosts"].(fields)
	hosts[gnomonHost] = fields{"package": f.packages[build], "revision": revision, "services": []fields{
		{"name": "node", "pidFile": filepath.Join(f.root, gnomonHost+".pid")},
	}}
	canaries, ok := f.plan["canaries"].(fields)
	if !ok {
		canaries = fields{}
		f.plan["canaries"] = canaries
	}
	canaries[gnomonHost] = fields{"after": append([]string{}, after...)}
}

// refusedWith checks that a phase is refused, for the reason given.
func (f *probeFleet) refusedWith(t *testing.T, phase, why string, args ...string) {
	t.Helper()
	cmd := f.command(t, phase, args...)
	out, _ := cmd.CombinedOutput()
	if code := cmd.ProcessState.ExitCode(); code != 2 || !strings.Contains(string(out), why) {
		t.Fatalf("%v should be refused for %q, exited %d: %s", args, why, code, out)
	}
}

// Each further canary keeps a record of its own in the record directory, and waits for its predecessors. Until they have
// passed, it is unknown, never a pass, and nothing is recorded for another host.
func TestProbeFurtherCanaryWaitsForItsPredecessor(t *testing.T) {
	f := newProbeFleet(t)
	f.record = filepath.Join(f.root, "records")
	if err := os.Mkdir(f.record, 0o700); err != nil {
		t.Fatal(err)
	}
	f.addCanary(shippedBuild, shippedBuild, probeCanary)
	f.plan["deadlineSeconds"] = 2

	// The further canary keeps its record in a directory, and a phase of the controller belongs to the plan's canary.
	file := filepath.Join(f.root, "single.json")
	f.refusedWith(t, "baseline", "must be a directory", "--record", file)
	f.refusedWith(t, "baseline", "not a canary of the plan", "--host", testHost)
	f.refusedWith(t, "snapshot", "belongs to the plan's canary", "--host", gnomonHost)

	// No process of the further canary runs and its predecessor has not passed: unknown, with both facts named.
	report := f.probe(t, "baseline", "--host", gnomonHost)
	if report.Verdict != "unknown" {
		t.Fatalf("a further canary without its predecessor's pass must be unknown: %+v", report)
	}
	if got := report.claim(t, "after "+probeCanary); got.Outcome != "unknown" {
		t.Fatalf("the predecessor claim should be unknown: %+v", got)
	}
	// Its record is a file of its own in the directory.
	entries, err := os.ReadDir(f.record)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("the further canary keeps no record of its own")
	}
}

// A window searches the records of every canary, so the health check of a further canary reads its own record.
func TestProbeFurtherCanaryChecksItsWindow(t *testing.T) {
	f := newProbeFleet(t)
	f.record = filepath.Join(f.root, "records")
	if err := os.Mkdir(f.record, 0o700); err != nil {
		t.Fatal(err)
	}
	// The further canary runs the package of priorBuild, which records priorBuild, while the plan names shippedBuild.
	f.addCanary(priorBuild, shippedBuild)
	f.plan["deadlineSeconds"] = 2

	q := f.request("baseline", "gnomon-1", gnomonHost, priorBuild)
	q.Revision = shippedBuild
	f.answers(t, q, "failed", "records revision "+priorBuild)

	check := func(args ...string) (string, int) {
		t.Helper()
		cmd := f.command(t, "baseline", append([]string{"--check"}, args...)...)
		out, _ := cmd.Output()
		return string(out), cmd.ProcessState.ExitCode()
	}
	out, code := check("--operation", "gnomon-1", "--rollout", "rollout-1")
	if code != 1 || !strings.Contains(out, "verdict fail") || !strings.Contains(out, "records revision "+priorBuild) {
		t.Fatalf("the window of a further canary should be found in its own record: exit %d, %q", code, out)
	}
	if out, code = check("--host", gnomonHost); code != 1 || !strings.Contains(out, "verdict fail") {
		t.Fatalf("--host should read the record of the further canary: exit %d, %q", code, out)
	}
	if out, code = check("--host", probeCanary); code != 0 || out != "" {
		t.Fatalf("the plan's canary has no verdict yet: exit %d, %q", code, out)
	}
	if out, code = check("--operation", "other-1", "--rollout", "rollout-1"); code != 0 || out != "" {
		t.Fatalf("another operation finds no verdict: exit %d, %q", code, out)
	}
}
