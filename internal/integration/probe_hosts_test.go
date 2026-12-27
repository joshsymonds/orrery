package integration_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gnomonHost is a further canary of the plan: a host of its own, with its own record, which waits for the others to pass.
const gnomonHost = "gnomon"

// addCanary names a further canary of the plan. It runs the package of build, which the plan gives it at revision, and
// waits for each of after to pass its switch.
func (f *probeFleet) addCanary(t *testing.T, build, revision string, after ...string) {
	t.Helper()
	hosts, ok := f.plan["hosts"].(fields)
	if !ok {
		t.Fatal("the plan has no hosts")
	}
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

// verdictOf reads the recorded verdict of a phase, as the rollout helper's health check does. It returns what was printed
// and the exit status.
func (f *probeFleet) verdictOf(t *testing.T, phase string, args ...string) (string, int) {
	t.Helper()
	cmd := f.command(t, phase, append([]string{"--check"}, args...)...)
	out, _ := cmd.Output()
	return string(out), cmd.ProcessState.ExitCode()
}

// breakHost makes the disposable remote command fail on host until the returned function mends it.
func (f *probeFleet) breakHost(t *testing.T, host string) (mend func()) {
	t.Helper()
	tool := filepath.Join(f.root, host, "bin", "sha256sum")
	writeFile(t, tool, "#!"+f.shell+"\nexit 9\n", 0o700)
	return func() {
		t.Helper()
		if err := os.Remove(tool); err != nil {
			t.Fatal(err)
		}
	}
}

// namesGnomon lists the third host in the controller's hosts file. Its node is told apart from the others by the relay.
func (f *probeFleet) namesGnomon(t *testing.T) {
	t.Helper()
	writeFile(t, filepath.Join(f.root, "config", "orrery", "hosts.toml"),
		"name = \""+testHost+"\"\n[[hosts]]\nname = \""+probeCanary+"\"\naddress = \"fixture-node:1\"\n"+
			"[[hosts]]\nname = \""+gnomonHost+"\"\naddress = \""+gnomonHost+":1\"\n", 0o600)
}

// startGnomon runs the node of the third host from the package of build. It names itself to the relay as that host.
func (f *probeFleet) startGnomon(t *testing.T, build string) *orreryProcess {
	t.Helper()
	return f.runs(t, gnomonHost, portableNodeFrom(
		t,
		f.deliveryProject,
		f.program(t, build, "orrery"),
		f.addr,
		f.secret,
		gnomonHost,
		"ORRERY_TEST_HOST="+gnomonHost,
	))
}

// Each further canary keeps a record of its own in the record directory, and waits for its predecessors. Until they have
// passed, it is unknown, never a pass, and nothing is recorded for another host.
func TestProbeFurtherCanaryWaitsForItsPredecessor(t *testing.T) {
	f := newProbeFleet(t)
	f.record = filepath.Join(f.root, "records")
	if err := os.Mkdir(f.record, 0o700); err != nil {
		t.Fatal(err)
	}
	f.addCanary(t, shippedBuild, shippedBuild, probeCanary)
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
	f.addCanary(t, priorBuild, shippedBuild)
	f.plan["deadlineSeconds"] = 2

	q := f.request("baseline", "gnomon-1", gnomonHost, priorBuild)
	q.Revision = shippedBuild
	f.answers(t, q, "failed", "records revision "+priorBuild)

	out, code := f.verdictOf(t, "baseline", "--operation", "gnomon-1", "--rollout", "rollout-1")
	if code != 1 || !strings.Contains(out, "verdict fail") || !strings.Contains(out, "records revision "+priorBuild) {
		t.Fatalf("the window of a further canary should be found in its own record: exit %d, %q", code, out)
	}
	if out, code = f.verdictOf(t, "baseline", "--host", gnomonHost); code != 1 ||
		!strings.Contains(out, "verdict fail") {
		t.Fatalf("--host should read the record of the further canary: exit %d, %q", code, out)
	}
	if out, code = f.verdictOf(t, "baseline", "--host", probeCanary); code != 0 || out != "" {
		t.Fatalf("the plan's canary has no verdict yet: exit %d, %q", code, out)
	}
	if out, code = f.verdictOf(t, "baseline", "--operation", "other-1", "--rollout", "rollout-1"); code != 0 ||
		out != "" {
		t.Fatalf("another operation finds no verdict: exit %d, %q", code, out)
	}
}

// A third host is healthy in its own window once the canary has passed, and a regression on it alone fails its window
// while the first canary keeps its pass. Each host's switch is supervised as the fleet's supervisor asks it.
func TestProbeThirdHost(t *testing.T) {
	f := newProbeFleet(t)
	f.record = filepath.Join(f.root, "records")
	if err := os.Mkdir(f.record, 0o700); err != nil {
		t.Fatal(err)
	}
	f.addCanary(t, shippedBuild, shippedBuild, probeCanary)
	f.namesGnomon(t)
	f.startController(t, priorBuild)
	f.startCanary(t, priorBuild)
	gnomon := f.startGnomon(t, priorBuild)

	// Until the first canary has passed, the third host's baseline names the predecessor it waits for, and is unknown.
	early := f.request("baseline", "gnomon-1", gnomonHost, shippedBuild)
	f.answers(t, early, "unknown", "after "+probeCanary)

	// The first canary is baselined and switched. The third host's window that was unknown stays so, and a new window asks
	// again.
	f.passes(t, "baseline")
	f.replaceCanary(t, shippedBuild)
	f.passes(t, "canary")
	// Each window is asked with its own times, since the setup above takes a while under load.
	f.settles(t, f.request("baseline", "gnomon-1", gnomonHost, shippedBuild).window(1), "passed")
	if again := f.answers(t, early, "unknown", "after "+probeCanary); again.Outcome != "unknown" {
		t.Fatalf("a decided window keeps its answer: %+v", again)
	}

	// The third host's switch is healthy in its own window, and the verdict is found by the window of its operation.
	gnomon.stop(t)
	f.startGnomon(t, shippedBuild)
	healthy := f.request("health", "gnomon-1", gnomonHost, shippedBuild)
	f.settles(t, healthy, "passed")
	if out, code := f.verdictOf(t, "canary", "--operation", "gnomon-1", "--rollout", "rollout-1"); code != 0 ||
		out != "verdict pass\n" {
		t.Fatalf("the healthy window of the third host should read as pass: exit %d, %q", code, out)
	}

	// A regression on the third host alone. Its window fails, and the first canary keeps its pass.
	mend := f.breakHost(t, gnomonHost)
	broken := f.request("health", "gnomon-1", gnomonHost, shippedBuild).window(1)
	f.settles(t, broken, "failed", "remote command "+gnomonHost)
	mend()
	if out, code := f.verdictOf(t, "canary", "--host", gnomonHost); code != 1 ||
		!strings.Contains(out, "verdict fail") {
		t.Fatalf("the third host's own record should fail: exit %d, %q", code, out)
	}
	if out, code := f.verdictOf(
		t,
		"canary",
		"--operation",
		"gnomon-1",
		"--rollout",
		"rollout-1",
		"--window",
		"1",
	); code != 1 ||
		!strings.Contains(out, "remote command "+gnomonHost) {
		t.Fatalf("the failed window of the third host should be found: exit %d, %q", code, out)
	}
	if out, code := f.verdictOf(t, "canary", "--host", probeCanary); code != 0 || out != "verdict pass\n" {
		t.Fatalf("the first canary should stay passed: exit %d, %q", code, out)
	}
	if again := f.answers(t, broken, "failed"); again.Outcome != "failed" {
		t.Fatalf("the failed window keeps its answer: %+v", again)
	}
	// The first canary's pass gets old. That holds up a switch that has not begun, and says nothing about this one.
	f.ages(t, probeCanary)
	f.settles(t, f.request("health", "gnomon-1", gnomonHost, shippedBuild).window(2), "passed")
	f.answers(t, f.request("baseline", "gnomon-2", gnomonHost, shippedBuild), "unknown", "after "+probeCanary)
}

// ages lets the deadline of the canary phase in one host's record pass.
func (f *probeFleet) ages(t *testing.T, host string) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(f.record, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		var record map[string]any
		if err = json.Unmarshal(data, &record); err != nil {
			t.Fatal(err)
		}
		plan, _ := record["plan"].(map[string]any)
		phases, _ := record["phases"].(map[string]any)
		attempts, _ := phases["canary"].([]any)
		if plan["canary"] != host || len(attempts) == 0 {
			continue
		}
		last, _ := attempts[len(attempts)-1].(map[string]any)
		last["deadline"] = 1
		if data, err = json.Marshal(record); err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, string(data), 0o600)
		return
	}
	t.Fatalf("%s has no canary phase on record", host)
}
